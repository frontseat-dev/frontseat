package service

import (
	"fmt"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	"github.com/frontseat-dev/frontseat/internal/testing/testworkload"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// thousand is a workspace of a thousand Go modules, in groups of ten:
// the first of each group is required by the nine after it. Each has
// three files of Go.
func thousand(t testing.TB) string {
	t.Helper()
	workspace := t.TempDir()
	for i := range 1000 {
		name := fmt.Sprintf("m%04d", i)
		mod := "module example.com/" + name + "\n\ngo 1.27\n"
		if first := i - i%10; first != i {
			mod += fmt.Sprintf("\nrequire example.com/m%04d v0.0.0\n", first)
		}
		write(t, workspace, name+"/go.mod", mod)
		write(t, workspace, name+"/main.go", "package main\n\nfunc main() { println(word()) }\n")
		write(t, workspace, name+"/word.go", "package main\n\nfunc word() string { return \""+name+"\" }\n")
		write(t, workspace, name+"/word_test.go", "package main\n\nimport \"testing\"\n\nfunc TestWord(t *testing.T) {\n\tif word() == \"\" {\n\t\tt.Fatal()\n\t}\n}\n")
	}
	testpins.Go(t, workspace)
	return workspace
}

// phases is how long each part of the newest run took, by the name of
// its span, and how many spans of each name there were.
func phases(recorder *tracetest.SpanRecorder, from int) (took map[string]time.Duration, count map[string]int) {
	took, count = map[string]time.Duration{}, map[string]int{}
	for _, span := range recorder.Ended()[from:] {
		took[span.Name()] += span.EndTime().Sub(span.StartTime())
		count[span.Name()]++
		if span.Name() == "action" {
			for _, a := range span.Attributes() {
				if a.Key == "frontseat.action.replayed" && a.Value.AsBool() {
					count["replayed"]++
				}
				if a.Key == "frontseat.action.edge_replayed" && a.Value.AsBool() {
					count["edge_replayed"]++
				}
				if a.Key == "frontseat.action.outputs_reused" && a.Value.AsBool() {
					count["outputs_reused"]++
				}
			}
		}
	}
	return took, count
}

// A build of a workspace of a thousand modules, through the daemon and
// its plugin, with a grid that asks what every input held and runs
// nothing. Each benchmark reports where the time went, from the run's
// trace: the first build of a daemon, a build with nothing changed, and
// a build with one file changed.

// daemonOver serves a workspace, recording the spans of its runs.
func daemonOver(b testing.TB, workspace string) (clients, *tracetest.SpanRecorder) {
	b.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	b.Cleanup(func() { _ = provider.Shutdown(b.Context()) })
	config := thousandConfig(workspace)
	config.Telemetry = traceSignals(b, provider)
	return serveAs(b, config), recorder
}

func thousandConfig(workspace string) configuration {
	return configuration{Workspace: workspace, Mounted: true, Executor: asking{edited: &sync.Once{}}}
}

// buildPassing builds the workspace and holds the run to having passed.
func buildPassing(b testing.TB, c clients) {
	b.Helper()
	run := wait(b, c.builds, create(b, c.builds).GetId())
	if run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		b.Fatalf("the run ended %v %s: %s", run.GetState(), run.GetExitCode(), run.GetFailure())
	}
}

// report says where the time of the runs since a span went, for each of
// so many runs.
func report(b *testing.B, recorder *tracetest.SpanRecorder, from, runs int) {
	b.Helper()
	took, count := phases(recorder, from)
	for _, phase := range []string{"snapshot", "evaluate", "plugin", "plan", "execute", "stage"} {
		b.ReportMetric(float64(took[phase].Microseconds())/1000/float64(runs), phase+"-ms/op")
	}
	b.ReportMetric(float64(count["plugin"])/float64(runs), "asked/op")
	b.ReportMetric(float64(count["action"])/float64(runs), "actions/op")
	b.ReportMetric(float64(count["replayed"])/float64(runs), "replayed/op")
	b.ReportMetric(float64(count["outputs_reused"])/float64(runs), "outputs-reused/op")
	b.ReportMetric(float64(count["edge_replayed"])/float64(runs), "edge-replayed/op")
	b.ReportMetric(float64(count["stage"])/float64(runs), "staged/op")
}

func TestCleanChecksReplayWithTheirDependencies(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	write(t, root, "app/go.mod", "module example.com/app\n\ngo 1.27\n")
	write(t, root, "app/main.go", "package main\nfunc main() {}\n")
	settled(t, root)
	c, spans := daemonOver(t, root)
	buildPassing(t, c)
	from := len(spans.Ended())
	buildPassing(t, c)
	checks := map[string]bool{"//app:go.lint": false, "//app:go.format": false}
	for _, span := range spans.Ended()[from:] {
		name, replayed := "", false
		for _, attr := range span.Attributes() {
			switch attr.Key {
			case semconv.CICDPipelineTaskNameKey:
				name = attr.Value.AsString()
			case "frontseat.action.replayed":
				replayed = attr.Value.AsBool()
			}
		}
		if _, ok := checks[name]; ok {
			checks[name] = replayed
		}
	}
	for label, replayed := range checks {
		if !replayed {
			t.Errorf("%s did not reuse its clean report", label)
		}
	}
}

// BenchmarkAThousandModulesFirst is the first build of a daemon: every
// plugin is asked and every file read.
func BenchmarkAThousandModulesFirst(b *testing.B) {
	workspace := thousand(b)
	var recorder *tracetest.SpanRecorder
	from := 0
	for b.Loop() {
		b.StopTimer()
		var c clients
		c, recorder = daemonOver(b, workspace)
		from = len(recorder.Ended())
		b.StartTimer()
		buildPassing(b, c)
	}
	// The last daemon's run stands for each.
	report(b, recorder, from, 1)
}

// BenchmarkAThousandModulesUnchanged is a build with nothing changed
// since the build before.
func BenchmarkAThousandModulesUnchanged(b *testing.B) {
	c, recorder := daemonOver(b, thousand(b))
	buildPassing(b, c)
	from := len(recorder.Ended())
	for b.Loop() {
		buildPassing(b, c)
	}
	report(b, recorder, from, b.N)
}

// BenchmarkAThousandModulesOneFileChanged is a build with one file of
// one module changed since the build before.
func BenchmarkAThousandModulesOneFileChanged(b *testing.B) {
	workspace := thousand(b)
	c, recorder := daemonOver(b, workspace)
	buildPassing(b, c)
	from := len(recorder.Ended())
	benchmarkModuleEdit(b, workspace, c)
	report(b, recorder, from, b.N)
}

// Measure the same edit without recording a span per action.
func BenchmarkAThousandModulesOneFileChangedUntraced(b *testing.B) {
	workspace := thousand(b)
	c := serveAs(b, thousandConfig(workspace))
	buildPassing(b, c)
	benchmarkModuleEdit(b, workspace, c)
}

func benchmarkModuleEdit(b *testing.B, workspace string, c clients) {
	edit := 0
	for b.Loop() {
		b.StopTimer()
		edit++
		write(b, workspace, "m0500/word.go", fmt.Sprintf("package main\n\nfunc word() string { return \"edit %d\" }\n", edit))
		b.StartTimer()
		buildPassing(b, c)
	}
}

// Measured 2026-11-06 on an Apple M4 Max, three runs of `go test -run
// TestBudgetOfAThousandModules -v ./internal/server/`, a thousand
// modules, four thousand files and three thousand actions:
//
//	the first build      337 to 344 ms   2,234,000 allocations
//	nothing changed      94 to 97 ms     1,319,000
//	one file changed     95 to 96 ms     1,321,000
//
// The time allowed is ten times that, the allocations a tenth more.
//
// Measured again 2026-11-08 on the same machine, three runs of
// `go test -run '^$' -bench BenchmarkAThousand -benchmem -count=3
// ./build/daemon/service/`, once a module had four actions, a format check
// beside lint, compile and test, and each check that ended was asked
// what it found (Report), its answer kept with the run's others:
//
//	the first build      380 to 423 ms   3,477,000 to 3,480,000 allocations
//	nothing changed      103 to 174 ms   1,740,000 to 1,744,000
//	one file changed     102 to 104 ms   1,741,000 to 1,745,000
//
// Four thousand actions in place of three thousand, and two thousand
// checks read for their findings in the first build, are what the
// allocations more are; the 174 ms was one run among slower ones on a
// loaded machine. The budgets were raised to ten times and a tenth more
// of these in the change that gave a module its fourth action.
//
// Before a run asked once for what confines its actions and for each
// tool, looked for a module's files only beneath the module, and looked
// at a file it knew without opening it, the three took 4.96 s, 3.65 s
// and 4.08 s (`go test -run '^$' -bench BenchmarkAThousandModules
// -benchtime 3x ./internal/server/`, at 5b2c963).
//
// While the plugin was asked once about all the modules of a
// repository, they took 410, 150 and 377 ms, and the first build made
// 1,484,000 allocations: with one file changed the plugin was asked
// about all thousand modules, which was 244 ms of the 377. It is asked
// about each module on its own, several at once, and so about one
// module where one changed. The first build asks 1,900 times in place
// of 901, each an instance of the plugin and a request of its own,
// which is the 333,000 allocations more.
//
// The grid here is asked what an action is before it is asked to run
// it, as the daemon asks a grid now so as not to ask about an action it
// was answered for: 1,817,000, 1,010,000 and 1,010,000 allocations
// before, the rest being this grid's own way of saying what an action
// is, a hundred allocations an action. It answers at once either way,
// so these timings do not measure a remote grid request.
//
// A run's events are written to its record through a buffer, where each
// was a write of its own. These builds do not show it: with each event
// written on its own they take 105 ms with nothing changed, which is
// within what one run of them differs from the next. What holds it is
// TestEventsAreWrittenTogether.

// The owner raised its allocations on 2026-12-04 for the move to
// `go list`, to be brought back down: a module is planned from what its
// evaluations leave, the go command's listing of it for each platform,
// which two thousand evaluations more, their listings read and a Plan
// asked of each module cost. Measured that day on an Apple M4 Max, five
// runs of `go test -run '^TestBudgetOfAThousandModulesFirst$' -v
// ./build/daemon/service/`: 1.56 to 1.61 s and 5,329,976 to 5,341,638
// allocations, the median 5,334,456, where main (c47ee327) made
// 3,772,716 to 3,774,536. The allocations allowed are a tenth more than
// the median, as the others here; the time allowed still holds it.
//
// The owner raised the allocations of the three on 2026-12-09 for the
// actions that list and compile what a module is built with: each of
// the thousand modules has three actions more (list-dependencies,
// compile-dependencies and compile-dependencies-unoptimized), ten
// thousand a build where there were seven thousand, and each is
// planned, staged, asked of the grid and recorded as every action is.
// Measured that day on an Apple M4 Max, loaded, five runs of `go run
// ./specs/cmd/gate test -no-stack -only build/daemon/service -- -count=5
// -run TestBudgetOfAThousandModules -v`, beside main (2d5a6bf9), one
// run:
//
//	the first build      6,473,582 to 6,488,859, the median 6,486,295   main 5,561,705
//	nothing changed      2,223,832 to 2,227,192, the median 2,225,305   main 1,681,598
//	one file changed     2,227,733 to 2,230,913, the median 2,229,425   main 1,681,420
//
// which is 308 allocations for each action more in the first build and
// 181 and 183 in the others, where main makes 794 and 240 for each of
// its own: nothing of them costs more than another action does. The
// allocations allowed are three hundredths more than each median,
// where the budgets beside these allow a tenth more: the five runs
// were within three thousandths of each other (15,277, 3,360 and 3,180
// allocations from the least to the most), so three hundredths is ten
// times what they spread by, and a tenth would let two more actions'
// worth of allocations for each module in unseen. The
// times allowed are as they were.
//
// The owner raised the allocations of the three again on 2026-12-09 for
// what compiles what a module is built with of its workspace: 900 of
// the thousand modules require another, and each has two actions more
// (compile-workspace and compile-workspace-unoptimized), which the
// daemon keeps within 12 MiB (retainedWireBytes). Measured that day on
// an Apple M4 Max, five runs of `go run ./specs/cmd/gate test -no-stack
// -only build/daemon/service -- -count=5 -run TestBudgetOfAThousandModules
// -v`:
//
//	the first build      7,388,129 to 7,470,370, the median 7,390,937
//	nothing changed      2,755,619 to 2,767,666, the median 2,757,345
//	one file changed     2,757,572 to 2,766,676, the median 2,758,635
//
// The allocations allowed are three hundredths more than each median.
// The times allowed are as they were: 1.86 to 1.92 s, 0.24 to 0.25 s
// and 0.25 s were measured.
func TestBudgetOfAThousandModulesFirst(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 4300 * time.Millisecond, Allocs: 7_613_000}, BenchmarkAThousandModulesFirst)
}

func TestBudgetOfAThousandModulesUnchanged(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1750 * time.Millisecond, Allocs: 2_841_000}, BenchmarkAThousandModulesUnchanged)
}

func TestBudgetOfAThousandModulesOneFileChanged(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1050 * time.Millisecond, Allocs: 2_842_000}, BenchmarkAThousandModulesOneFileChanged)
}

// BenchmarkAThousandEntitiesUnchanged is a build, with nothing changed,
// of the workspace frontseat is measured beside other tools on: a
// thousand entities whose catalog files give each its three actions.
func BenchmarkAThousandEntitiesUnchanged(b *testing.B) {
	workspace := b.TempDir()
	if err := testworkload.Frontseat(workspace, testworkload.Shape{Modules: 1000, Group: 10, Salt: "budget"}); err != nil {
		b.Fatal(err)
	}
	c, recorder := daemonOver(b, workspace)
	buildPassing(b, c)
	from := len(recorder.Ended())
	for b.Loop() {
		buildPassing(b, c)
	}
	report(b, recorder, from, b.N)
}

// Measured 2026-11-06 on an Apple M4 Max, three runs of `go test -run
// TestBudgetOfAThousandEntitiesUnchanged -v ./internal/server/`: 64 to
// 66 ms and 590,000 allocations. The time allowed is ten times that,
// the allocations a tenth more.
//
// It took 170 ms while every event of the run was a write to its
// record and every catalog file was read and parsed for every build.
// The allocations hold the second: with the catalog files read again
// for every build, a build makes 1,027,000.
//
// Measured again 2026-11-09 with `go test -run
// TestBudgetOfAThousandEntitiesUnchanged -v ./build/` in server/: 617,200
// before an action's inputs named what it reads of others, and 633,000
// after, for 2,700 references: each is resolved among the workspace's
// actions and kept as what is read. It was 671,900 while what an action
// is handed was made anew for every action of every build; the budget
// is unchanged.
func TestBudgetOfAThousandEntitiesUnchanged(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 660 * time.Millisecond, Allocs: 650_000}, BenchmarkAThousandEntitiesUnchanged)
}

// Alternate overlapping targets from the same checked workspace. The
// second target can reuse its cache entry but must stage again when it
// was absent from the previous build.
func BenchmarkAThousandModulesSwitchTargets(b *testing.B) {
	c, recorder := daemonOver(b, thousand(b))
	build := func(targets ...string) {
		made, err := c.builds.CreateBuild(b.Context(), &buildv1.CreateBuildRequest{Targets: targets})
		if err != nil {
			b.Fatal(err)
		}
		if run := wait(b, c.builds, made.GetBuild().GetId()); run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
			b.Fatal(run.GetFailure())
		}
	}
	build("m0501/", "m0502/")
	from := len(recorder.Ended())
	for b.Loop() {
		build("m0502/")
		build("m0501/", "m0502/")
	}
	report(b, recorder, from, b.N*2)
}
