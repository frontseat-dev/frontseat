package build

import (
	"sort"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/core/telemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testforge"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// traced serves the build API over a workspace, recording the spans of
// its runs.
func traced(t *testing.T, workspace string, mounted bool) (clients, *tracetest.SpanRecorder) {
	t.Helper()
	recorder, signals := recording(t)
	return serveAs(t, configuration{Workspace: workspace, Mounted: mounted, Executor: scripted{}, Telemetry: signals}), recorder
}

// counted is how many spans ended, by name.
func countSpans(spans []sdktrace.ReadOnlySpan) string {
	counts := map[string]int{}
	for _, span := range spans {
		counts[span.Name()]++
	}
	var out []string
	for name, count := range counts {
		out = append(out, name+" "+strings.Repeat("|", count))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// Where a run's time went is read from its trace: one trace for a run,
// a span for each thing it did, each beneath what it was done for.
func TestARunIsOneTraceOfWhatItDid(t *testing.T) {
	t.Parallel()
	c, recorder := traced(t, oneModule(t), true)

	run := wait(t, c.builds, create(t, c.builds).GetId())

	if run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		t.Fatalf("the run ended %v %s", run.GetState(), run.GetExitCode())
	}
	all := recorder.Ended()
	var pipeline sdktrace.ReadOnlySpan
	for _, span := range all {
		if span.Name() == "BUILD build" {
			pipeline = span
		}
	}
	if pipeline == nil {
		t.Fatal("no pipeline span")
	}
	var spans, excerpted []sdktrace.ReadOnlySpan
	for _, span := range all {
		if span.SpanContext().TraceID() != pipeline.SpanContext().TraceID() {
			continue
		}
		// The plugin is asked what of the module's files what lists reads
		// as each such action is staged, and once more where two were
		// staged at once before either was answered.
		if asked(span) == "Excerpt" {
			excerpted = append(excerpted, span)
			continue
		}
		spans = append(spans, span)
	}
	if len(excerpted) == 0 {
		t.Error("the plugin was never asked what of its files what lists the module reads")
	}
	stages := map[string]bool{}
	for _, span := range spans {
		if span.Name() == "stage" {
			stages[span.SpanContext().SpanID().String()] = true
		}
	}
	for _, span := range excerpted {
		if !stages[span.Parent().SpanID().String()] {
			t.Errorf("the plugin was asked for excerpts beneath %s, want beneath what stages an action", span.Parent().SpanID())
		}
	}
	// One module: its files are listed once, the plugin is asked to find
	// it once, to plan it once from what its two evaluations left (the go
	// command's listing of what it is built of, whole, for linux/amd64,
	// and of it for linux/arm64) and, once each of its two checks has
	// ended, what the check found; its two evaluations, six actions and
	// the standard library's two compiles are each staged and run. The
	// tool they name is fetched once (what confines them is the worker's
	// own); and mise is asked what it puts in their environment once for
	// each environment they run in: that of the actions that run the go
	// command, that of gofmt, which is told nothing of it, the
	// evaluation's of linux/arm64, which names its platform, that of
	// what lists what the module is built of, whole, which is told how
	// to keep its cache, that of what lists what the module is built
	// with, which is told the order to list in, that of what compiles
	// it, which is told of no workspace, and that of what compiles the
	// standard library, which is told only what its key holds.
	if got, want := countSpans(spans), "BUILD build |, POST |, action |||||||||||, environment ||||||||, evaluate |, execute |, plan |, plugin ||||, snapshot |, stage |||||||||||, tool |"; got != want {
		t.Errorf("the run's spans are %s, want %s", got, want)
	}
	byID := map[string]sdktrace.ReadOnlySpan{}
	for _, span := range spans {
		byID[span.SpanContext().SpanID().String()] = span
	}
	evaluations := 0
	for _, span := range spans {
		if span.SpanContext().TraceID() != spans[0].SpanContext().TraceID() {
			t.Errorf("%s is in a trace of its own", span.Name())
		}
		above := byID[span.Parent().SpanID().String()]
		want := map[string]string{"POST": "", "BUILD build": "POST", "snapshot": "BUILD build", "evaluate": "BUILD build", "plan": "BUILD build", "execute": "BUILD build", "plugin": "evaluate", "action": "execute", "stage": "action", "tool": "stage", "environment": "stage"}[span.Name()]
		if got := ""; above != nil {
			got = above.Name()
			// The plugin is asked under evaluate, and, what a check found,
			// under the check's action.
			if span.Name() == "plugin" && got == "action" {
				want = "action"
			}
			// An evaluation runs as the workspace is evaluated, before
			// anything is executed.
			if span.Name() == "action" && got == "evaluate" {
				want = "evaluate"
				evaluations++
			}
			if got != want {
				t.Errorf("%s is beneath %q, want %q", span.Name(), got, want)
			}
		} else if want != "" {
			t.Errorf("%s is beneath nothing, want %q", span.Name(), want)
		}
	}
	if evaluations != 3 {
		t.Errorf("%d actions ran as the workspace was evaluated, want its three evaluations", evaluations)
	}
}

// A plugin is asked about each module of a repository on its own, so
// that what it answered for one holds whatever becomes of another, and
// about a module that was handed another once more.
func TestAPluginIsAskedAboutEachModuleOfARepository(t *testing.T) {
	t.Parallel()
	forge := testforge.Make(t)
	c, recorder := traced(t, t.TempDir(), false)
	brought(t, c, nil, taken(forge, "services"))

	wait(t, c.builds, create(t, c.builds).GetId())

	var methods []string
	excerpts := 0
	for _, span := range recorder.Ended() {
		switch method := asked(span); method {
		case "":
		case "Excerpt":
			excerpts++
		default:
			methods = append(methods, method)
		}
	}
	sort.Strings(methods)
	// What lists each module is given its files as their excerpts, which
	// the plugin is asked for as it is staged, at least once.
	if excerpts == 0 {
		t.Error("the plugin was never asked for an excerpt")
	}
	// services holds two modules, and hello requires greet: each is
	// found by a call of its own and planned by one, from what the go
	// command listed of it, hello's actions are told of greet by one,
	// and each module's two checks are asked what they found.
	if got := strings.Join(methods, " "); got != "Analyze Analyze Arrange Plan Plan Report Report Report Report" {
		t.Errorf("the plugin was asked %q, want an Analyze and a Plan for each of the two modules, one Arrange for the module that was handed one, and a Report for each of the four checks", got)
	}
}

func traceSignals(t testing.TB, provider *sdktrace.TracerProvider) *telemetry.Signals {
	t.Helper()
	signals, err := telemetry.New(provider, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return signals
}

// asked is the method a span of a call of a plugin asked, and nothing of
// another span.
func asked(span sdktrace.ReadOnlySpan) string {
	if span.Name() != "plugin" {
		return ""
	}
	for _, attribute := range span.Attributes() {
		if attribute.Key == "method" {
			return attribute.Value.AsString()
		}
	}
	return ""
}
