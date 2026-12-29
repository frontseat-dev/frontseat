package service

import (
	"context"
	"fmt"
	"io"
	"time"

	"google.golang.org/grpc"

	"github.com/frontseat-dev/frontseat/build/daemon/directory"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution/access"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/grid/embedded"
	"github.com/frontseat-dev/frontseat/core/poll"
	"github.com/frontseat-dev/frontseat/core/telemetry"
)

// Rewrite is one rule of which proxy stands in for a public site a
// download names (download.Rewrite).
type Rewrite = download.Rewrite

// Grid names the standard Remote Execution API used for this daemon's
// actions, and the grid's asset service, which fetches what a shared
// fetch downloads: its address, and which proxy of the grid's stands in
// for each public site a download names (download.Config). A daemon
// without an asset service sends verified downloads to network workers.
type Grid struct {
	Address string
	// Instance is the grid's instance the daemon's actions are looked up
	// in first and run under; Reads are the other instances they are
	// looked up in, in order, before one is run (reapi.Config).
	Instance string
	Reads    []string
	Assets   string
	// Rewrites are taken in the order given: the first that matches.
	Rewrites []Rewrite
	// TLS asks the grid and its asset service over TLS, known by the
	// system's authorities; Authorities names a PEM file of the
	// authorities they are known by instead. Token names a file holding
	// the bearer token the grid admits this daemon by, read again for
	// every call and never sent in the clear. A daemon given none of
	// them asks in the clear, as the local stack's grid is asked.
	TLS         bool
	Authorities string
	Token       string
	// Known is what the authorities' file held when the daemon's
	// settings were read: the grid is known by those bytes, which the
	// daemon is identified by, and the file is not read again.
	Known []byte
}

// Check says what is wrong with how the grid is to be asked, before
// anything is dialled: a token with no TLS, a file that is not there or
// holds no authority or no token. It never repeats what a token file held.
func (g Grid) Check() error { return g.access().Check() }

// Authorities is what a file of the authorities the grid is known by
// holds, read from what is open of it, file, for whoever reads it once
// and knows the grid by it (Known): no more than such a file may hold.
func Authorities(r io.Reader, file string) ([]byte, error) {
	return access.Authorities(r, file)
}

// access is how the grid and its asset service are asked.
func (g Grid) access() access.Config {
	return access.Config{TLS: g.TLS, Authorities: g.Authorities, Known: g.Known, Token: g.Token}
}

// Config is the source, plugins and services a build daemon owns.
type Config struct {
	Workspace string
	Mounted   bool
	// System is the version control system the directory's repositories
	// are read with.
	System directory.System
	Builds string
	// Compiled is the directory compiled plugins are kept in, shared by
	// every daemon of the user who starts them (pluginhost.Compiled);
	// none, each daemon compiles its plugins as it starts.
	Compiled string
	Plugins  [][]byte
	// LocalStorage selects trusted host execution with a private cache.
	// The daemon takes ownership of the connection.
	LocalStorage            *grpc.ClientConn
	WorkerCPU, WorkerMemory int64
	// OutputCache opens the private disk cache on the first remote output read.
	OutputCache func(context.Context) (*grpc.ClientConn, error)
	Grid        Grid
	Platform    map[string]string
	// Platforms are the properties of the workers of each platform an
	// action may say it runs on, by its name (Action.platform).
	Platforms map[string]map[string]string
	Telemetry *telemetry.Signals
	// Files is the file what the daemon knows of the directory's files
	// is saved in when it ends and read from when it starts, in its
	// state and never beneath the directory; Program is the program the
	// daemon is, by content: one saved by another is not read.
	Files, Program string
	// Given are the variables of where the daemon runs that what
	// publishes a release may be given, each by its name.
	Given []string
	// Log is where the daemon says what a person who reads its log
	// should know of it, a line each; none, it is said to telemetry
	// alone.
	Log io.Writer
	// Made is what the daemon is made of, its settings, the plugins and
	// authorities they name, the directory of plugins as it was listed
	// and its program, each as it looked as the daemon opened it, held
	// to the very bytes it read (source.Beside, source.Looks.Read,
	// source.Looks.Lists): a wait for what a build read to change looks
	// at it too, and returns where it was written since, for the
	// command that waits to start the daemon of it as it is.
	Made *source.Looks
}

// LaunchAction serves the embedded runner in its own process.
func LaunchAction(ctx context.Context, directory string) error {
	return embedded.Launch(ctx, directory)
}

// Embedded shares storage and resource reservations between checkouts.
// Commands run in the caller, never in the shared storage service.
func Embedded(ctx context.Context, storage *grpc.ClientConn) (*reapi.Grid, error) {
	return reapi.Embedded(ctx, storage, embedded.NewRunner(storage, 0, 0))
}

// New opens the grid and plugin runtime, then serves the build API. Close
// joins runs before releasing those owned services.
func New(ctx context.Context, config Config) (*Daemon, error) {
	ctx = config.Telemetry.Context(ctx)
	var grid *reapi.Grid
	var err error
	if config.LocalStorage != nil {
		if config.Grid.Address != "" {
			return nil, fmt.Errorf("cannot select both embedded and remote execution")
		}
		grid, err = reapi.Embedded(ctx, config.LocalStorage, embedded.NewRunner(config.LocalStorage, config.WorkerCPU, config.WorkerMemory))
	} else {
		grid, err = dial(ctx, config.Grid, config.Log)
	}
	if err != nil {
		return nil, err
	}
	if config.LocalStorage == nil && config.OutputCache != nil {
		grid.CacheOutputs(config.OutputCache)
	}
	var downloads *download.Client
	if config.Grid.Assets != "" {
		downloads, err = download.Dial(ctx, download.Config{Address: config.Grid.Assets, Instance: config.Grid.Instance, Rewrites: config.Grid.Rewrites, Access: config.Grid.access()})
	} else {
		downloads, err = download.Direct(grid, config.Platform, download.Config{Rewrites: config.Grid.Rewrites, Access: config.Grid.access()})
	}
	if err != nil {
		grid.Close()
		return nil, err
	}
	closeDownloads := func() { _ = downloads.Close() }
	// Compiled plugins kept on disk only ever save time: where they
	// cannot be, the daemon says why and compiles them in memory.
	if config.Compiled != "" {
		if err := pluginhost.Compiled(config.Compiled); err != nil && config.Log != nil {
			fmt.Fprintf(config.Log, "compiled plugins are not kept on disk, and are compiled as the daemon starts: %v\n", err)
		}
	}
	host, err := pluginhost.New(ctx)
	if err != nil {
		closeDownloads()
		grid.Close()
		return nil, err
	}
	release := func() { _ = host.Close(context.Background()); closeDownloads(); _ = grid.Close() }
	loaded, err := host.LoadAll(ctx, config.Plugins)
	if err != nil {
		release()
		return nil, err
	}
	var names []string
	for _, plugin := range loaded {
		names = append(names, plugin.Description.GetName())
	}
	daemon, err := newDaemon(configuration{
		Workspace: config.Workspace, Mounted: config.Mounted, System: config.System, Builds: config.Builds, Files: config.Files, Program: config.Program,
		Plugins: loaded, Executor: grid, Downloads: downloads, Platform: config.Platform, Platforms: config.Platforms, Telemetry: config.Telemetry, Given: config.Given, Log: config.Log, Made: config.Made,
	})
	if err != nil {
		release()
		return nil, err
	}
	daemon.release, daemon.Plugins = release, names
	return daemon, nil
}

// A grid started beside the daemon may take a moment to answer. One that
// answers that it does not admit the daemon has answered; so has one that
// was reached and cannot be asked over TLS as the daemon was told to ask
// it, and a daemon that cannot read its token (reapi.Settled). What a
// person should know of the grid as it is asked is said in said, where
// it is given (reapi.Config.Log).
func dial(ctx context.Context, config Grid, said io.Writer) (*reapi.Grid, error) {
	if config.Address == "" {
		return nil, fmt.Errorf("no grid: the settings say none (grid.address)")
	}
	deadline := time.Now().Add(30 * time.Second)
	var grid *reapi.Grid
	var dialed error
	err := poll.Until(ctx, time.Second, func() (bool, error) {
		// Before each dial: a file that became something else since the
		// daemon started is said so as it is at the start.
		if err := config.Check(); err != nil {
			return false, err
		}
		grid, dialed = reapi.Dial(ctx, reapi.Config{Address: config.Address, Instance: config.Instance, Reads: config.Reads, Access: config.access(), Log: said})
		return dialed == nil || reapi.Settled(dialed) || time.Now().After(deadline), nil
	})
	if err != nil {
		return nil, err
	}
	return grid, dialed
}
