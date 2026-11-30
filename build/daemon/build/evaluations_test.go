package build

import (
	"context"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/commits"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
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
// example's tool would, printing the project's evaluating.txt, and says
// the worker saw it read what the files it names name (seen); every
// other action passes. It keeps each action it was asked to run, by
// label.
type evaluatingGrid struct {
	mu    sync.Mutex
	asked map[string]exec.Action
	// seen are the files of its repository the worker saw an evaluation
	// read, beside its project's evaluating.txt, by the evaluation's
	// project; and unrecorded says it kept no record of what any read.
	seen       map[string][]string
	unrecorded bool
}

func (g *evaluatingGrid) Execute(_ context.Context, action exec.Action) (exec.Result, error) {
	if toolstest.Asks(action) {
		return toolstest.Environment(action), nil
	}
	if installs(action) {
		return exec.Result{Outputs: left(action)}, nil
	}
	g.mu.Lock()
	if g.asked == nil {
		g.asked = map[string]exec.Action{}
	}
	g.asked[action.Label] = action
	g.mu.Unlock()
	if !strings.HasSuffix(action.Label, ".evaluate") {
		return exec.Result{Stdout: []byte("ok\n"), Outputs: left(action)}, nil
	}
	project := path.Clean(action.WorkingDirectory)
	printed, err := os.ReadFile(filepath.Join(action.Root, filepath.FromSlash(project), "evaluating.txt"))
	if err != nil {
		return exec.Result{}, err
	}
	result := exec.Result{Stdout: printed}
	if !g.unrecorded {
		observation := &exec.Observation{Files: map[string]exec.Entry{path.Join(project, "evaluating.txt"): {}}}
		for _, file := range g.seen[project] {
			observation.Files[file] = exec.Entry{}
		}
		result.Observation = observation
	}
	return result, nil
}

// staged is what the grid was asked to run of an action.
func (g *evaluatingGrid) staged(t *testing.T, label string) exec.Action {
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
	created, err := c.runs.CreateBuild(t.Context(), &buildv1.CreateBuildRequest{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	return wait(t, c.runs, created.GetBuild().GetId())
}

// The daemon tells every plugin the one root an action held to the
// grid's root runs at: the example's Plan, told it, declares a compile
// that prints it, which is held to it, its platform saying the root
// (the confiner gives it the worker's one temporary directory). The
// control is a compile that names no root, held to none.
func TestTheDaemonTellsEveryPluginTheRootItsGridRunsAt(t *testing.T) {
	for name, c := range map[string]struct {
		said string
		held bool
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
			names := slices.Contains(compile.Arguments, exec.HeldRoot)
			if names != c.held || (compile.Platform[exec.RootProperty] == exec.HeldRoot) != c.held {
				t.Errorf("the compile runs %q on %v; held to the root: %v, want %v", compile.Arguments, compile.Platform, names, c.held)
			}
		})
	}
}

// An evaluation given the whole of its repository is given what version
// control says is source: beneath the directory it excludes (its
// project's out), only what is not tracked is left out, and what version
// control is told to ignore is not given. The control is the same files
// in a directory that is no checkout, where what is tracked cannot be
// told: the excluded directory is left out whole, and nothing is taken
// to be ignored.
func TestAnEvaluationIsGivenWhatVersionControlSaysIsSource(t *testing.T) {
	files := map[string]string{
		"app/evaluating.txt":  "build first.txt\n",
		"app/first.txt":       "first\n",
		"app/out/tracked.txt": "committed beneath the excluded directory\n",
		".gitignore":          "node_modules/\n*.log\n",
		"node_modules/a/a.js": "a dependency\n",
		"debug.log":           "a log\n",
		"scratch/notes.txt":   "untracked, and not ignored\n",
	}
	for name, c := range map[string]struct {
		commit bool
		given  map[string]bool
	}{
		"a checkout":               {true, map[string]bool{"app/out/tracked.txt": true, "app/out/stale.txt": false, "node_modules/a/a.js": false, "debug.log": false, "scratch/notes.txt": true, "app/first.txt": true}},
		"the control: no checkout": {false, map[string]bool{"app/out/tracked.txt": false, "app/out/stale.txt": false, "node_modules/a/a.js": true, "debug.log": true, "scratch/notes.txt": true, "app/first.txt": true}},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &evaluatingGrid{}
			daemon := evaluatingCheckout(t, files, c.commit, grid)
			// What a developer's own build left, after the commit.
			write(t, daemon.daemon.runs.workspace.Root(), "app/out/stale.txt", "stale\n")
			write(t, daemon.daemon.runs.workspace.Root(), "scratch/notes.txt", files["scratch/notes.txt"])
			if ended := builtOf(t, daemon, "app/"); ended.GetExitCode() != exitSuccess {
				t.Fatalf("the build ended %s: %s", ended.GetExitCode(), ended.GetFailure())
			}
			evaluation := grid.staged(t, "//app:evaluating.evaluate")
			for file, want := range c.given {
				if got := slices.Contains(evaluation.Inputs, file); got != want {
					t.Errorf("%s given: %v, want %v (given %v)", file, got, want, evaluation.Inputs)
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

// A release plans from what a build plans from: the compile a project's
// Plan declares is among the actions a release sees, and what was planned
// is kept for the next, as a build's is.
func TestAReleasePlansFromWhatAPlanDeclares(t *testing.T) {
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

// countingVersions is a repository's version control, counting each
// question it is asked.
type countingVersions struct {
	source.Versions
	asked *atomic.Int32
}

func (c countingVersions) Tracked(ctx context.Context, directory string) ([]string, error) {
	c.asked.Add(1)
	return c.Versions.Tracked(ctx, directory)
}

func (c countingVersions) Ignored(ctx context.Context, directory string) ([]string, error) {
	c.asked.Add(1)
	return c.Versions.Ignored(ctx, directory)
}

func (c countingVersions) Staged(ctx context.Context, directory string) (map[string][]byte, []string, string, []string, error) {
	c.asked.Add(1)
	return c.Versions.Staged(ctx, directory)
}

// What version control says of a repository is asked once of its .git
// as it is: a build again with nothing changed asks git nothing, and
// stages the same pack it made. The control is a commit, after which
// git is asked again.
func TestABuildOfTheSameGitAsksGitNothing(t *testing.T) {
	grid := &evaluatingGrid{}
	daemon := evaluatingCheckout(t, map[string]string{"app/evaluating.txt": "build first.txt\n", "app/first.txt": "first\n"}, true, grid)
	asked := &atomic.Int32{}
	daemon.daemon.runs.files.Versions = countingVersions{Versions: daemon.daemon.runs.workspace.Versions(t.TempDir()), asked: asked}
	built := func() int32 {
		t.Helper()
		before := asked.Load()
		if ended := builtOf(t, daemon, "app/"); ended.GetExitCode() != exitSuccess {
			t.Fatalf("the build ended %s: %s", ended.GetExitCode(), ended.GetFailure())
		}
		return asked.Load() - before
	}
	if first := built(); first == 0 {
		t.Fatal("the first build asked git nothing")
	}
	pack := grid.staged(t, "//app:evaluating.evaluate").Copies[".git/objects/pack"]
	if again := built(); again != 0 {
		t.Errorf("a build of the same .git asked git %d questions, want none", again)
	}
	if same := grid.staged(t, "//app:evaluating.evaluate").Copies[".git/objects/pack"]; same.From != pack.From || !slices.Equal(same.Files, pack.Files) {
		t.Errorf("the pack staged is %v, then %v; want the one made", pack, same)
	}
	write(t, daemon.daemon.runs.workspace.Root(), "app/second.txt", "second\n")
	commits.Git(t, daemon.daemon.runs.workspace.Root(), "add", "app/second.txt")
	commits.Git(t, daemon.daemon.runs.workspace.Root(), "commit", "--quiet", "-m", "second")
	if control := built(); control == 0 {
		t.Errorf("the control: after a commit, git was asked nothing")
	}
}
