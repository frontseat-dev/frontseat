package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// esbuildPackage is a package of esbuild, whose build script no plugin
// reads.
const esbuildPackage = `{"name":"web","scripts":{"build":"esbuild src/index.ts --bundle --outfile=dist/index.js"},"devDependencies":{"esbuild":"0.28.2"}}`

// esbuildRefusal is why the esbuild plugin refuses a package's compile:
// no configuration of esbuild's says what it bundles and where.
func esbuildRefusal() *statuspb.Status {
	const (
		message = "esbuild has no configuration that says what it bundles and where it writes: its build is said by an action of the Component"
		help    = "Write the build as an action of the package's Component (spec.frontseat.actions in its catalog-info.yaml), with its command and the outputs esbuild leaves, and list the esbuild plugin no longer."
	)
	detail := func(message proto.Message) *anypb.Any {
		wrapped, err := anypb.New(message)
		if err != nil {
			panic(err)
		}
		return wrapped
	}
	return &statuspb.Status{Code: int32(codes.Unimplemented), Message: "app/package.json: " + message + ". " + help, Details: []*anypb.Any{
		detail(&errdetails.ErrorInfo{Reason: "BUILD_NOT_DESCRIBED_NOT_SERVED", Domain: "esbuild.plugins.frontseat.dev"}),
		detail(&typev1.Diagnostic{RuleId: "esbuild/build-not-described-not-served", Message: message, SourceLocation: &typev1.SourceLocation{Path: "app/package.json"}, Help: help}),
	}}
}

func esbuildFixture() conformance.Fixture {
	return installedFixture("esbuild", "esbuild-package", files{"app/package.json": esbuildPackage},
		files{"app/package.json": `{"name":"library","scripts":{"build":"esbuild a.ts --outdir=dist"}}`},
		files{"app/package.json": `{"name":" ","devDependencies":{"esbuild":"0.28.2"}}`},
		[]conformance.Observation{{Import: "read", Argument: "app/package.json", Found: true}},
		&pluginv1.Action{Name: "compile", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Refusal: esbuildRefusal()})
}

func BenchmarkEsbuildAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "esbuild")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "esbuild", files{"app/package.json": esbuildPackage}, request)
}

// `go test -run '^$' -bench '^BenchmarkEsbuildAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine, FRONTSEAT_TEST_ARTIFACTS from
// prepare-modules) measured 176–247 us, on a shared machine, and 483–484
// allocations on 2026-12-04: package.json read for what it depends on and
// then whole, and one refused action held by the host.
func TestBudgetOfEsbuildAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 495}, BenchmarkEsbuildAnalyze)
}
