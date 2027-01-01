package service

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"sync"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/frontseat-dev/frontseat/build/daemon/directory"
	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
)

// configuration supplies the private services a daemon serves over.
type configuration struct {
	// Workspace is the workspace's directory.
	Workspace string
	// Mounted says the directory is one repository the daemon was given,
	// rather than a workspace something fills: a job's checkout, which
	// has no workspace's manifest (lifecycle.Alone), or a test's.
	Mounted bool
	// System is the version control system the directory's repositories
	// are read with.
	System directory.System
	// Plugins are the plugins the workspace is evaluated with.
	Plugins []*pluginhost.Plugin
	// Executor runs the actions.
	Executor execution.Executor
	// Downloads brings what a shared fetch downloads to the grid; nil
	// where the daemon was given no asset service.
	Downloads download.Fetcher
	// Platform is what an action asks of the workers that run it.
	Platform map[string]string
	// Platforms are what an action that says the platform it runs on
	// asks of the workers that run it, by that platform's name.
	Platforms map[string]map[string]string
	// Given are the variables of where the daemon runs that what
	// publishes a release may be given.
	Given []string
	// Telemetry correlates this daemon's work with the calling command.
	Telemetry *telemetry.Signals
	// Builds is the directory the daemon keeps its builds in: what each
	// did and what its actions printed, the newest of them, for the
	// daemon that comes after this one to find.
	Builds string
	// Files is the file the daemon saves what it knows of the
	// directory's files in when it ends, for the daemon that comes after
	// this one to read, and Program the program that saves it, which
	// alone reads it (source.OpenKeeper); no file, nothing is saved.
	Files, Program string
	// Log is where the daemon says what a person who reads its log
	// should know of it; none, it is said to telemetry alone.
	Log io.Writer
	// Now is the time, by which runs that have only just ended are kept;
	// the machine's own unless a test says otherwise.
	Now func() time.Time
	// Made is what the daemon is made of, as it looked before the daemon
	// read it (Config.Made); nil, nothing.
	Made *source.Looks
}

// Daemon is the build API, served over a directory and what a daemon was
// given. It reads the directory as it is, and knows nothing of what
// fills it.
type Daemon struct {
	// Handler serves the build API (frontseat.build.v1alpha1), and
	// nothing else: what a client asks, through the control plane or on
	// the daemon's own port inside its sandbox.
	Handler http.Handler
	builds  *builds
	graph   *graphService
	// releases are stopped before the builds they wait on, and the
	// runs too, whose programs end with the daemon.
	releases *releases
	runs     *runs
	once     sync.Once
	release  func()
	// Plugins lists the loaded plugin names in configuration order.
	Plugins []string
}

// Close ends the daemon's releases, runs and builds: each is cancelled,
// and Close returns once all have ended. No build is made after it. What the daemon runs actions
// with is let go only after it.
func (d *Daemon) Close() {
	d.once.Do(func() {
		// A release waits on a build, so it is stopped before the builds are.
		d.releases.stop()
		d.runs.stop()
		d.builds.stop()
		// Cancel build-owned contexts before ending their shared evaluation owner.
		d.graph.session.Close()
		if d.release != nil {
			d.release()
		}
	})
}

// Busy says whether the daemon has anything in hand: a build, a run of a
// program or a release that has not ended. Each was asked for and is
// answered later, with no call waiting on it meanwhile, so a daemon that
// ends itself when it has nothing to do asks this first.
func (d *Daemon) Busy() bool {
	return d.builds.busy() || d.runs.busy() || d.releases.busy()
}

// newDaemon composes the APIs over the supplied services. Close it when done.
func newDaemon(config configuration) (*Daemon, error) {
	root, err := config.workerPlatforms()
	if err != nil {
		return nil, err
	}
	held, err := directory.Open(config.Workspace, config.Mounted, config.System)
	if err != nil {
		return nil, err
	}
	api := connect.NewServer()
	builds, err := newBuilds(held, config.Plugins, config.Executor, config.Downloads, config.Platform, config.Telemetry, config.Builds, config.Now)
	if err != nil {
		return nil, err
	}
	builds.executionRoot = root
	builds.given, builds.said, builds.made, builds.platforms = config.Given, config.Log, config.Made, config.Platforms
	if config.Files != "" {
		// What the daemon before this one knew of the directory's files,
		// where it ended as a daemon ends. No build has begun yet.
		builds.files = source.OpenKeeper(config.Files, config.Program)
	}
	buildv1alpha1connect.RegisterBuildServiceHandler(api, &buildService{builds: builds})
	graph := &graphService{builds: builds}
	// What the daemon keeps of an evaluation, and how many graph requests
	// own source at once (retained.go).
	graph.session, err = evaluate.NewSession(config.Plugins, evaluate.RetentionLimits{Records: retainedRecords, WireBytes: retainedWireBytes}, graphRequestsAdmitted, builds.answers, graph.source)
	if err != nil {
		builds.stop()
		return nil, err
	}
	// A project whose plugin asks its own tool what it is made of is
	// planned from what that left, run on the grid as a run's actions
	// are; and every plugin is told the root every action of the grid
	// runs at, from Analyze on.
	graph.session.Evaluating(builds.executionRoot, builds.executionPlatform(), builds.evaluations)
	builds.evaluation = graph.session
	buildv1alpha1connect.RegisterGraphServiceHandler(api, graph)
	runs := newRuns(builds)
	made := newReleases(graph)
	daemon := &Daemon{builds: builds, graph: graph, releases: made, runs: runs}
	buildv1alpha1connect.RegisterReleaseServiceHandler(api, &releaseService{Daemon: daemon})
	buildv1alpha1connect.RegisterRunServiceHandler(api, &runService{runs: runs})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	daemon.Handler = config.Telemetry.Handler(mux, "build API")
	return daemon, nil
}

// Observation determines the root used during evaluation, before an action
// chooses its target platform. Network and service actions use the base
// properties. Only actions actually recorded request observation.
func (c *configuration) workerPlatforms() (string, error) {
	if _, set := c.Platform[execution.FixedRootProperty]; set {
		return "", fmt.Errorf("platform.fixedRoot is reserved for recording workers, configure platform.observe instead")
	}
	mode, observed := c.Platform[execution.ObserveProperty]
	if observed && mode != execution.ObserveVersion {
		return "", fmt.Errorf("unsupported platform.observe %q", mode)
	}
	for name, p := range c.Platforms {
		if _, set := p[execution.FixedRootProperty]; set {
			return "", fmt.Errorf("platforms.%s.fixedRoot is reserved for recording workers, configure observe instead", name)
		}
		if observed && execution.WorkerRoot(p) != execution.WorkerRoot(c.Platform) {
			return "", fmt.Errorf("platforms.%s requires a different fixed worker root than platform", name)
		}
		if value, present := p[execution.ObserveProperty]; present != observed || value != mode {
			return "", fmt.Errorf("platforms.%s.observe must match platform.observe", name)
		}
	}
	if mode == "" {
		return "", nil
	}
	base := func(p map[string]string) map[string]string {
		out := maps.Clone(p)
		delete(out, execution.ObserveProperty)
		return out
	}
	c.Platform = base(c.Platform)
	c.Platforms = maps.Clone(c.Platforms)
	for name, p := range c.Platforms {
		c.Platforms[name] = base(p)
	}
	return execution.WorkerRoot(c.Platform), nil
}
