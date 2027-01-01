// Package buildtest starts a daemon for a test: the build, as a build
// daemon serves it, and what fills its directory beside it, as a box's
// supervisor holds it, in one process, over a workspace directory, with
// the Go and Backstage plugins, running actions on the grid of the
// local stack. A test then speaks to
// it as any client does, through the build API at the address returned,
// and tells it what to hold as the control plane does (Bring), through
// its source API, which no client reaches, its entities resolved as the
// control plane resolves them, through a fake Backstage.
package buildtest

import (
	"context"
	"errors"

	"maps"

	"net/http/httptest"
	"slices"
	"sync"

	"testing"

	"github.com/frontseat-dev/frontseat/build/daemon/service"
	"github.com/frontseat-dev/frontseat/common/vcs/chosen"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

var (
	fixturePlugins = sync.OnceValues(func() ([][]byte, error) {
		return loadPlugins([]string{"go", "backstage", "release", "container", "postgres", "npm", "yarn", "jest"})
	})

	// observed are the signals each daemon a test starts exports
	// through, by the test's name (Observe).
	observed sync.Map
)

// Observe has every daemon t starts from now on export its traces,
// metrics and logs over OTLP/gRPC to endpoint (http://host:port), as
// often as the SDK does unless told otherwise, as telemetry.Setup's
// providers do, and no daemon of another test: a test that observes its builds
// runs beside the others, where the variables of OpenTelemetry's SDK
// would tell every daemon of the process. What the daemons hold is
// exported when the test ends, before endpoint is let go of, where t
// was given it before. What telemetry.Setup makes of those variables
// is held by its own tests.
func Observe(t testing.TB, endpoint string) {
	t.Helper()
	ctx := context.Background()
	traces, err := otlptracegrpc.New(ctx, otlptracegrpc.WithEndpointURL(endpoint))
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithEndpointURL(endpoint))
	if err != nil {
		t.Fatal(err)
	}
	logs, err := otlploggrpc.New(ctx, otlploggrpc.WithEndpointURL(endpoint))
	if err != nil {
		t.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(traces))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics)))
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(logs)))
	signals, err := telemetry.New(tp, mp, lp)
	t.Cleanup(func() {
		observed.Delete(t.Name())
		if err := telemetry.Ended(func(ctx context.Context) error {
			signals.Flushed(ctx)
			return errors.Join(tp.Shutdown(ctx), mp.Shutdown(ctx), lp.Shutdown(ctx))
		}); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	observed.Store(t.Name(), signals)
}

// Start serves the build API over an empty workspace directory and
// returns its address. It skips the test where no grid answers.
func Start(t testing.TB, workspace string) string { return Serve(t, workspace, false, Options{}).URL }

// StartWith is Start, the daemon given what options say beside the grid.
func StartWith(t testing.TB, workspace string, options Options) string {
	return Serve(t, workspace, false, options).URL
}

// Mounted serves the API over a directory of the test's, one repository,
// which the daemon is given and does not bring. Additional
// Wasm modules let contract specs exercise SDK fixtures beside the real plugins.
func Mounted(t testing.TB, checkout string, additionalPlugins ...[]byte) string {
	return MountedWith(t, checkout, Options{Plugins: additionalPlugins})
}

// Options are what a daemon a test starts is given beside the grid.
type Options struct {
	// PluginNames selects the exact set of installed plugins for a checkout.
	// A nil slice selects the standard fixture plugins.
	PluginNames []string
	// Plugins are Wasm modules it loads beside the real plugins.
	Plugins [][]byte
	// Rewrites send a download's address elsewhere (the settings'
	// grid.rewrites): a regular expression over it to what replaces it.
	Rewrites map[string]string
	// Platform overrides the default worker properties for this daemon.
	Platform map[string]string
	// Platforms are the workers it is told of for an action that says
	// the platform it runs on (the settings' platforms): an <os>/<arch>
	// to the properties of the workers that run it.
	Platforms map[string]map[string]string
}

// MountedWith is Mounted, the daemon given what options say.
func MountedWith(t testing.TB, checkout string, options Options) string {
	return Serve(t, checkout, true, options).URL
}

// Server provides the public endpoint and access to the in-process build graph.
type Server struct {
	URL    string
	daemon *service.Daemon
}

func (s *Server) ReleaseInputs(ctx context.Context, request *buildv1.CreateReleaseRequest) (*buildv1.ReleasePlan, error) {
	inputs, _, err := s.daemon.ReleaseInputs(ctx, request)
	if err != nil {
		return nil, err
	}
	return inputs.Plan, nil
}

func loadPlugins(names []string) ([][]byte, error) {
	modules := make([][]byte, 0, len(names))
	for _, name := range names {
		module, err := testmodule.Plugin(name)
		if err != nil {
			return nil, err
		}
		modules = append(modules, module)
	}
	return modules, nil
}

func Serve(t testing.TB, workspace string, mounted bool, options Options) *Server {
	rewrites := options.Rewrites
	t.Helper()
	ctx := context.Background()
	signals, stop, err := telemetry.Setup(ctx, "frontseat")
	t.Cleanup(func() {
		if err := telemetry.Ended(stop); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if given, ok := observed.Load(t.Name()); ok {
		signals = given.(*telemetry.Signals)
	}
	ctx = signals.Context(ctx)
	var modules [][]byte
	if options.PluginNames == nil {
		modules, err = fixturePlugins()
	} else {
		modules, err = loadPlugins(options.PluginNames)
	}
	if err != nil {
		t.Fatal(err)
	}
	// A test's rewrites are tried in the order of their expressions: no
	// test gives two that match one download.
	ordered := make([]service.Rewrite, 0, len(rewrites))
	for _, from := range slices.Sorted(maps.Keys(rewrites)) {
		ordered = append(ordered, service.Rewrite{From: from, To: rewrites[from]})
	}

	platform := options.Platform
	if platform == nil {
		platform = testgrid.Platform()
	}
	daemon, err := service.New(ctx, service.Config{
		Workspace: workspace, Mounted: mounted, System: chosen.System(),
		Plugins:  append(append([][]byte(nil), modules...), options.Plugins...),
		Grid:     service.Grid{Address: testgrid.Address(t), Assets: testgrid.Assets(t), Rewrites: ordered},
		Platform: platform, Platforms: options.Platforms, Builds: t.TempDir(), Telemetry: signals,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(daemon.Close)
	srv := httptest.NewServer(daemon.Handler)
	t.Cleanup(srv.Close)
	return &Server{URL: srv.URL, daemon: daemon}
}
