package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
)

// holding is a grid that holds files by their digest, and brings each
// as it holds it.
type holding struct {
	execution.Executor
	held map[string][]byte
}

func (h *holding) Materialize(_ context.Context, file execution.Held, into string) error {
	return os.WriteFile(into, h.held[file.Digest.Hash], 0o644)
}

// wrote is a file an action wrote, as its worker keeps it, the grid
// holding its bytes.
func (h *holding) wrote(at, content string, executable bool) execution.Change {
	sum := sha256.Sum256([]byte(content))
	digest := execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(content))}
	h.held[digest.Hash] = []byte(content)
	return execution.Change{Path: at, Effect: execution.FileWritten, File: execution.Entry{Digest: digest, Executable: executable}}
}

// stamp is an action of the project stamp that generates source in place,
// changing what patterns select.
func stamp(patterns ...string) plan.Action {
	return plan.Action{
		Label:       model.Label{Path: "stamp", Plugin: "custom", Name: "generate"},
		ProjectRoot: "stamp",
		Declared:    &pluginv1.Action{Name: "generate", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Changes: &pluginv1.Changes{Patterns: patterns}},
	}
}

// changedIn holds what an action changed to a checkout that holds
// files, its version control ignoring ignored and tracking nothing.
func changedIn(t *testing.T, snapshot *source.Snapshot, action plan.Action, grid *holding, ignored []string, changes ...execution.Change) ([]source.Change, error) {
	t.Helper()
	runner := Runner{Answers: &cache.Remembering{Executor: grid}, Checkout: &indexed{ignored: ignored}}
	return runner.inPlace(t.Context(), snapshot, action, execution.Result{Observation: &execution.Observation{}, Changes: changes})
}

// spelled is each change as a word, a path and what it writes: "replace
// stamp/blind.txt correct\n".
func spelled(changes []source.Change) []string {
	words := map[source.Kind]string{source.Create: "create", source.Replace: "replace", source.Delete: "delete", source.Link: "link"}
	var out []string
	for _, change := range changes {
		said := words[change.Kind] + " " + change.Path
		switch change.Kind {
		case source.Link:
			said += " " + change.Target
		case source.Create, source.Replace:
			said += " " + string(change.Content)
			if change.Executable {
				said += " executable"
			}
		}
		out = append(out, said)
	}
	return out
}

// A file an action wrote is held to what it wrote whatever the checkout
// holds there: written with the bytes the checkout held when it ran, and
// the checkout's file edited since, the file is out of step, and the
// change writes it back as the action left it. The control: the same
// edit to a file the action neither read nor wrote is among none of its
// changes, and in step.
func TestAFileWrittenWithTheBytesItHeldIsHeldToThemOnceEditedSince(t *testing.T) {
	grid := &holding{held: map[string][]byte{}}
	blind := grid.wrote("stamp/blind.txt", "correct\n", false)
	inStep := sourcetest.Taken(t, map[string]string{"stamp/blind.txt": "correct\n", "stamp/other.txt": "edited\n"})
	changes, err := changedIn(t, inStep, stamp("*.txt"), grid, nil, blind)
	if err != nil || len(changes) != 0 {
		t.Fatalf("the checkout as the action left it: %v, %v; want it in step", spelled(changes), err)
	}
	edited := sourcetest.Taken(t, map[string]string{"stamp/blind.txt": "stale\n", "stamp/other.txt": "edited\n"})
	changes, err = changedIn(t, edited, stamp("*.txt"), grid, nil, blind)
	if err != nil || !slices.Equal(spelled(changes), []string{"replace stamp/blind.txt correct\n"}) {
		t.Errorf("a file the action wrote, edited since: %v, %v; want it written back", spelled(changes), err)
	}
}

// What an action made, removed, linked and made executable is each held
// to the checkout: a file it made the checkout lacks is created, a file
// it removed the checkout holds is deleted, a link it made is linked, and
// a file it made executable is replaced so. A directory it removed is
// every file beneath it gone, but what it wrote there again. The controls:
// each as the checkout already holds it is in step.
func TestWhatAnActionMadeRemovedLinkedAndMadeExecutableIsHeldToTheCheckout(t *testing.T) {
	grid := &holding{held: map[string][]byte{}}
	changes := []execution.Change{
		grid.wrote("stamp/made.txt", "made\n", false),
		grid.wrote("stamp/run.sh", "#!/bin/sh\n", true),
		{Path: "stamp/gone.txt", Effect: execution.PathRemoved},
		{Path: "stamp/old", Effect: execution.PathRemoved},
		grid.wrote("stamp/old/kept.txt", "kept\n", false),
		{Path: "stamp/latest", Effect: execution.LinkMade, Target: "made.txt"},
	}
	before := sourcetest.Taken(t, map[string]string{"stamp/run.sh": "#!/bin/sh\n", "stamp/gone.txt": "gone\n", "stamp/old/a.txt": "a\n", "stamp/old/kept.txt": "kept\n"})
	got, err := changedIn(t, before, stamp("**"), grid, nil, changes...)
	want := []string{"delete stamp/gone.txt", "delete stamp/old/a.txt", "link stamp/latest made.txt", "create stamp/made.txt made\n", "replace stamp/run.sh #!/bin/sh\n executable"}
	if err != nil || !slices.Equal(spelled(got), want) {
		t.Errorf("the checkout before: %v, %v; want %v", spelled(got), err, want)
	}
	root := t.TempDir()
	for at, content := range map[string]string{"stamp/made.txt": "made\n", "stamp/old/kept.txt": "kept\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, at)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, at), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "stamp/run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("made.txt", filepath.Join(root, "stamp/latest")); err != nil {
		t.Fatal(err)
	}
	after, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := changedIn(t, after, stamp("**"), grid, nil, changes...); err != nil || len(got) != 0 {
		t.Errorf("the checkout as the action left it: %v, %v; want it in step", spelled(got), err)
	}
}

// A path the repository's version control ignores and does not track is
// a byproduct: neither compared nor written. The control is the same
// path not ignored, which is written.
func TestAByproductVersionControlIgnoresIsNeitherComparedNorWritten(t *testing.T) {
	grid := &holding{held: map[string][]byte{}}
	built := grid.wrote("stamp/tools/gen", "a program\n", true)
	checkout := sourcetest.Taken(t, map[string]string{"stamp/doc.txt": "hand\n"})
	if got, err := changedIn(t, checkout, stamp("**"), grid, []string{"stamp/tools/gen"}, built); err != nil || len(got) != 0 {
		t.Errorf("an ignored byproduct: %v, %v; want nothing", spelled(got), err)
	}
	if got, err := changedIn(t, checkout, stamp("**"), grid, nil, built); err != nil || !slices.Equal(spelled(got), []string{"create stamp/tools/gen a program\n executable"}) {
		t.Errorf("the same path not ignored: %v, %v; want it written", spelled(got), err)
	}
}

// A change the action may not make fails it, naming the path: outside
// its project, outside its patterns, in .git, in a directory it changes
// nothing of, through a link of the checkout, and a link that leads out
// of its project. The control is a change it may make.
func TestAChangeAnActionMayNotMakeFailsItNamingThePath(t *testing.T) {
	grid := &holding{held: map[string][]byte{}}
	checkout := sourcetest.Taken(t, map[string]string{"stamp/doc.txt": "hand\n", "elsewhere/a.txt": "a\n"})
	if err := os.Symlink("../elsewhere", filepath.Join(checkout.Root, "stamp/through")); err != nil {
		t.Fatal(err)
	}
	guarded := stamp("**", "gen/*.go")
	guarded.Unchangeable = []string{"stamp/nested"}
	for says, change := range map[string]execution.Change{
		"not beneath its project":              grid.wrote("elsewhere/a.txt", "b\n", false),
		"none of the patterns":                 grid.wrote("stamp/gen/a.txt", "b\n", false),
		"version control or the host keeps":    grid.wrote("stamp/.git/config", "b\n", false),
		"a generated directory or another":     grid.wrote("stamp/nested/x.txt", "b\n", false),
		"which is a link of the checkout":      grid.wrote("stamp/through/a.txt", "b\n", false),
		"a link that leads out of its project": {Path: "stamp/out", Effect: execution.LinkMade, Target: "../elsewhere/a.txt"},
	} {
		action := guarded
		if says == "none of the patterns" {
			action = stamp("*.txt")
		}
		if _, err := changedIn(t, checkout, action, grid, nil, change); err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), change.Path) {
			t.Errorf("%s: %v; want it refused, naming the path", change.Path, err)
		}
	}
	if _, err := changedIn(t, checkout, guarded, grid, nil, grid.wrote("stamp/gen/a.go", "package gen\n", false)); err != nil {
		t.Errorf("a change it may make: %v", err)
	}
	// What it leaves in its home, the go command's cache among it, is
	// its scratch: no change of the source, and none to refuse.
	if got, err := changedIn(t, checkout, guarded, grid, nil, grid.wrote(".frontseat/home/.cache/go-build/ab-d", "x", false)); err != nil || len(got) != 0 {
		t.Errorf("what it left in its home: %v, %v; want nothing", spelled(got), err)
	}
}

// What review found of removals and replacements: a directory removed
// deletes nothing its patterns leave out; a link removed is removed as
// a link; a file where a directory was, and a directory where a file
// was, are each written after what was there is gone; and a file
// written where the checkout has a link is refused, never written
// through it.
func TestRemovalsAndReplacementsAreHeldToWhatTheActionMayChange(t *testing.T) {
	grid := &holding{held: map[string][]byte{}}
	checkout := sourcetest.Taken(t, map[string]string{"stamp/gen/a.txt": "a\n", "stamp/gen/keep.txt": "kept\n", "stamp/flat": "a file\n", "stamp/dir/x.txt": "x\n", "stamp/target.txt": "t\n"})
	if err := os.Symlink("target.txt", filepath.Join(checkout.Root, "stamp/latest")); err != nil {
		t.Fatal(err)
	}
	got, err := changedIn(t, checkout, stamp("**", "!gen/keep.txt"), grid, nil,
		execution.Change{Path: "stamp/dir", Effect: execution.FileWritten, File: grid.wrote("stamp/dir", "now a file\n", false).File},
		grid.wrote("stamp/flat/y.txt", "now beneath\n", false),
		execution.Change{Path: "stamp/flat", Effect: execution.PathRemoved},
		execution.Change{Path: "stamp/gen", Effect: execution.PathRemoved},
		execution.Change{Path: "stamp/latest", Effect: execution.PathRemoved},
	)
	want := []string{"delete stamp/dir/x.txt", "delete stamp/flat", "delete stamp/gen/a.txt", "delete stamp/latest", "create stamp/dir now a file\n", "create stamp/flat/y.txt now beneath\n"}
	if err != nil || !slices.Equal(spelled(got), want) {
		t.Errorf("removals and replacements: %v, %v; want %v", spelled(got), err, want)
	}
	for _, change := range got {
		if change.Path == "stamp/latest" && change.From != source.LinkFrom("target.txt") {
			t.Errorf("a link removed is removed from %q; want as the link it is", change.From)
		}
	}
	if _, err := changedIn(t, checkout, stamp("**"), grid, nil, grid.wrote("stamp/latest", "x", false)); err == nil || !strings.Contains(err.Error(), "where the checkout has a link") {
		t.Errorf("a file written where the checkout has a link: %v; want it refused", err)
	}
}

// A generator that could not be run is said not run, and why, in the
// last words it printed; the control is an action that generates
// nothing, which is not said to be a generator.
func TestAGeneratorThatCouldNotRunIsSaidNotRunInItsOwnWords(t *testing.T) {
	generator := plan.Action{Label: model.Label{Path: "gen", Plugin: "go", Name: "generate"}, Declared: &pluginv1.Action{Name: "generate", Changes: &pluginv1.Changes{Patterns: []string{"**"}}}}
	if !generates(generator) {
		t.Fatal("an action that generates in place is not taken for a generator")
	}
	if got := notRun(exited(1, []byte("gen.go:3: running \"controller-gen\": exec: \"controller-gen\": executable file not found in $PATH\n"))); got != `not run, because it exited 1: gen.go:3: running "controller-gen": exec: "controller-gen": executable file not found in $PATH` {
		t.Errorf("said %q", got)
	}
	if got := exited(2, nil); got != "it exited 2" {
		t.Errorf("said %q of one that printed nothing", got)
	}
	compile := plan.Action{Label: model.Label{Path: "gen", Plugin: "go", Name: "compile"}, Declared: &pluginv1.Action{Name: "compile"}, GeneratedSources: []plan.GeneratedSource{{Producer: generator.Label}}}
	if generates(compile) {
		t.Error("an action that reads what is generated is taken for a generator")
	}
}
