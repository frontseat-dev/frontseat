package stage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// cutting is an Excerpter that says a file's excerpt is its first line,
// and counts the files it was asked of.
type cutting struct{ asked *int }

func (c cutting) Excerpt(_ context.Context, _ string, files []plan.Whole, read func(string) ([]byte, error)) ([][]byte, error) {
	out := make([][]byte, len(files))
	for i, file := range files {
		*c.asked++
		content, err := read(file.Path)
		if err != nil {
			return nil, err
		}
		first, _, _ := strings.Cut(string(content), "\n")
		out[i] = []byte(first + "\n")
	}
	return out, nil
}

// listing is an evaluation of app that takes its Go files but its tests
// as their excerpt, and its go.mod and tests whole.
func listing() plan.Action {
	sets := map[string]*pluginv1.InputSet{"listed": {Name: "listed", Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "**"}}}, Excerpted: []string{"**/*.go", "!**/*_test.go"}}}
	inputs := []*pluginv1.Input{{Kind: &pluginv1.Input_InputSet{InputSet: "listed"}}}
	return plan.Action{
		ProjectRoot: "app",
		Sources:     []pattern.Group{{Directory: "app", Patterns: []string{"**"}, Takings: []pattern.Taking{{Within: pattern.Selection{{"**"}}, Excerpted: sets["listed"].GetExcerpted()}}}},
		Declared: &pluginv1.Action{
			Name:    "evaluate",
			Inputs:  inputs,
			Command: &pluginv1.Command{Arguments: []string{"go", "list"}},
			Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}},
		},
	}
}

// An action is given what its selections excerpt as their excerpt, in
// the file's place and nowhere else, and the rest whole; what it is
// handed of its own project whole is given whole. The control is the
// same action staged with nothing to excerpt, which is given every file
// whole.
func TestWhatAnActionTakesAsAnExcerptIsWrittenInTheFilesPlace(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{
		"app/go.mod":    "module a.com/app\n",
		"app/a.go":      "package a\n\nfunc A() {}\n",
		"app/b/b.go":    "package b\n\nfunc B() {}\n",
		"app/a_test.go": "package a\n\nfunc TestA() {}\n",
	})
	asked := 0
	staged, err := Of(t.Context(), snapshot, cutting{&asked}, listing(), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"app/a_test.go", "app/go.mod"}; !slices.Equal(sorted(staged.Inputs), want) {
		t.Errorf("given whole %v; want %v", staged.Inputs, want)
	}
	for at, want := range map[string]string{"app/a.go": "package a\n", "app/b/b.go": "package b\n"} {
		if got := string(staged.Written[at].Content); got != want {
			t.Errorf("%s was written %q; want %q", at, got, want)
		}
	}
	if asked != 2 {
		t.Errorf("the excerpter was asked of %d files; want 2", asked)
	}
	// The control: nothing excerpts, and every file is given whole.
	whole, err := Of(t.Context(), snapshot, nil, listing(), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole.Inputs) != 4 || len(whole.Written) != 0 {
		t.Errorf("with nothing to excerpt, given %v and written %d files; want all four whole", whole.Inputs, len(whole.Written))
	}
	// What it is handed of its own project where it is, whole.
	handed := listing()
	handed.Handed = []plan.Handed{{Repository: "", Root: "app", Into: ".", Patterns: []string{"a.go"}}}
	given, err := Of(t.Context(), snapshot, cutting{&asked}, handed, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(given.Inputs, "app/a.go") || given.Written["app/a.go"].Content != nil {
		t.Errorf("a file handed whole was given %v, written %q", given.Inputs, given.Written["app/a.go"].Content)
	}
}

func sorted(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// kept is an Excerpter that knows every file's excerpt already, as one
// does for every build after the first that changes nothing.
type kept map[string][]byte

func (k kept) Excerpt(_ context.Context, _ string, files []plan.Whole, _ func(string) ([]byte, error)) ([][]byte, error) {
	out := make([][]byte, len(files))
	for i, file := range files {
		out[i] = k[file.Hash]
	}
	return out, nil
}

// BenchmarkExcerpted measures what every build pays to give an
// evaluation of a module of two thousand Go files their excerpts, each
// already known: which files are excerpts, what each held, and the
// excerpts asked for.
func BenchmarkExcerpted(b *testing.B) {
	files := map[string]string{"app/go.mod": "module a.com/app\n"}
	for i := range 2000 {
		files[fmt.Sprintf("app/p%03d/f%d.go", i/10, i)] = fmt.Sprintf("package p\n\nimport \"fmt\"\n\nfunc F%d() { fmt.Println() }\n", i)
	}
	snapshot := sourcetest.Taken(b, files)
	action := listing()
	inputs, err := snapshot.Select(b.Context(), action.Repository, action.Sources)
	if err != nil {
		b.Fatal(err)
	}
	known := kept{}
	if _, _, err := excerpted(b.Context(), snapshot, cutting{new(int)}, action, ".", inputs, nil); err != nil {
		b.Fatal(err)
	}
	for _, file := range inputs {
		hash, _, _, err := snapshot.File(snapshot.Root + "/" + file)
		if err != nil {
			b.Fatal(err)
		}
		known[hash] = []byte("package p\n")
	}
	for b.Loop() {
		if _, written, err := excerpted(b.Context(), snapshot, known, action, ".", inputs, nil); err != nil || len(written) != 2000 {
			b.Fatal(err, len(written))
		}
	}
}

// `go test -run '^$' -bench '^BenchmarkExcerpted$' -benchmem -count=3
// ./build/engine/exec/stage` measured 0.80 ms and 45 allocations for two
// thousand Go files on 2026-12-12.
func TestBudgetOfExcerpted(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 4 * time.Millisecond, Allocs: 60}, BenchmarkExcerpted)
}
