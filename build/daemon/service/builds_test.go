package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/daemon/directory"
	"github.com/frontseat-dev/frontseat/common/vcs/chosen"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

// module is the Go plugin, and catalog the Backstage one: what every
// pinned fixture's frontseat.yaml names (testpins.Go).
var module, catalog []byte

// strategy is the release plugin, which a daemon that releases has.
var strategy, forge []byte

// cargo is the Cargo plugin, which reads a file by name beneath a
// directory whose name begins with a dot (.cargo/config.toml).
var cargo []byte

// The tests of this package run beside each other (t.Parallel) where
// they share nothing: each makes a daemon, a state directory and a
// repository of its own. Three kinds run alone, one after another,
// before those:
//
//   - a test that holds what it tries to a time on the clock, a wait, a
//     dial, a close or a grid asked that must answer within ten seconds
//     or less: beside a hundred others it is the machine that is timed.
//     The half minute and more that every test waits a build out by
//     (wait) ends one that hangs, and is no bound;
//   - a test that starts a daemon again in the state directory another
//     held, which a program started at that moment may still hold the
//     lock of (history.Open waits for it, and how long is not proven
//     beside every test of the package);
//   - a budget, and a test that sets the process's environment.
func TestMain(m *testing.M) {
	module = testmodule.PluginOrExit("go")
	catalog = testmodule.PluginOrExit("backstage")
	strategy = testmodule.PluginOrExit("release")
	forge = testmodule.PluginOrExit("github")
	cargo = testmodule.PluginOrExit("cargo")
	pluginhosttest.KeepCompiled()
	os.Exit(m.Run())
}

// loaded are the Go, Backstage, release and GitHub plugins, compiled once for
// every daemon the tests of this package start: a daemon closes nothing
// of a plugin, and a plugin is instantiated anew for each call. Compiled
// for each daemon, as they were, they cost about 3.6 s a test under the
// race detector (`go test -race -run '^TestABuildThatDoesNotExistIsNotFound$'
// ./build/`, 2026-11-12), nearly all of what the package took.
var loaded = sync.OnceValues(func() ([]*pluginhost.Plugin, error) { return load(module, catalog, strategy, forge) })

// cargoLoaded is the Cargo plugin, compiled once, for the tests that
// build a workspace of Cargo's.
var cargoLoaded = sync.OnceValues(func() ([]*pluginhost.Plugin, error) { return load(cargo) })

// load compiles plugins' modules.
func load(modules ...[]byte) ([]*pluginhost.Plugin, error) {
	ctx := context.Background()
	host, err := pluginhost.New(ctx)
	if err != nil {
		return nil, err
	}
	var plugins []*pluginhost.Plugin
	for _, each := range modules {
		plugin, err := host.Load(ctx, each)
		if err != nil {
			return nil, err
		}
		plugins = append(plugins, plugin)
	}
	return plugins, nil
}

// daemon serves the build API over a workspace that holds one Go module,
// mounted, and returns a client of its builds.
func daemon(t *testing.T, executor execution.Executor) buildv1alpha1connect.BuildServiceClient {
	t.Helper()
	return serve(t, executor, oneModule(t), true).builds
}

// oneModule is a directory that holds one Go module, which has no
// tests: its actions are its lint, its format and its compile.
func oneModule(t *testing.T) string {
	t.Helper()
	workspace := t.TempDir()
	write(t, workspace, "hello/go.mod", "module example.com/hello\n\ngo 1.27\n")
	write(t, workspace, "hello/main.go", "package main\n\nfunc main() {}\n")
	testpins.Go(t, workspace)
	return workspace
}

// moduleActions are the actions of a Go module of a checkout that has a
// package, in a development build, in the order a build plans them:
// what lists what it is built with, the standard library compiled as
// its lint has it, what compiles the rest over it, the same as its
// compile has it, and its lint, format and compile. The standard
// library is the checkout's (standardLibrary).
func moduleActions(module string) []string {
	std := standardLibrary("//")
	var labels []string
	for _, name := range []string{"list-dependencies", "", "compile-dependencies", "", "compile-dependencies-unoptimized", "lint", "format", "compile"} {
		if name == "" {
			labels, std = append(labels, std[0]), std[1:]
			continue
		}
		labels = append(labels, module+":go."+name)
	}
	return labels
}

// standardLibrary are the standard library's two compiles of a
// development build, plain and unoptimized: the repository's, made once
// for each of its modules.
func standardLibrary(repository string) []string {
	return []string{repository + ":go.compile/std", repository + ":go.compile/std-unoptimized"}
}

// clients are one daemon and the clients of it.
type clients struct {
	daemon *Daemon
	builds buildv1alpha1connect.BuildServiceClient
	graph  buildv1alpha1connect.GraphServiceClient
	// runs is the run service's: the programs a workspace runs.
	runs buildv1alpha1connect.RunServiceClient
	// releases is the release service's.
	releases buildv1alpha1connect.ReleaseServiceClient
}

// serve serves the build API over a workspace's directory.
func serve(t *testing.T, executor execution.Executor, workspace string, mounted bool) clients {
	t.Helper()
	return serveAs(t, configuration{Workspace: workspace, Mounted: mounted, Executor: executor})
}

// serveAs serves the build API as a configuration says, with the Go,
// Backstage and release plugins and the test grid's platform.
func serveAs(t testing.TB, config configuration) clients {
	t.Helper()
	return serveFirst(t, config, 3)
}

// serveFirst serves the build API as a configuration says, with so many
// of the plugins loaded, the first of them, and the test grid's platform.
func serveFirst(t testing.TB, config configuration, plugins int) clients {
	t.Helper()
	all, err := loaded()
	if err != nil {
		t.Fatal(err)
	}
	return serveWith(t, config, all[:plugins])
}

// serveWith serves the build API as a configuration says, with plugins
// and the test grid's platform.
func serveWith(t testing.TB, config configuration, plugins []*pluginhost.Plugin) clients {
	t.Helper()
	config.Plugins, config.Platform = plugins, testgrid.Platform()
	// The recording test executor supplies observed reads. A plain REAPI
	// endpoint exposes only the platform selected by the integration test.
	if _, remote := config.Executor.(*reapi.Grid); !remote {
		config.Platform = execution.Recorded(config.Platform, "")
	}
	if config.Builds == "" {
		config.Builds = t.TempDir()
	}
	config.System = readWith()
	served, err := newDaemon(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(served.Close)
	srv := httptest.NewServer(served.Handler)
	t.Cleanup(srv.Close)
	api := connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL))
	return clients{daemon: served, builds: buildv1alpha1connect.NewBuildServiceClient(api), graph: buildv1alpha1connect.NewGraphServiceClient(api), runs: buildv1alpha1connect.NewRunServiceClient(api), releases: buildv1alpha1connect.NewReleaseServiceClient(api)}
}

// write writes a file of a workspace, named by its path beneath root
// with slashes.
func write(t testing.TB, root, name, content string) {
	t.Helper()
	testfiles.Tree(t, root, map[string]string{name: content})
}

// scripted is an executor a test decides the behaviour of.
type scripted struct {
	// fails are words; an action whose label holds one exits 1.
	fails []string
	// gate, if set, is waited on before every action, and reached, if
	// set, is told so as each action comes to it, where it is listening.
	gate    chan struct{}
	reached chan struct{}
	// hang makes every action run until it is cancelled, and evaluating
	// every evaluation too.
	hang, evaluating bool
	// unlisted are words; an evaluation by the go command whose label
	// holds one fails, as the go command fails on a go.mod it cannot
	// read.
	unlisted []string
}

// installs is whether an action is one the daemon asks of the grid
// itself for the tools, before the actions of a build: one that installs
// a tool, or asks mise what tools put in the environment.
func installs(action execution.Action) bool {
	return strings.HasPrefix(action.Label, "mise install ") || toolstest.Asks(action)
}

// left is what an action was asked to leave, as a grid that ran it
// would say it left it.
func left(action execution.Action) map[string]execution.Held {
	if len(action.Outputs) == 0 {
		return nil
	}
	all := map[string]execution.Held{}
	for _, output := range action.Outputs {
		all[output] = execution.Held{Digest: execution.Digest{Hash: strings.Repeat("0", 64), Size: 1}, Directory: true}
	}
	return all
}

func (s scripted) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	// mise says at once what the tools put in the environment, and a
	// tool is installed at once.
	if toolstest.Asks(action) {
		return toolstest.Environment(action), nil
	}
	if installs(action) {
		return execution.Result{Outputs: left(action)}, nil
	}
	if s.evaluating && listing(action) {
		<-ctx.Done()
		return execution.Result{}, ctx.Err()
	}
	for _, word := range s.unlisted {
		if listing(action) && strings.Contains(action.Label, word) {
			return execution.Result{ExitCode: 1, Stderr: []byte("go: errors parsing go.mod\n")}, nil
		}
	}
	// The go command says at once what a Go module is made of.
	if result, listed, err := goListed(action); listed {
		return result, err
	}
	// And cargo what a Cargo package is.
	if result, said, err := cargoMetadata(action); said {
		return result, err
	}
	if s.gate != nil {
		select {
		case s.reached <- struct{}{}:
		default:
		}
		select {
		case <-s.gate:
		case <-ctx.Done():
			return execution.Result{}, ctx.Err()
		}
	}
	if s.hang {
		<-ctx.Done()
		return execution.Result{}, ctx.Err()
	}
	for _, word := range s.fails {
		if strings.Contains(action.Label, word) {
			return execution.Result{ExitCode: 1, Stderr: []byte("main.go:3: something is wrong\nvet failed\n")}, nil
		}
	}
	return execution.Result{Stdout: successfulOutput(action), Outputs: left(action)}, nil
}

// A clean module prints its working directory and one empty vet report.
const cleanModuleReport = "/module\n{}\n"

func successfulOutput(action execution.Action) []byte {
	switch {
	case strings.HasSuffix(action.Label, ":go.lint"):
		return []byte(cleanModuleReport)
	case strings.Contains(action.Label, ":go.lint/"):
		return []byte("{}\n")
	default:
		return []byte("ok\n")
	}
}

func create(t testing.TB, client buildv1alpha1connect.BuildServiceClient) *buildv1.Build {
	t.Helper()
	created, err := client.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return created.GetBuild()
}

// wait follows a build to its end and returns it as it ended. A build on the
// grid shares its workers with every other test that is running.
func wait(t testing.TB, client buildv1alpha1connect.BuildServiceClient, id string) *buildv1.Build {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ended, err := client.WaitBuild(ctx, &buildv1.WaitBuildRequest{BuildId: id})
	if err != nil {
		t.Fatal(err)
	}
	return ended.GetBuild()
}

// events reads a build's events from a sequence to the build's end.
func events(t *testing.T, client buildv1alpha1connect.BuildServiceClient, id string, from int64) []*buildv1.BuildEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := client.StreamBuildEvents(ctx, &buildv1.StreamBuildEventsRequest{BuildId: id, FromSequence: from})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var out []*buildv1.BuildEvent
	for {
		part, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, part.GetEvents()...)
	}
}

// watched is an executor that knows how many of its actions are running,
// and says when the first begins.
type watched struct {
	scripted
	began   chan struct{}
	running *atomic.Int32
}

func (w watched) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if !installs(action) {
		w.running.Add(1)
		defer w.running.Add(-1)
		select {
		case w.began <- struct{}{}:
		default:
		}
	}
	return w.scripted.Execute(ctx, action)
}

// A daemon that ends cancels the builds it has going, whether they are
// running their actions or evaluating the workspace, and runs nothing
// after it has ended.
func TestADaemonThatEndsLeavesNoBuildGoing(t *testing.T) {
	t.Parallel()
	for name, hangs := range map[string]scripted{"running": {hang: true}, "evaluating": {evaluating: true}} {
		t.Run(name, func(t *testing.T) { endedWhile(t, hangs) })
	}
}

// endedWhile ends a daemon once its build has come to an action that
// hangs, and holds the build to having been cancelled.
func endedWhile(t *testing.T, hangs scripted) {
	executor := watched{scripted: hangs, began: make(chan struct{}, 1), running: new(atomic.Int32)}
	served := serve(t, executor, oneModule(t), true)
	going := create(t, served.builds)
	select {
	case <-executor.began:
	case <-time.After(30 * time.Second):
		t.Fatal("no action of the build began")
	}

	served.daemon.Close()

	if still := executor.running.Load(); still != 0 {
		t.Errorf("%d actions still run after the daemon ended", still)
	}
	described, err := served.builds.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: going.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	if got := described.GetBuild().GetState(); got != buildv1.Build_STATE_CANCELLED {
		t.Errorf("the build is %v after the daemon ended, want cancelled", got)
	}
	_, err = served.builds.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{})
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("a build asked of a daemon that ended: %v, want unavailable", err)
	}
}

func TestABuildIsMadeAtOnceAndGoesOnWithoutItsCaller(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	client := daemon(t, scripted{gate: gate})

	caller, leave := context.WithCancel(context.Background())
	created, err := client.CreateBuild(caller, &buildv1.CreateBuildRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := created.GetBuild().GetState(); got != buildv1.Build_STATE_RUNNING {
		t.Errorf("the build was returned %v, want running", got)
	}
	leave()
	close(gate)

	ended := wait(t, client, created.GetBuild().GetId())
	if ended.GetState() != buildv1.Build_STATE_SUCCEEDED || ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		t.Errorf("the build ended %v %s, want finished SUCCESS", ended.GetState(), ended.GetExitCode())
	}
}

func TestEventsAreNumberedFromOneWithNoGapsAndEndWithTheBuild(t *testing.T) {
	t.Parallel()
	client := daemon(t, scripted{})
	built := create(t, client)

	got := events(t, client, built.GetId(), 0)

	for i, e := range got {
		if e.GetSequence() != int64(i+1) {
			t.Fatalf("event %d has sequence %d", i+1, e.GetSequence())
		}
	}
	var planned []string
	for _, e := range got {
		for _, a := range e.GetPlanned().GetActions() {
			planned = append(planned, a.GetLabel())
		}
	}
	want := moduleActions("//hello")
	if strings.Join(planned, " ") != strings.Join(want, " ") {
		t.Errorf("planned %v, want %v", planned, want)
	}
	last := got[len(got)-1].GetFinished().GetBuild()
	if last == nil {
		t.Fatalf("the last event is %v, want the build's end", got[len(got)-1])
	}
	if last.GetCounts().GetPassed() != 8 || last.GetLastSequence() != int64(len(got)) {
		t.Errorf("the build ended with %d passed at sequence %d, want 8 at %d", last.GetCounts().GetPassed(), last.GetLastSequence(), len(got))
	}
}

func TestAStreamThatBrokeCarriesOnFromTheSequenceAfterTheLastItSaw(t *testing.T) {
	t.Parallel()
	client := daemon(t, scripted{})
	built := create(t, client)
	all := events(t, client, built.GetId(), 0)

	const seen = 4
	rest := events(t, client, built.GetId(), seen+1)

	if len(rest) != len(all)-seen || rest[0].GetSequence() != seen+1 {
		t.Errorf("carrying on after %d gave %d events from sequence %d, want %d from %d", seen, len(rest), rest[0].GetSequence(), len(all)-seen, seen+1)
	}
}

// A build that has ended is streamed from no sequence beyond its last
// event: the one after it is refused by name, as the contract says. The
// control is its last event, which is streamed.
func TestAnEndedBuildIsStreamedFromNoSequenceBeyondItsLast(t *testing.T) {
	t.Parallel()
	client := daemon(t, scripted{})
	built := create(t, client)
	all := events(t, client, built.GetId(), 0)
	last := all[len(all)-1].GetSequence()
	if got := events(t, client, built.GetId(), last); len(got) != 1 || got[0].GetSequence() != last {
		t.Fatalf("the control: from its last event, %d events", len(got))
	}
	stream, err := client.StreamBuildEvents(t.Context(), &buildv1.StreamBuildEventsRequest{BuildId: built.GetId(), FromSequence: last + 1})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for {
		_, err = stream.Receive()
		if err != nil {
			break
		}
	}
	if reason, _ := buildclient.Reason(err); connect.CodeOf(err) != connect.CodeOutOfRange || reason != "SEQUENCE_OUT_OF_RANGE" {
		t.Errorf("from the sequence after its last: %v, want it refused SEQUENCE_OUT_OF_RANGE", err)
	}
}

func TestACancelledBuildEndsInterruptedAndStartsNothingMore(t *testing.T) {
	t.Parallel()
	// An entity with two actions of its own, the second reading what the
	// first leaves: while the first runs, the second has not started.
	workspace := t.TempDir()
	write(t, workspace, "frontseat.yaml", "plugins: {}\n")
	write(t, workspace, "catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: chain
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    actions:
      first:
        command: ["true"]
        outputs: [made/]
      second:
        command: ["true"]
        inputs: [":custom.first"]
`)
	client := serve(t, scripted{hang: true}, workspace, true).builds
	built := create(t, client)
	// The first is running once the build says it started one: its fourth
	// event, after two stages and its plan.
	for {
		got, err := client.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: built.GetId()})
		if err != nil {
			t.Fatal(err)
		}
		if got.GetBuild().GetLastSequence() >= 4 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := client.CancelBuild(context.Background(), &buildv1.CancelBuildRequest{BuildId: built.GetId()}); err != nil {
		t.Fatal(err)
	}

	ended := wait(t, client, built.GetId())
	if ended.GetState() != buildv1.Build_STATE_CANCELLED || ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_INTERRUPTED {
		t.Errorf("the build ended %v %v, want cancelled and interrupted", ended.GetState(), ended.GetExitCode())
	}
	if ended.GetCounts().GetUnreached() != 1 || ended.GetCounts().GetSkipped() != 0 {
		t.Errorf("%d actions were unreached and %d skipped, want the 1 that never started unreached", ended.GetCounts().GetUnreached(), ended.GetCounts().GetSkipped())
	}
}

func TestAFailedActionFailsTheBuildAndTheOthersStillRun(t *testing.T) {
	t.Parallel()
	client := daemon(t, scripted{fails: []string{"go.lint"}})
	built := create(t, client)

	ended := wait(t, client, built.GetId())
	if ended.GetState() != buildv1.Build_STATE_FAILED || ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE || ended.GetCounts().GetPassed() != 7 || ended.GetCounts().GetFailed() != 1 {
		t.Errorf("the build ended %s, %s with %d passed and %d failed, want failed, BUILD_FAILURE with 7 and 1", ended.GetState(), ended.GetExitCode(), ended.GetCounts().GetPassed(), ended.GetCounts().GetFailed())
	}

	listed, err := client.ListBuildActions(context.Background(), &buildv1.ListBuildActionsRequest{BuildId: built.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	var failed []string
	for _, action := range listed.GetActions() {
		if action.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED {
			failed = append(failed, action.GetLabel())
		}
	}
	if len(failed) != 1 || failed[0] != "//hello:go.lint" {
		t.Fatalf("the failed actions are %v, want //hello:go.lint alone", failed)
	}

	logs, err := logsOf(client, built.GetId(), "//hello:go.lint")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs[0].GetText() != "main.go:3: something is wrong" {
		t.Errorf("the action's output is %v, want its two lines", logs)
	}
}

func TestABuildExecutesItsActionsOnTheGridAndTheNextIsAnsweredFromWhatItKept(t *testing.T) {
	t.Parallel()
	grid := reapitest.Dial(t)
	workspace := t.TempDir()
	write(t, workspace, "hello/go.mod", "module example.com/hello\n\ngo 1.27\n")
	write(t, workspace, "hello/main.go", fmt.Sprintf("package main\n\nfunc main() { println(%d) }\n", time.Now().UnixNano()))
	testpins.Go(t, workspace)
	client := serve(t, grid, workspace, true).builds

	first := wait(t, client, create(t, client).GetId())
	if first.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		actions, _ := client.ListBuildActions(context.Background(), &buildv1.ListBuildActionsRequest{BuildId: first.GetId()})
		t.Fatalf("the build ended %s (%s): %v", first.GetExitCode(), first.GetFailure(), actions.GetActions())
	}
	// On plain REAPI the module is linted as a whole. Compile, lint and
	// format read the unique source. Listing dependencies and compiling
	// the dependencies and standard library in both modes may hit cache.
	listed, err := client.ListBuildActions(context.Background(), &buildv1.ListBuildActionsRequest{BuildId: first.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	var executed []string
	for _, action := range listed.GetActions() {
		if action.GetProvenance() == buildv1.Provenance_PROVENANCE_EXECUTED {
			executed = append(executed, action.GetLabel())
		} else if !strings.Contains(action.GetLabel(), ":go.compile-dependencies") && !strings.Contains(action.GetLabel(), ":go.compile/std") && !strings.HasSuffix(action.GetLabel(), ":go.vet-dependencies") && !strings.HasSuffix(action.GetLabel(), ":go.list-dependencies") {
			t.Errorf("%s was answered from what the grid kept, though no run before read its source", action.GetLabel())
		}
	}
	if len(listed.GetActions()) != 8 || int(first.GetCost().GetActionsExecuted()) != len(executed) || len(executed) < 3 {
		t.Errorf("of %d actions, %d were executed (%v), as the cost says %d; want 8, of which every one that reads the source", len(listed.GetActions()), len(executed), executed, first.GetCost().GetActionsExecuted())
	}

	second := wait(t, client, create(t, client).GetId())
	if second.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS || second.GetCounts().GetPassed() != 8 || second.GetCost().GetActionsExecuted() != 0 {
		t.Errorf("the second build ended %s with %d passed and %d executed; want all 8 answered from the grid's cache", second.GetExitCode(), second.GetCounts().GetPassed(), second.GetCost().GetActionsExecuted())
	}
	t.Logf("first build %s, second %s", first.GetCost().GetWallTime().AsDuration().Round(time.Millisecond), second.GetCost().GetWallTime().AsDuration().Round(time.Millisecond))
}

func TestABuildThatDoesNotExistIsNotFound(t *testing.T) {
	t.Parallel()
	client := daemon(t, scripted{})

	_, err := client.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: "build_nothing"})

	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("err = %v, want not found", err)
	}
}

// readWith is the version control system the tests' directories are
// read with: the one a build daemon gives a build (lifecycle.Serve).
func readWith() directory.System { return chosen.System() }
