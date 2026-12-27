package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// evaluatedWorkspace is a workspace of the evaluating example's
// projects, each evaluated given the whole repository and its own
// manifest, and planned a compile given both that leaves so many files,
// as a Go module's gathering of what it is built with leaves thousands:
// what each Plan answers is more than half a megabyte, and what a daemon
// keeps of the workspace more than its limits (retainedWireBytes). A
// file beside each project, notes.txt, is read by nothing but what is
// given the whole repository. It is served by a daemon whose runs'
// spans are recorded.
func evaluatedWorkspace(t testing.TB, projects, outputs int) (clients, *tracetest.SpanRecorder, string) {
	t.Helper()
	checkout := t.TempDir()
	write(t, checkout, "frontseat.yaml", "plugins: {evaluating: {}}\n")
	for i := range projects {
		// Each project's own, as a module's are: a text many answers
		// share is kept once (keptWire).
		stem := fmt.Sprintf("p%02d-%s", i, strings.Repeat("gathered-module-file", 6))
		write(t, checkout, fmt.Sprintf("p%02d/evaluating.txt", i), fmt.Sprintf("many %d %s\n", outputs, stem))
		write(t, checkout, fmt.Sprintf("p%02d/notes.txt", i), "notes\n")
	}
	// What a build reads before it has settled holds a kept evaluation
	// to nothing (source.Holding): the files are as a checkout's are.
	settled(t, checkout)
	plugins, err := evaluatingPlugin()
	if err != nil {
		t.Fatal(err)
	}
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
	c := serveWith(t, configuration{Workspace: checkout, Mounted: true, Executor: &evaluatingGrid{}, Telemetry: traceSignals(t, provider)}, plugins)
	return c, recorder, checkout
}

// evaluatedProjects and evaluatedOutputs are the size of the workspace
// a budget holds a build of: what it keeps is some 13 MB, more than a
// daemon's limits.
const evaluatedProjects, evaluatedOutputs = 24, 4000

// keptOf says of the spans of a run, from one of them on, whether its
// evaluation was kept (the evaluate span's retained), and how many of
// its actions were evaluations run or answered again.
func keptOf(recorder *tracetest.SpanRecorder, from int) (retained bool, evaluations int) {
	for _, span := range recorder.Ended()[from:] {
		for _, attribute := range span.Attributes() {
			switch {
			case span.Name() == "evaluate" && attribute.Key == "retained":
				retained = attribute.Value.AsBool()
			case span.Name() == "action" && strings.HasSuffix(attribute.Value.Emit(), ".evaluate"):
				evaluations++
			}
		}
	}
	return retained, evaluations
}

// A workspace whose evaluations are given the whole repository, and
// whose Plans answer more than a daemon keeps, is evaluated and planned
// once: a build again in which nothing changed rests on the evaluation
// and plan kept, though they are over the limits, and runs no evaluation
// again, nor makes one ready to run. The control: a file only what is
// given the whole repository reads, changed, has every evaluation run
// again, and what was planned is still kept, each leaving what it left.
func TestAnEvaluatedWorkspaceOverWhatADaemonKeepsIsKeptForItsNextBuild(t *testing.T) {
	t.Parallel()
	c, recorder, checkout := evaluatedWorkspace(t, evaluatedProjects, evaluatedOutputs)
	buildPassing(t, c)
	from := len(recorder.Ended())
	buildPassing(t, c)
	stats, err := c.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stats.WireBytes <= retainedWireBytes {
		t.Fatalf("the workspace keeps %d bytes, within the %d a daemon keeps: it holds nothing beyond its limits", stats.WireBytes, retainedWireBytes)
	}
	if stats.Evaluations != 1 {
		t.Errorf("built twice with nothing changed, the workspace was evaluated %d times: what it rests on was let go of at its limits", stats.Evaluations)
	}
	retained, evaluations := keptOf(recorder, from)
	if !retained {
		t.Error("the second build's evaluation was not the one kept")
	}
	if evaluations != 0 {
		t.Errorf("the second build ran or made ready %d evaluations again, though nothing they were given changed", evaluations)
	}
	const manifest = "p03/evaluating.txt"
	content, err := os.ReadFile(filepath.Join(checkout, manifest))
	if err != nil {
		t.Fatal(err)
	}
	write(t, checkout, manifest, string(content))
	from = len(recorder.Ended())
	buildPassing(t, c)
	if retained, evaluations := keptOf(recorder, from); !retained || evaluations != 0 {
		t.Errorf("after saving identical manifest retained=%v, evaluations=%d", retained, evaluations)
	}
	write(t, checkout, "p03/notes.txt", "notes, changed\n")
	from = len(recorder.Ended())
	buildPassing(t, c)
	retained, evaluations = keptOf(recorder, from)
	if !retained || evaluations != evaluatedProjects {
		t.Errorf("with a file of the repository changed, the evaluation kept is %v and %d evaluations ran again; want it kept and all %d run", retained, evaluations, evaluatedProjects)
	}
	after, err := c.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Evaluations != 1 || after.Plans != stats.Plans {
		t.Errorf("with a file only the evaluations read changed, the workspace was evaluated %d times and planned %d more; want the plan kept", after.Evaluations, after.Plans-stats.Plans)
	}
}

// BenchmarkAnEvaluatedWorkspaceUnchanged is a build, with nothing
// changed since the build before, of a workspace whose evaluations are
// given the whole repository and whose Plans answer more than a daemon
// keeps (evaluatedWorkspace).
func BenchmarkAnEvaluatedWorkspaceUnchanged(b *testing.B) {
	c, recorder, _ := evaluatedWorkspace(b, evaluatedProjects, evaluatedOutputs)
	buildPassing(b, c)
	from := len(recorder.Ended())
	for b.Loop() {
		buildPassing(b, c)
	}
	report(b, recorder, from, b.N)
	if retained, evaluations := keptOf(recorder, from); !retained || evaluations != 0 {
		b.Fatalf("a build with nothing changed kept the evaluation %v and ran %d evaluations again", retained, evaluations)
	}
}

// What a build of such a workspace in which nothing changed may cost.
// Measured 2026-12-19 on an Apple M4 Max, five runs of `go test -run
// '^TestBudgetOfAnEvaluatedWorkspaceUnchanged$' -v ./build/daemon/service/`:
// 168.7 to 177.7 ms and 2,055,551 to 2,055,562 allocations, the median
// 175.6 ms and 2,055,553. The time allowed is ten times the median, the
// allocations a tenth more, as the thousand modules' are. Most of it is
// staging the 24 compiles given the whole repository, each told 192,000
// patterns of the places left out; no evaluation is run or staged, and
// nothing is planned. Before the evaluation and plan were kept over the
// limits, a build of it evaluated and planned the workspace again, and
// the test of it took 138 s where it now takes 5.
func TestBudgetOfAnEvaluatedWorkspaceUnchanged(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1750 * time.Millisecond, Allocs: 2_261_000}, BenchmarkAnEvaluatedWorkspaceUnchanged)
}
