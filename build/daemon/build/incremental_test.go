package build

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// cost is what a run cost in asking and reading, as its trace says: the
// plugins asked, the answers given again in place of asking, and the
// files read to know what they held, while evaluating and while
// running.
type cost struct{ asked, again, readEvaluating, readRunning int }

// costOf reads what the newest run cost from the spans recorded.
func costOf(t *testing.T, recorder *tracetest.SpanRecorder) cost {
	t.Helper()
	number := func(span sdktrace.ReadOnlySpan, name string) int {
		for _, each := range span.Attributes() {
			if each.Key == attribute.Key(name) {
				return int(each.Value.AsInt64())
			}
		}
		t.Fatalf("the span %s says nothing of %s", span.Name(), name)
		return 0
	}
	var out cost
	seen := map[string]bool{}
	ended := recorder.Ended()
	for i := len(ended) - 1; i >= 0; i-- {
		span := ended[i]
		if seen[span.Name()] {
			continue
		}
		seen[span.Name()] = true
		switch span.Name() {
		case "evaluate":
			out.asked, out.again, out.readEvaluating = number(span, "asked"), number(span, "again"), number(span, "read")
		case "execute":
			out.readRunning = number(span, "read")
		}
	}
	if !seen["evaluate"] || !seen["execute"] {
		t.Fatal("the run left no trace of evaluating and running")
	}
	return out
}

// twoModules is oneModule with a second module, other, beside hello.
func twoModules(t *testing.T) string {
	t.Helper()
	workspace := oneModule(t)
	write(t, workspace, "other/go.mod", "module example.com/other\n\ngo 1.27\n")
	write(t, workspace, "other/main.go", "package main\n\nfunc main() {}\n")
	return workspace
}

// recording is a recorder of spans, and the telemetry of a daemon whose
// spans it records.
func recording(t *testing.T) (*tracetest.SpanRecorder, *telemetry.Signals) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
	return recorder, traceSignals(t, provider)
}

// costing serves the build API over a workspace whose grid answers as
// asking does, and returns what builds it, each run to a good end,
// returning what that run cost, and the recorder of the runs' spans.
func costing(t *testing.T, workspace string) (func() cost, *tracetest.SpanRecorder) {
	t.Helper()
	recorder, signals := recording(t)
	c := serveAs(t, configuration{Workspace: workspace, Mounted: true, Executor: asking{edited: &sync.Once{}}, Telemetry: signals})
	return func() cost {
		t.Helper()
		succeeded(t, c, create(t, c.builds))
		return costOf(t, recorder)
	}, recorder
}

// succeeded follows a run to its end and fails the test unless it ended
// well, saying how each of its actions ended where it did not.
func succeeded(t *testing.T, c clients, created *buildv1.Build) *buildv1.Build {
	t.Helper()
	run := wait(t, c.builds, created.GetId())
	if run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		for label, action := range actions(t, c, run) {
			t.Logf("%s: %s %s", label, action.GetOutcome(), action.GetMessage())
		}
		t.Fatalf("the run ended %v %s with %v: %s", run.GetState(), run.GetExitCode(), run.GetCounts(), run.GetFailure())
	}
	return run
}

// settled has every file of a workspace look as one written long ago
// does. What a file held is not kept while the file has only just been
// written (source.Keeper: for twenty milliseconds, or two seconds where
// its times are told in whole seconds), so a test that counts what a run
// read begins with files that are past that moment. Their times are set
// to a minute ago, off the whole second, and the moment in which that
// setting itself shows is waited out.
func settled(t testing.TB, workspace string) {
	t.Helper()
	old := time.Now().Add(-time.Minute).Truncate(time.Second).Add(123456789)
	err := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		return os.Chtimes(path, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
}

// A daemon keeps what its plugins answered and what its files held. A
// run after the first asks a plugin only where what the plugin read has
// changed, and reads a file only where the file looks different.
func TestARunAsksAndReadsOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	workspace := oneModule(t)
	write(t, workspace, "hello/notes.txt", "notes\n")
	settled(t, workspace)
	built, recorder := costing(t, workspace)

	// Evaluating reads every file the run goes by, the lock of its tools
	// among them, which running then reads no more.
	first := built()
	if first.asked == 0 || first.again != 0 || first.readEvaluating == 0 || first.readRunning != 0 {
		t.Fatalf("the first run cost %+v; want plugins asked and files read evaluating, nothing read again running, and nothing given again", first)
	}

	// Nothing has changed: nothing is asked, and nothing read.
	if second := built(); second != (cost{}) || !lastRetainedSpan(t, recorder, "evaluate") {
		t.Errorf("with nothing changed a run cost %+v; want retained evaluation with no query replay", second)
	}

	// A file no plugin read has changed: no plugin is asked. It is in
	// what the module's evaluations list (the go command's listing of
	// the module's directory), so it is read evaluating, to know that
	// they are no longer what they were; what they leave is as it was,
	// so the plan holds and running reads nothing.
	write(t, workspace, "hello/notes.txt", "more notes\n")
	if third := built(); third.asked != 0 || third.again != 0 || third.readEvaluating == 0 || third.readRunning != 0 {
		t.Errorf("with a file no plugin read changed, a run cost %+v; want no plugin asked, the file read evaluating and nothing running", third)
	}

	// A file a plugin read has changed: the plugin is asked again.
	write(t, workspace, "hello/go.mod", "module example.com/hello\n\ngo 1.27\n\n// a word more\n")
	if fourth := built(); fourth.asked == 0 || fourth.readEvaluating == 0 {
		t.Errorf("with a file a plugin read changed, a run cost %+v; want the plugin asked and the file read", fourth)
	}

	// A file has come that a plugin's patterns match: the plugin is asked
	// again, though nothing it read has changed.
	write(t, workspace, "hello/more.go", "package main\n")
	if fifth := built(); fifth.asked == 0 {
		t.Errorf("with a file come that a plugin looks for, a run cost %+v; want the plugin asked", fifth)
	}
}

// A plugin is asked about each module on its own, so that what it
// answered for one holds whatever becomes of another: with one module
// changed, it is asked about that one and no other. It is asked to find
// each module (Analyze) and to plan it (Plan).
func TestOnlyTheModuleThatChangedIsAskedAbout(t *testing.T) {
	t.Parallel()
	workspace := twoModules(t)
	built, recorder := costing(t, workspace)

	if first := built(); first.asked != 4 || first.again != 0 {
		t.Fatalf("the first run cost %+v; want the plugin asked to find and to plan each of the two modules", first)
	}

	write(t, workspace, "hello/go.mod", "module example.com/hello\n\ngo 1.27\n\n// a word more\n")

	// hello is found and planned again, answering as it did: the plan
	// is kept, and nothing of other is asked or given again.
	if second := built(); second.asked != 2 || second.again != 0 || !lastRetainedSpan(t, recorder, "evaluate") {
		t.Errorf("with one module changed a run cost %+v; want the changed module found and planned again, nothing of the other given again and the derived evaluation retained", second)
	}
}

// A daemon keeps what the grid answered for an action. A run after the
// first asks the grid only about the actions that are no longer what
// they were: with nothing changed about none, and with a file changed
// about the actions that read it.
func TestARunAsksTheGridOnlyAboutTheActionsThatChanged(t *testing.T) {
	t.Parallel()
	workspace := twoModules(t)
	asked := &ran{}
	c := serve(t, asking{edited: &sync.Once{}, ran: asked}, workspace, true)
	built := func() *buildv1.Build {
		t.Helper()
		return succeeded(t, c, create(t, c.builds))
	}

	built()
	// Each module is listed by the go command, whole, for the platform
	// what is built apart is built for (go.evaluate/graph/linux-amd64),
	// and for the other worker's (go.evaluate/linux-arm64), and then its
	// six actions run, over the standard library's two compiles, which
	// both read; and whether it has directives is asked (go.evaluate/
	// generate).
	if first := asked.since(); len(first) != 20 {
		t.Fatalf("the first run asked the grid about %v; want the three evaluations and six actions of each of the two modules, and the standard library's two compiles", first)
	}

	second := built()
	if again := asked.since(); len(again) != 0 {
		t.Errorf("with nothing changed a run asked the grid about %v; want nothing asked", again)
	}
	for label, action := range actions(t, c, second) {
		if action.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED || action.GetProvenance() != buildv1.Provenance_PROVENANCE_GRID_CACHE {
			t.Errorf("%s ended %s, from %s; want it passed, as the grid had answered", label, action.GetOutcome(), action.GetProvenance())
		}
	}
	if cost := second.GetCost(); cost.GetActionsExecuted() != 0 {
		t.Errorf("the run says %d actions were run; want none", cost.GetActionsExecuted())
	}

	write(t, workspace, "hello/main.go", "package main\n\nfunc main() { println() }\n")
	built()
	// What reads the file whole is asked about, whether the module has
	// directives among it. What lists the module, and what lists what it
	// is built with, are given the file as far as its imports (Excerpt),
	// which are as they were: they are not asked about, nor is what
	// compiles what was listed.
	want := []string{"//hello:go.compile", "//hello:go.evaluate/generate", "//hello:go.format", "//hello:go.lint"}
	if third := asked.since(); !reflect.DeepEqual(third, want) {
		t.Errorf("with a file of one module changed a run asked the grid about %v; want %v", third, want)
	}
}

// What lists a module is given its Go files as far as their imports
// (Excerpt), so an edit that keeps those lists nothing again; and every
// edit that may change what the go command lists, an import, a build
// constraint, an embed, a file come or gone, lists the module again,
// and what it is built with.
func TestAnEditThatKeepsAFilesImportsListsNothingAgain(t *testing.T) {
	t.Parallel()
	workspace := oneModule(t)
	write(t, workspace, "hello/web.go", "package main\n\nimport \"embed\"\n\n//go:embed static\nvar static embed.FS\n")
	write(t, workspace, "hello/static/a.txt", "a\n")
	asked := &ran{}
	c := serve(t, asking{edited: &sync.Once{}, ran: asked}, workspace, true)
	built := func() []string {
		t.Helper()
		succeeded(t, c, create(t, c.builds))
		return asked.since()
	}
	built()
	listed := []string{"//hello:go.evaluate/graph/linux-amd64", "//hello:go.evaluate/linux-arm64", "//hello:go.list-dependencies"}
	edits := []struct {
		what   string
		edit   func()
		listed bool
	}{
		{"a body changed", func() { write(t, workspace, "hello/main.go", "package main\n\nfunc main() { println(\"hello\") }\n") }, false},
		{"a comment beneath the imports changed", func() {
			write(t, workspace, "hello/main.go", "package main\n\n// main says hello.\nfunc main() { println(\"hello\") }\n")
		}, true},
		{"an import added", func() {
			write(t, workspace, "hello/main.go", "package main\n\nimport \"fmt\"\n\n// main says hello.\nfunc main() { fmt.Println(\"hello\") }\n")
		}, true},
		{"the body after the imports changed", func() {
			write(t, workspace, "hello/main.go", "package main\n\nimport \"fmt\"\n\n// main says hello.\nfunc main() { fmt.Println(\"hello, world\") }\n")
		}, false},
		{"a build constraint added", func() {
			write(t, workspace, "hello/main.go", "//go:build linux\n\npackage main\n\nimport \"fmt\"\n\n// main says hello.\nfunc main() { fmt.Println(\"hello, world\") }\n")
		}, true},
		{"an embed pattern changed", func() {
			write(t, workspace, "hello/web.go", "package main\n\nimport \"embed\"\n\n//go:embed static/*.txt\nvar static embed.FS\n")
		}, true},
		{"a file embedded come", func() { write(t, workspace, "hello/static/b.txt", "b\n") }, true},
		{"a Go file come", func() { write(t, workspace, "hello/more.go", "package main\n") }, true},
		// One that was there from the first: what is left was never
		// built before, which a grid would answer as it did.
		{"a Go file gone", func() {
			if err := os.Remove(filepath.Join(workspace, "hello/web.go")); err != nil {
				t.Fatal(err)
			}
		}, true},
	}
	for _, each := range edits {
		each.edit()
		got := built()
		for _, label := range listed {
			// What lists what the module is built with is given what it
			// embeds by name, as its listing says, which is the go
			// command's to say and not this grid's: of an embed, only the
			// module's listings are held.
			if strings.HasSuffix(label, "list-dependencies") && strings.Contains(each.what, "embed") {
				continue
			}
			if slices.Contains(got, label) != each.listed {
				t.Errorf("with %s, a run asked the grid about %v; want %s asked: %v", each.what, got, label, each.listed)
			}
		}
	}
}

// losing is a grid that lets something go: once told to, it answers the
// next action it is asked about by saying that what the action was
// handed is no longer kept.
type losing struct {
	asking
	lost *atomic.Bool
}

func (l losing) Prepare(ctx context.Context, action exec.Action) (exec.Prepared, error) {
	return keyed(ctx, l, l.Key, action)
}

func (l losing) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	if !installs(action) && !listing(action) && l.lost.CompareAndSwap(true, false) {
		l.ran.note(action.Label)
		return exec.Result{}, fmt.Errorf("%s: %w", action.Label, exec.ErrNotKept)
	}
	return l.asking.Execute(ctx, action)
}

// What a daemon keeps of the grid's answers names content the grid may
// have let go since. A run that finds it has starts over, and then goes
// by nothing that was kept: every action is asked of the grid again.
func TestARunThatStartsOverAsksTheGridAboutEverything(t *testing.T) {
	t.Parallel()
	workspace := twoModules(t)
	asked, lost := &ran{}, &atomic.Bool{}
	c := serve(t, losing{asking: asking{edited: &sync.Once{}, ran: asked}, lost: lost}, workspace, true)
	if run := wait(t, c.builds, create(t, c.builds).GetId()); run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		t.Fatalf("the first run ended %s", run.GetExitCode())
	}
	asked.since()

	write(t, workspace, "hello/main.go", "package main\n\nfunc main() { println() }\n")
	lost.Store(true)
	run := succeeded(t, c, create(t, c.builds))

	if over, _ := startedOver(t, c, run.GetId()); len(over) != 1 {
		t.Errorf("the run started over %d times; want once", len(over))
	}
	// An action under way when the grid was found to have let go may be
	// asked about twice: once then, and once when the run starts over.
	others := map[string]bool{}
	for _, label := range asked.since() {
		if strings.HasPrefix(label, "//other:") {
			others[label] = true
		}
	}
	if len(others) != 6 {
		t.Errorf("the grid was asked about %d actions of the module that had not changed; want all six, nothing kept being gone by", len(others))
	}
}

// crowded is a grid that says how many actions it was asked about at
// once, and which they were when it was first asked about as many as a
// run could ask about together. Each waits for the others, for a
// moment, before it answers.
type crowded struct {
	scripted
	mu       sync.Mutex
	asked    map[string]bool
	most     int
	first    []string
	together chan struct{}
	want     int
}

func (c *crowded) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	if installs(action) || listing(action) {
		return c.scripted.Execute(ctx, action)
	}
	c.mu.Lock()
	c.asked[action.Label] = true
	c.most = max(c.most, len(c.asked))
	if len(c.asked) == c.want && c.first == nil {
		c.first = slices.Sorted(maps.Keys(c.asked))
		close(c.together)
	}
	c.mu.Unlock()
	select {
	case <-c.together:
	case <-time.After(2 * time.Second):
	}
	c.mu.Lock()
	delete(c.asked, action.Label)
	c.mu.Unlock()
	return c.scripted.Execute(ctx, action)
}

// A run asks the grid about every action that is ready, and the grid
// decides how many it runs: the daemon does none of the work, and
// holding actions back from a grid that could take them only makes a
// build longer.
func TestARunAsksTheGridAboutEveryActionThatIsReady(t *testing.T) {
	workspace := oneModule(t)
	modules := []string{"a", "b", "c", "d", "hello"}
	for _, name := range modules[:4] {
		write(t, workspace, name+"/go.mod", "module example.com/"+name+"\n\ngo 1.27\n")
		write(t, workspace, name+"/main.go", "package main\n\nfunc main() {}\n")
	}
	// Five modules, none needing another. Of each, two actions wait for
	// nothing: its format, and what lists what it is built with; and so
	// do the standard library's two compiles, which every module reads.
	// What compiles the rest waits for the list and the library, twice,
	// and its lint and its compile for what was compiled: two more of
	// each module are ready each time, and never more than two.
	ready := standardLibrary("//")
	for _, name := range modules {
		ready = append(ready, "//"+name+":go.format", "//"+name+":go.list-dependencies")
	}
	slices.Sort(ready)
	grid := &crowded{asked: map[string]bool{}, together: make(chan struct{}), want: len(ready)}
	c := serve(t, grid, workspace, true)

	if run := wait(t, c.builds, create(t, c.builds).GetId()); run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		t.Fatalf("the run ended %s: %s", run.GetExitCode(), run.GetFailure())
	}

	if !slices.Equal(grid.first, ready) {
		t.Errorf("the grid was first asked together about %v; want every action that waits for nothing, %v", grid.first, ready)
	}
	if grid.most != len(ready) {
		t.Errorf("the grid was asked about %d actions at once at most; want %d, every one that was ready and none that waited for another", grid.most, len(ready))
	}
}

// A daemon started again where one ended knows what that one knew of
// the directory's files, which it saved in its state as it ended: its
// first run reads none of them to know what they held, where they look
// as they did, and reads one that changed while no daemon ran, though
// it is as long as it was. The controls are the first run of all, and
// the first run of a daemon that is told no file to read it from: each
// reads what it sends.
func TestADaemonStartedAgainReadsNoFileTheOneBeforeItKnew(t *testing.T) {
	workspace := oneModule(t)
	settled(t, workspace)
	state := t.TempDir()
	recorder, signals := recording(t)
	// started is the first run of a daemon started over the state, which
	// ends once the run has, and what the run read.
	started := func(files string) int {
		t.Helper()
		c := serveAs(t, configuration{Workspace: workspace, Mounted: true, Builds: filepath.Join(state, "builds"), Files: files, Executor: asking{edited: &sync.Once{}}, Telemetry: signals})
		defer c.daemon.Close()
		succeeded(t, c, create(t, c.builds))
		run := costOf(t, recorder)
		return run.readEvaluating + run.readRunning
	}
	saved := filepath.Join(state, "files")
	first := started(saved)
	if first == 0 {
		t.Fatal("the first run of all read no file; want what it sends read")
	}
	if info, err := os.Stat(saved); err != nil || info.Mode() != 0o600 {
		t.Fatalf("a daemon that ended left %v in its state, err %v; want what it knew of its files, its user's alone", info, err)
	}
	if again := started(saved); again != 0 {
		t.Errorf("the first run of a daemon started again read %d files; want none", again)
	}
	// Two that ask of one file at once may each read it, so what a run
	// reads is no fewer than its files, and is held to no exact number.
	every := started("")
	if every == 0 {
		t.Errorf("the first run of a daemon told no file of what was known read none; the first of all read %d", first)
	}

	// Changed while no daemon ran, and as long as it was.
	write(t, workspace, "hello/main.go", "package main\n\nfunc main(){ }\n")
	// It is read once it has settled, and so once.
	time.Sleep(30 * time.Millisecond)
	if changed := started(saved); changed == 0 || changed >= every {
		t.Errorf("with one file changed while no daemon ran, the first run of the daemon started after read %d files; want that one, and not the %d a daemon that knows nothing reads", changed, every)
	}
}
