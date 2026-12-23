package reapi_test

import (
	"context"
	"errors"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	"github.com/frontseat-dev/frontseat/testsupport/testtelemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/stack/testsupport/testgrid"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// dial is a client of the test grid.
func dial(t *testing.T) confining {
	t.Helper()
	return confining{reapitest.Dial(t)}
}

// confining is the grid, asked to run each action as frontseat's daemon
// asks it: its root telling the confiner the grid's runner starts around
// its command a home, a temporary directory and the root it is held to
// (confine.ActionFile).
type confining struct{ *reapi.Grid }

// confined is an action as the daemon tells its confiner of it.
func confined(action exec.Action) exec.Action {
	told, err := confine.Encode(confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp", Root: exec.HeldRoot})
	if err != nil {
		panic(err)
	}
	action.Told = told
	return action
}

func (c confining) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	return c.Grid.Execute(ctx, confined(action))
}

func (c confining) Prepare(ctx context.Context, action exec.Action) (exec.Prepared, error) {
	return c.Grid.Prepare(ctx, confined(action))
}

// root is a directory of inputs no earlier test run had, so that what the
// grid kept from one is not what this one is answered with.
func root(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["nonce"] = strconv.FormatInt(time.Now().UnixNano(), 10)
	testfiles.Tree(t, dir, files)
	return dir
}

// succeedsSaying fails the test unless the grid runs the action to an
// exit of 0, and what it printed holds said.
func succeedsSaying(t *testing.T, grid confining, action exec.Action, said string) {
	t.Helper()
	done, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	if done.ExitCode != 0 || !strings.Contains(string(done.Stdout), said) {
		t.Errorf("exit %d, stdout %q, stderr %q", done.ExitCode, done.Stdout, done.Stderr)
	}
}

func shell(dir, script string) exec.Action {
	return exec.Action{
		Label:     "//test:shell",
		Root:      dir,
		Inputs:    []string{"."},
		Arguments: []string{"/bin/sh", "-c", script},
		Platform:  exec.Recorded(testgrid.Platform()),
	}
}

func TestAnActionRunsOnTheGridOnItsInputs(t *testing.T) {
	grid := dial(t)
	action := shell(root(t, map[string]string{"module/greeting.txt": "hello from the workspace\n"}), "cat greeting.txt; echo to stderr >&2")
	action.WorkingDirectory = "module"

	result, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || result.Cached {
		t.Errorf("exit %d, cached %v; want it executed and passed", result.ExitCode, result.Cached)
	}
	if got := string(result.Stdout); got != "hello from the workspace\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := string(result.Stderr); got != "to stderr\n" {
		t.Errorf("stderr = %q", got)
	}
}

func TestTheSameActionIsAnsweredFromWhatTheGridKept(t *testing.T) {
	grid := dial(t)
	action := shell(root(t, map[string]string{"a.txt": "a\n"}), "cat a.txt")

	first, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	second, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cached || !second.Cached {
		t.Errorf("cached: first %v, second %v; want the first executed and the second kept", first.Cached, second.Cached)
	}
	if string(second.Stdout) != "a\n" {
		t.Errorf("the kept answer printed %q", second.Stdout)
	}
	if first.Kept == nil || second.Kept == nil || *first.Kept != *second.Kept || first.Kept.Action != first.Action {
		t.Errorf("kept: first %v, second %v; want both kept under the action's own digest %v", first.Kept, second.Kept, first.Action)
	}
	t.Logf("executed in %s, answered from the cache in %s", first.Duration.Round(time.Millisecond), second.Duration.Round(time.Millisecond))
}

func TestAnActionThatFailsIsAResult(t *testing.T) {
	grid := dial(t)

	result, err := grid.Execute(context.Background(), shell(root(t, map[string]string{}), "echo broken >&2; exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 3 || string(result.Stderr) != "broken\n" {
		t.Errorf("exit %d, stderr %q", result.ExitCode, result.Stderr)
	}
	// The grid keeps no result of an action that failed; the control,
	// one that succeeded, is kept (TestTheSameActionIsAnsweredFromWhatTheGridKept).
	if result.Kept != nil {
		t.Errorf("an action that failed says it is kept as %v; the grid keeps none", result.Kept)
	}
}

// leftATool runs an action that leaves a directory, out/bin/tool, and
// returns what the grid holds of it.
func leftATool(t *testing.T, grid confining) exec.Held {
	t.Helper()
	makes := shell(root(t, map[string]string{}), "mkdir -p out/bin && cp nonce out/bin/tool")
	makes.Outputs = []string{"out"}
	made, err := grid.Execute(context.Background(), makes)
	if err != nil {
		t.Fatal(err)
	}
	tree, ok := made.Outputs["out"]
	if !ok || !tree.Directory {
		t.Fatalf("outputs = %v, stderr %s", made.Outputs, made.Stderr)
	}
	return tree
}

func TestADirectoryAnActionLeftIsATreeOfTheNext(t *testing.T) {
	grid := dial(t)
	tree := leftATool(t, grid)

	dir := root(t, map[string]string{"src/main.txt": "source\n"})
	uses := shell(dir, "cat src/main.txt && test -s .tools/kept/bin/tool && echo found the tool")
	uses.Held = map[string]exec.Held{".tools/kept": tree}
	succeedsSaying(t, grid, uses, "found the tool")
}

func TestWhatAnActionLeftSitsBesideTheInputsOfTheNext(t *testing.T) {
	grid := dial(t)
	makes := shell(root(t, map[string]string{}), "mkdir -p out/bin && cp nonce out/bin/tool && cp nonce word.txt")
	makes.Outputs = []string{"out", "word.txt"}
	made, err := grid.Execute(context.Background(), makes)
	if err != nil {
		t.Fatal(err)
	}
	if len(made.Outputs) != 2 || !made.Outputs["out"].Directory || made.Outputs["word.txt"].Directory {
		t.Fatalf("outputs = %v, stderr %s", made.Outputs, made.Stderr)
	}

	dir := root(t, map[string]string{"src/main.txt": "source\n", "src/deep/other.txt": "other\n"})
	uses := shell(dir, "cat src/main.txt src/deep/other.txt && test -s src/made/bin/tool && test -s src/deep/word.txt && echo found both")
	uses.Held = map[string]exec.Held{"src/made": made.Outputs["out"], "src/deep/word.txt": made.Outputs["word.txt"]}
	succeedsSaying(t, grid, uses, "found both")
}

// An action may run in a directory another action left, or beneath one:
// what is held there is where its command runs, and no empty directory
// the root makes for it sits in its way.
func TestAnActionRunsInADirectoryAnotherActionLeft(t *testing.T) {
	grid := dial(t)
	tree := leftATool(t, grid)
	for _, at := range []string{"src/made", "src/made/bin"} {
		uses := shell(root(t, map[string]string{"src/main.txt": "source\n"}), "test -s ./bin/tool -o -s ./tool && echo ran where it was left")
		uses.Held = map[string]exec.Held{"src/made": tree}
		uses.WorkingDirectory = at
		succeedsSaying(t, grid, uses, "ran where it was left")
	}
}

func TestWhatIsHeldDoesNotSitWhereAnInputDoes(t *testing.T) {
	grid := dial(t)
	for _, at := range []string{"src", "src/main.txt", "src/main.txt/below"} {
		action := shell(root(t, map[string]string{"src/main.txt": "source\n"}), "true")
		action.Held = map[string]exec.Held{at: {Digest: exec.Digest{Hash: strings.Repeat("0", 64), Size: 1}, Directory: true}}

		if _, err := grid.Execute(context.Background(), action); err == nil || !strings.Contains(err.Error(), "sits where an input does") {
			t.Errorf("held at %s: err = %v", at, err)
		}
	}
}

// What the grid already holds is not sent to it again, and what it
// already ran is not run again: the second time, an action costs what
// it costs to ask.
func TestAnActionTheGridKeptSendsNothingAndRunsNothing(t *testing.T) {
	grid := dial(t)
	dir := root(t, map[string]string{"word.txt": time.Now().String()})
	action := shell(dir, "cat word.txt")
	action.Inputs = []string{"word.txt"}
	did := traced(t, grid, action)
	missing := func(span sdktrace.ReadOnlySpan) int64 {
		for _, attribute := range span.Attributes() {
			if attribute.Key == "missing" {
				return attribute.Value.AsInt64()
			}
		}
		return -1
	}

	first, second := did(), did()

	// The control: the first time, it was sent and it was run.
	if first["grid.run"] == nil || missing(first["grid.send"]) < 1 {
		t.Fatalf("the first time it sent %d blobs and ran %v, so this test proves nothing", missing(first["grid.send"]), first["grid.run"] != nil)
	}
	if second["grid.run"] != nil {
		t.Error("the second time it was run again")
	}
	if sent := missing(second["grid.send"]); sent != 0 {
		t.Errorf("the second time %d blobs were sent, want none", sent)
	}
}

// How a run went on the grid is what its worker says, a span for each
// part of it beneath the run: waiting for a worker, fetching its inputs,
// running and sending back what it left, in that order. Its times are the
// grid's clocks, which on another machine may differ from the daemon's,
// so where they lie against the run is not held. The control: the same
// action answered from what the grid kept has none, since it was run for
// another.
func TestARunsPartsOnTheGridAreWhatItsWorkerSays(t *testing.T) {
	grid := dial(t)
	action := shell(root(t, map[string]string{"word.txt": time.Now().String()}), "cat word.txt")
	action.Inputs = []string{"word.txt"}
	parts := []string{"grid.queued", "grid.fetch", "grid.execute", "grid.upload"}
	did := traced(t, grid, action)

	ran, kept := did(), did()

	run := ran["grid.run"]
	if run == nil {
		t.Fatal("the first time it was not run, so this test proves nothing")
	}
	var last time.Time
	for _, name := range parts {
		part := ran[name]
		if part == nil {
			t.Errorf("the run has no %s", name)
			continue
		}
		if part.Parent().SpanID() != run.SpanContext().SpanID() {
			t.Errorf("%s is not beneath the run", name)
		}
		if part.StartTime().Before(last) || part.EndTime().Before(part.StartTime()) {
			t.Errorf("%s runs from %v to %v, after a part that ended at %v", name, part.StartTime(), part.EndTime(), last)
		}
		last = part.EndTime()
	}
	for _, name := range parts {
		if kept[name] != nil {
			t.Errorf("answered from what was kept, it has a %s", name)
		}
	}
}

// When an action ran and for how long is what its worker says, and
// only of the run that was made for this answer.
func TestTheWorkerSaysWhenItRanAnAction(t *testing.T) {
	grid := dial(t)
	before := time.Now().Add(-time.Minute)
	action := shell(root(t, map[string]string{"word.txt": time.Now().String()}), "cat word.txt")
	action.Inputs = []string{"word.txt"}

	ran, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}

	if ran.Cached || ran.Started.Before(before) || ran.Started.After(time.Now().Add(time.Minute)) || ran.Worked <= 0 || ran.Worked > ran.Duration {
		t.Errorf("run for this answer, it started at %v and worked %v of the %v it took to answer; want a start just now and a time within the whole", ran.Started, ran.Worked, ran.Duration)
	}
	if !kept.Cached || !kept.Started.IsZero() || kept.Worked != 0 {
		t.Errorf("answered from what was kept, it started at %v and worked %v; want neither", kept.Started, kept.Worked)
	}
}

// The image an action runs in is part of what the action is. Asked of
// another image, or of none, it is another action: no worker here runs
// it, and it is not answered from what this one left.
func TestAnActionIsOfTheImageItRunsIn(t *testing.T) {
	grid := dial(t)
	action := shell(root(t, map[string]string{}), "cat nonce")
	image := action.Platform["container-image"]
	if !strings.HasPrefix(image, "docker://") || !strings.Contains(image, "@sha256:") {
		t.Fatalf("the grid's platform names the image %q; want docker://<repository>@sha256:<digest>", image)
	}
	ran, err := grid.Execute(context.Background(), action)
	if err != nil {
		t.Fatal(err)
	}
	if ran.ExitCode != 0 || ran.Cached {
		t.Fatalf("exit %d, cached %v; want it executed and passed", ran.ExitCode, ran.Cached)
	}

	for name, image := range map[string]string{
		"another image": "docker://example.com/another@sha256:" + strings.Repeat("0", 64),
		"no image":      "",
	} {
		t.Run(name, func(t *testing.T) {
			other := action
			other.Platform = map[string]string{}
			for name, value := range action.Platform {
				other.Platform[name] = value
			}
			delete(other.Platform, "container-image")
			if image != "" {
				other.Platform["container-image"] = image
			}
			// A grid that had such workers a while ago holds the action
			// for them rather than refusing it; that is not an answer.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			answered, err := grid.Execute(ctx, other)
			if err == nil {
				t.Fatalf("answered with exit %d, cached %v; want it refused, there being no worker of that image", answered.ExitCode, answered.Cached)
			}
			if !strings.Contains(err.Error(), "No workers exist") {
				t.Errorf("refused with %v; want the grid to say it has no such worker", err)
			}
		})
	}
}

// A grid may let go of what it kept. An action handed something the grid
// no longer holds was not run, and is told apart from one that failed:
// whoever handed it over can have it made again. Buildbarn says so in
// the operation's answer, NotFound, and never as a precondition that
// failed: a directory or a file beneath the root is fetched as the
// action reaches it through the worker's virtual file system, which
// fails the read and keeps the code ("I/O error while running command:
// … Object not found", bb-remote-execution at 582d07f). The control is
// an action handed what every grid holds, the empty directory, which
// runs.
func TestAnActionHandedWhatTheGridLetGoSaysSo(t *testing.T) {
	grid := dial(t)
	for name, held := range map[string]exec.Held{
		"a directory":               {Digest: exec.Digest{Hash: strings.Repeat("ab", 32), Size: 142}, Directory: true},
		"a file":                    {Digest: exec.Digest{Hash: strings.Repeat("cd", 32), Size: 142}},
		"the control: what is held": {Digest: exec.Digest{Hash: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}, Directory: true},
	} {
		t.Run(name, func(t *testing.T) {
			action := shell(root(t, map[string]string{}), "ls -R gone; cat gone/* gone 2>/dev/null; true")
			action.Held = map[string]exec.Held{"gone": held}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			result, err := grid.Execute(ctx, action)

			if strings.HasPrefix(name, "the control") {
				if err != nil || result.ExitCode != 0 {
					t.Errorf("exit %d, stderr %q, err %v; want it run", result.ExitCode, result.Stderr, err)
				}
				return
			}
			if !errors.Is(err, exec.ErrNotKept) {
				t.Errorf("exit %d, stderr %q, err %v; want it said that the grid keeps nothing under what the action was handed", result.ExitCode, result.Stderr, err)
			}
		})
	}
}

// traced asks the grid to run an action each time it is called, in a
// trace of its own, and returns the spans of that run by name.
func traced(t *testing.T, grid executing, action exec.Action) func() map[string]sdktrace.ReadOnlySpan {
	t.Helper()
	provider, recorder := testtelemetry.Recorder(t)
	return func() map[string]sdktrace.ReadOnlySpan {
		t.Helper()
		before := len(recorder.Ended())
		ctx, run := telemetry.Root(context.Background(), provider, "run")
		_, _ = grid.Execute(ctx, action)
		telemetry.End(run, nil)
		named := map[string]sdktrace.ReadOnlySpan{}
		for _, span := range recorder.Ended()[before:] {
			named[span.Name()] = span
		}
		return named
	}
}

// executing is a grid an action is run on.
type executing interface {
	Execute(context.Context, exec.Action) (exec.Result, error)
}

// How a run went is recorded where it failed too, and not where the grid
// answered it from its cache, though the answer says how it went when it
// was run for another. The control: the same grid answering a run.
func TestARunsPartsAreRecordedWhereItFailedAndNotWhereTheGridAnsweredFromItsCache(t *testing.T) {
	parts := []string{"grid.queued", "grid.fetch", "grid.execute", "grid.upload"}
	for _, c := range []struct {
		name  string
		grid  *reapitest.Keeping
		parts bool
	}{
		{"run", &reapitest.Keeping{}, true},
		{"failed", &reapitest.Keeping{Failing: true}, true},
		{"from its cache", &reapitest.Keeping{Cached: true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			did := traced(t, served(t, c.grid)("frontseat/b"), anAction(t))()
			if did["grid.run"] == nil {
				t.Fatal("it was not run, so this proves nothing")
			}
			for _, name := range parts {
				if (did[name] != nil) != c.parts {
					t.Errorf("%s recorded: %v, want %v", name, did[name] != nil, c.parts)
				}
			}
		})
	}
}

func TestGridQueueTimeBelongsOnlyToThisExecution(t *testing.T) {
	for _, cached := range []bool{true, false} {
		grid := served(t, &reapitest.Keeping{Cached: cached})("frontseat/b")
		result, err := grid.Execute(context.Background(), anAction(t))
		if err != nil {
			t.Fatal(err)
		}
		if cached {
			if result.Queued != nil {
				t.Error("cache hit carried the original queue time")
			}
		} else if result.Queued == nil || *result.Queued != time.Millisecond {
			t.Error("missing grid's one millisecond queue time")
		}
	}
}
