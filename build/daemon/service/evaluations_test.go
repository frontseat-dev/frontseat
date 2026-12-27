package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// evaluatingPlugin is the SDK's example of a plugin that plans a project
// from what its own tool says of it (sdk/plugin/examples/evaluating.rs),
// compiled once.
var evaluatingPlugin = sync.OnceValues(func() ([]*pluginhost.Plugin, error) {
	module, err := testmodule.SDKExample("evaluating")
	if err != nil {
		return nil, err
	}
	return load(module)
})

// evaluatingGrid is a grid that runs a project's evaluation as the
// example's tool would, writing the project's evaluating.txt to the file
// it leaves, which it holds by its digest, and says the worker saw it
// read what the files it names name (seen); every other action passes.
// It keeps each action it was asked to run, by label.
type evaluatingGrid struct {
	mu    sync.Mutex
	asked map[string]execution.Action
	// held are the files evaluations left, by digest.
	held map[string][]byte
	// seen are the files of its repository the worker saw an evaluation
	// read, beside its project's evaluating.txt, by the evaluation's
	// project; and unrecorded says it kept no record of what any read.
	seen       map[string][]string
	unrecorded bool
	// claims, where it is set, is how many bytes the grid says the file
	// an evaluation left holds; and brought counts the files it brought.
	claims  int64
	brought int
	// broken is the project whose evaluation exits 1, saying its tool
	// could not load it.
	broken string
}

func (g *evaluatingGrid) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	if toolstest.Asks(action) {
		return toolstest.Environment(action), nil
	}
	if installs(action) {
		return execution.Result{Outputs: left(action)}, nil
	}
	g.mu.Lock()
	if g.asked == nil {
		g.asked = map[string]execution.Action{}
	}
	g.asked[action.Label] = action
	g.mu.Unlock()
	if !strings.HasSuffix(action.Label, ".evaluate") {
		return execution.Result{Stdout: []byte("ok\n"), Outputs: left(action)}, nil
	}
	project := path.Clean(action.WorkingDirectory)
	if project == g.broken {
		return execution.Result{ExitCode: 1, Stderr: []byte("MSB4025: the project file could not be loaded\n")}, nil
	}
	printed, err := os.ReadFile(filepath.Join(action.Root, filepath.FromSlash(project), "evaluating.txt"))
	if err != nil {
		return execution.Result{}, err
	}
	sum := sha256.Sum256(printed)
	digest := hex.EncodeToString(sum[:])
	g.mu.Lock()
	if g.held == nil {
		g.held = map[string][]byte{}
	}
	g.held[digest] = printed
	g.mu.Unlock()
	result := execution.Result{Outputs: map[string]execution.Held{}}
	// What it prints is its result where its plugin says so: brought
	// whole with what the grid answers, up to what the action asks.
	if action.StdoutAtMost > 0 {
		result.Stdout = printed
		if g.claims != 0 {
			result.Stdout = append(slices.Clone(printed), bytes.Repeat([]byte("#"), int(g.claims)-len(printed))...)
		}
		if int64(len(result.Stdout)) > action.StdoutAtMost {
			result.Stdout, result.StdoutNotBrought = nil, int64(len(result.Stdout))
		}
	}
	for _, output := range action.Outputs {
		size := int64(len(printed))
		if g.claims != 0 {
			size = g.claims
		}
		result.Outputs[output] = execution.Held{Digest: execution.Digest{Hash: digest, Size: size}}
	}
	if !g.unrecorded {
		observation := &execution.Observation{Files: map[string]execution.Entry{path.Join(project, "evaluating.txt"): {}}}
		for _, file := range g.seen[project] {
			observation.Files[file] = execution.Entry{}
		}
		result.Observation = observation
	}
	return result, nil
}

// Materialize writes a file an evaluation left, as the grid brings it.
func (g *evaluatingGrid) Materialize(_ context.Context, held execution.Held, into string) error {
	g.mu.Lock()
	content, there := g.held[held.Digest.Hash]
	g.brought++
	g.mu.Unlock()
	if !there {
		return fmt.Errorf("the grid holds nothing of %s", held.Digest.Hash)
	}
	return os.WriteFile(into, content, 0o644)
}

// bringing is how many files the grid has brought.
func (g *evaluatingGrid) bringing() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.brought
}

// staged is what the grid was asked to run of an action.
func (g *evaluatingGrid) staged(t *testing.T, label string) execution.Action {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	action, asked := g.asked[label]
	if !asked {
		t.Fatalf("the grid was not asked to run %s; it was asked %v", label, slices.Sorted(func(yield func(string) bool) {
			for each := range g.asked {
				if !yield(each) {
					return
				}
			}
		}))
	}
	return action
}

// evaluatingCheckout is a checkout of files for the evaluating plugin,
// committed where commit says so, and a daemon over it on a grid.
func evaluatingCheckout(t *testing.T, files map[string]string, commit bool, grid *evaluatingGrid) clients {
	t.Helper()
	checkout := t.TempDir()
	write(t, checkout, "frontseat.yaml", "plugins: {evaluating: {}}\n")
	for at, content := range files {
		write(t, checkout, at, content)
	}
	if commit {
		commits.First(t, checkout)
	}
	plugins, err := evaluatingPlugin()
	if err != nil {
		t.Fatal(err)
	}
	return serveWith(t, configuration{Workspace: checkout, Mounted: true, Executor: grid}, plugins)
}

// builtOf builds what targets point at, and returns the build as it ended.
func builtOf(t *testing.T, c clients, targets ...string) *buildv1.Build {
	t.Helper()
	created, err := c.builds.CreateBuild(t.Context(), &buildv1.CreateBuildRequest{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	return wait(t, c.builds, created.GetBuild().GetId())
}

func TestFailedPlanningInputKeepsTheErrorBetweenSuccessfulDownloads(t *testing.T) {
	const context = "Downloading package Example, version 1.0.0.\nerror: Unable to find a valid package version"
	progress := strings.Repeat("Package downloaded successfully.\n", 500)
	for _, warning := range []string{"", "warning: check your configuration"} {
		output := map[string][]byte{"out": []byte(progress + context + "\n" + progress), "err": []byte(warning)}
		results := map[string]*buildv1.ActionResult{
			"fetch": {ExitCode: 1, Stdout: &buildv1.Digest{Hash: "out"}, Stderr: &buildv1.Digest{Hash: "err"}},
		}
		got := unrunBecause("fetch", results, output).Error()
		if !strings.Contains(got, context) || len(got) > 4096+150 {
			t.Fatalf("missing failure context or oversized excerpt (%d bytes): %.180s", len(got), got)
		}
	}
}

func TestPlanningFailureKeepsCompleteCharactersAndFallsBackToTheTail(t *testing.T) {
	padding := strings.Repeat("界", 2000)
	for _, want := range []string{"last line", "ERROR: bad package"} {
		text := padding + "\n" + want
		if want != "last line" {
			text += "\n" + padding
		}
		got := saidOf([]byte(text), nil)
		if !utf8.ValidString(got) || !strings.Contains(got, want) || len(got) > 4096+len(", and printed to standard error: ") {
			t.Fatalf("invalid excerpt for %q (%d bytes, valid UTF-8 %t)", want, len(got), utf8.ValidString(got))
		}
	}
}

// The daemon tells every plugin the one root every action of its grid
// runs at: the example's Plan, told it, declares a compile that prints
// it. Every compile, which reaches no network, runs at that root,
// recorded, its platform saying observe=v1 (and the confiner told the
// root, which staging's specs hold). The control is a compile that names no root, run there alike.
func TestTheDaemonTellsEveryPluginTheRootItsGridRunsAt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		said  string
		names bool
	}{
		"a compile that prints the root":            {"root\n", true},
		"the control: a compile that names no root": {"build first.txt\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{}
			daemon := evaluatingCheckout(t, map[string]string{"app/evaluating.txt": c.said, "app/first.txt": "first\n"}, false, grid)
			if ended := builtOf(t, daemon, "app/"); ended.GetExitCode() != exitSuccess {
				t.Fatalf("the build ended %s: %s", ended.GetExitCode(), ended.GetFailure())
			}
			compile := grid.staged(t, "//app:evaluating.compile")
			if names := slices.Contains(compile.Arguments, execution.HeldRoot); names != c.names {
				t.Errorf("the compile runs %q; names the root: %v, want %v", compile.Arguments, names, c.names)
			}
			if compile.Platform[execution.ObserveProperty] != execution.ObserveVersion {
				t.Errorf("the compile runs on %v, want it at %s, recorded", compile.Platform, execution.HeldRoot)
			}
		})
	}
}

// An evaluation given the whole of its repository is given it as every
// other action sees it, whatever its version control says: what the
// repository's own ignore file names is not given, what git ignores and
// what it does not track are, and nothing of .git is. The control is the
// same files in a directory that is no checkout, given the same.
func TestAnEvaluationIsGivenTheRepositoryAsEveryActionSeesIt(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/evaluating.txt":  "build first.txt\n",
		"app/first.txt":       "first\n",
		".gitignore":          "*.log\n",
		".frontseatignore":    "node_modules/\n",
		"node_modules/a/a.js": "a dependency\n",
		"debug.log":           "a log\n",
	}
	given := map[string]bool{"app/first.txt": true, "app/out/stale.txt": true, "debug.log": true, "scratch/notes.txt": true, "node_modules/a/a.js": false, ".git/HEAD": false}
	for name, commit := range map[string]bool{"a checkout": true, "the control: no checkout": false} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{}
			daemon := evaluatingCheckout(t, files, commit, grid)
			// What a developer's own build left, after the commit.
			write(t, daemon.daemon.builds.workspace.Root(), "app/out/stale.txt", "stale\n")
			write(t, daemon.daemon.builds.workspace.Root(), "scratch/notes.txt", "untracked\n")
			if ended := builtOf(t, daemon, "app/"); ended.GetExitCode() != exitSuccess {
				t.Fatalf("the build ended %s: %s", ended.GetExitCode(), ended.GetFailure())
			}
			evaluation := grid.staged(t, "//app:evaluating.evaluate")
			for file, want := range given {
				if got := slices.Contains(evaluation.Inputs, file); got != want {
					t.Errorf("%s given: %v, want %v (given %v)", file, got, want, evaluation.Inputs)
				}
			}
			for at := range evaluation.Written {
				if strings.HasPrefix(at, ".git") {
					t.Errorf("the evaluation is written %s", at)
				}
			}
		})
	}
}

// A project's Plan that says it requires a project of the same
// repository is held to what the worker saw its evaluation read: where
// it read that project's file, the build goes on; where it did not, the
// build fails, naming the file no evaluation read. A grid that kept no
// record of what the evaluation read fails the build as the grid's, and
// blames no plugin.
func TestAPlansRequirementOfASiblingIsHeldToWhatItsEvaluationRead(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/evaluating.txt": "build first.txt\nrequires lib\n",
		"app/first.txt":      "first\n",
		"lib/evaluating.txt": "build lib.txt\n",
		"lib/lib.txt":        "lib\n",
	}
	for name, c := range map[string]struct {
		seen       map[string][]string
		unrecorded bool
		exit       buildv1.ExitCode
		fails      string
	}{
		"its evaluation read the sibling's file":      {map[string][]string{"app": {"lib/evaluating.txt"}}, false, exitSuccess, ""},
		"the control: its evaluation did not read it": {nil, false, exitBuildFailure, "lib/evaluating.txt no evaluation of it was seen to read"},
		"the grid kept no record of what it read":     {nil, true, exitInternal, "kept no record of what it touched"},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{seen: c.seen, unrecorded: c.unrecorded}
			daemon := evaluatingCheckout(t, files, false, grid)
			ended := builtOf(t, daemon, "app/")
			if ended.GetExitCode() != c.exit || !strings.Contains(ended.GetFailure(), c.fails) {
				t.Errorf("the build ended %s: %q; want %s, saying %q", ended.GetExitCode(), ended.GetFailure(), c.exit, c.fails)
			}
			if c.exit == exitInternal && strings.Contains(ended.GetFailure(), "evaluating.txt") {
				t.Errorf("a grid that kept no record blames the plugin's file: %q", ended.GetFailure())
			}
		})
	}
}

// A file an evaluation left that is larger than a Plan is given
// (plan.ReportAtMost) is not brought from the grid: the build
// fails, naming the project and how much was left, and nothing is cut.
// The control is a file of exactly as much, brought and planned from.
func TestAnEvaluationsFileLargerThanAPlanIsGivenIsNotBrought(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		claims int64
		fails  string
	}{
		"a file of 16 MiB and a byte":   {plan.ReportAtMost + 1, "16777217 bytes"},
		"the control: a file of 16 MiB": {plan.ReportAtMost, ""},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{claims: c.claims}
			daemon := evaluatingCheckout(t, map[string]string{"app/evaluating.txt": "build first.txt\n", "app/first.txt": "first\n"}, false, grid)
			ended := builtOf(t, daemon, "app/")
			if c.fails == "" {
				if grid.bringing() != 1 {
					t.Errorf("the control: the grid brought %d files, want the one the evaluation left", grid.bringing())
				}
				return
			}
			if ended.GetExitCode() != exitBuildFailure || !strings.Contains(ended.GetFailure(), c.fails) || !strings.Contains(ended.GetFailure(), "app") || !strings.Contains(ended.GetFailure(), "16777216") || grid.bringing() != 0 {
				t.Errorf("the build ended %s: %q, the grid bringing %d files; want it failed saying %q and 16777216 of app, nothing brought", ended.GetExitCode(), ended.GetFailure(), grid.bringing(), c.fails)
			}
		})
	}
}

// What an evaluation prints is the result its Plan reads where its
// plugin says so, and what it prints beyond what a Plan is given
// (plan.ReportAtMost) is not brought: the build fails, naming the
// project and how much it printed, and nothing is cut. The control is
// exactly as much, brought with the answer and planned from.
func TestAnEvaluationThatPrintsMoreThanAPlanIsGivenFailsBeforeItIsBrought(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		claims int64
		fails  string
	}{
		"16 MiB and a byte printed":   {plan.ReportAtMost + 1, "16777217 bytes"},
		"the control: 16 MiB printed": {plan.ReportAtMost, ""},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{claims: c.claims}
			daemon := evaluatingCheckout(t, map[string]string{"app/evaluating.txt": "build first.txt\nstdout\n", "app/first.txt": "first\n"}, false, grid)
			ended := builtOf(t, daemon, "app/")
			if asked := grid.staged(t, "//app:evaluating.evaluate").StdoutAtMost; asked != plan.ReportAtMost {
				t.Errorf("the grid was asked to bring %d bytes of what the evaluation printed, want what a Plan is given", asked)
			}
			if c.fails == "" {
				if ended.GetExitCode() != exitSuccess || grid.bringing() != 0 {
					t.Errorf("the control: the build ended %s: %q, the grid bringing %d files; want it planned from what was printed, nothing brought", ended.GetExitCode(), ended.GetFailure(), grid.bringing())
				}
				return
			}
			if ended.GetExitCode() != exitBuildFailure || !strings.Contains(ended.GetFailure(), c.fails) || !strings.Contains(ended.GetFailure(), "app") || !strings.Contains(ended.GetFailure(), "16777216") {
				t.Errorf("the build ended %s: %q; want it failed saying %q and 16777216 of app", ended.GetExitCode(), ended.GetFailure(), c.fails)
			}
		})
	}
}

// A release plans from what a build plans from: the compile a project's
// Plan declares is among the actions a release sees, and what was planned
// is kept for the next, as a build's is.
func TestAReleasePlansFromWhatAPlanDeclares(t *testing.T) {
	t.Parallel()
	grid := &evaluatingGrid{}
	daemon := evaluatingCheckout(t, map[string]string{"app/evaluating.txt": "build first.txt\n", "app/first.txt": "first\n"}, true, grid)
	evaluated, err := daemon.daemon.graph.evaluated(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	has := func(actions []string) bool { return slices.Contains(actions, "//app:evaluating.compile") }
	var labels []string
	for _, action := range evaluated.Actions {
		labels = append(labels, action.Label.String())
	}
	if !has(labels) {
		t.Errorf("a release sees %v, want the compile the project's Plan declares", labels)
	}
	if _, ran := grid.asked["//app:evaluating.evaluate"]; !ran {
		t.Errorf("the project's evaluation was not run on the grid for the release")
	}
	// Planned again of the same workspace, what was planned is kept, as a
	// build's is: nothing is evaluated or planned anew.
	before, err := daemon.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.daemon.graph.evaluated(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := daemon.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Evaluations != before.Evaluations || after.Plans != before.Plans {
		t.Errorf("a release planned again evaluated %d and planned %d times more; want what was planned kept", after.Evaluations-before.Evaluations, after.Plans-before.Plans)
	}
}

// Whatever needs the graph evaluates every project with an evaluation,
// as Nx computes its whole project graph: a build pointed at the app,
// which reaches no project whose evaluation failed, is built as usual;
// one pointed at that project fails, naming it and why; and a query
// lists that project with why, and the app as usual. The control is the
// same workspace whose evaluations all pass, where both builds pass.
func TestAnEvaluationThatFailsFailsOnlyABuildThatReachesIt(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/evaluating.txt":    "build first.txt\n",
		"app/first.txt":         "first\n",
		"broken/evaluating.txt": "build broken.txt\n",
		"broken/broken.txt":     "broken\n",
	}
	for name, broken := range map[string]string{"a broken project the app does not reach": "broken", "the control: none broken": ""} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{broken: broken}
			daemon := evaluatingCheckout(t, files, false, grid)
			if ended := builtOf(t, daemon, "app/"); ended.GetExitCode() != exitSuccess {
				t.Errorf("the build of the app ended %s: %s; want it built as usual", ended.GetExitCode(), ended.GetFailure())
			}
			reaching := builtOf(t, daemon, "broken/")
			if broken == "" {
				if reaching.GetExitCode() != exitSuccess {
					t.Errorf("the control: the build ended %s: %s", reaching.GetExitCode(), reaching.GetFailure())
				}
				return
			}
			if reaching.GetExitCode() != exitBuildFailure || !strings.Contains(reaching.GetFailure(), "broken") || !strings.Contains(reaching.GetFailure(), "MSB4025") {
				t.Errorf("the build of broken ended %s: %q; want it failed naming broken and why", reaching.GetExitCode(), reaching.GetFailure())
			}
			listed, err := daemon.graph.ListProjects(t.Context(), &buildv1.ListProjectsRequest{})
			if err != nil {
				t.Fatalf("the query failed: %v, want the rest answered", err)
			}
			failures := map[string]string{}
			for _, project := range listed.GetProjects() {
				failures[project.GetRef().GetRoot()] = project.GetFailure()
			}
			if why, app := failures["broken"], failures["app"]; !strings.Contains(why, "MSB4025") || app != "" || len(failures) != 2 {
				t.Errorf("the query listed %q; want broken with why, and the app as usual", failures)
			}
		})
	}
}
