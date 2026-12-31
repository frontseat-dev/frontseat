package stage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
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
	if _, _, err := excerpted(b.Context(), snapshot, cutting{new(int)}, action, ".", inputs, nil, nil); err != nil {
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
		if _, written, err := excerpted(b.Context(), snapshot, known, action, ".", inputs, nil, nil); err != nil || len(written) != 2000 {
			b.Fatal(err, len(written))
		}
	}
}

// `go test -run '^$' -bench '^BenchmarkExcerpted$' -benchmem -count=3
// ./build/execution/stage` measured 0.80 ms and 45 allocations for two
// thousand Go files on 2026-12-12.
func TestBudgetOfExcerpted(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 4 * time.Millisecond, Allocs: 60}, BenchmarkExcerpted)
}

type countedCut struct {
	cutting
	batches int
}

func (c *countedCut) Excerpt(ctx context.Context, plugin string, files []plan.Whole, read func(string) ([]byte, error)) ([][]byte, error) {
	c.batches++
	return c.cutting.Excerpt(ctx, plugin, files, read)
}

func TestEditSharesTheProjectionOnlyAcrossEquivalentReaders(t *testing.T) {
	const name, other = "app/edited.go", "app/other.go"
	s := sourcetest.Taken(t, map[string]string{name: "package p\nfunc Edited(){}", other: "package q\n"})
	action := listing()
	want := valueOf(execution.Written{Content: []byte("package p\n")})
	inputs := Inputs{name: want, other: want}
	count := 0
	cut := &countedCut{cutting: cutting{&count}}
	var edits Edits
	add := func(i int, file string) {
		t.Helper()
		if !edits.Record(i, &action, inputs, "", file) {
			t.Fatal(file)
		}
	}
	add(0, name)
	add(0, other)
	add(1, name)
	add(2, other)
	action.Label.Plugin = "another"
	add(3, name)
	if edits.Record(4, &action, inputs, "another", name) {
		t.Fatal("cross-repository read")
	}
	// Full provider copies are resolved during staging, covered by
	// TestProviderEditsCompareWhatWasStagedAtEveryDestination.
	action.WorkspaceFiles = []string{"./" + name}
	if edits.Record(4, &action, inputs, "", name) {
		t.Fatal("workspace full copy")
	}
	got := new(Definitions).Invalidate(t.Context(), s, cut, edits, nil)
	if len(got) != 2 || !got[0] || !got[2] || count != 3 || cut.batches != 2 {
		t.Fatal(got, count, cut.batches)
	}
}

func TestEditedExcerptsStayWithinRepositoryAndSkipInvalidReaders(t *testing.T) {
	const file = "app/code.go"
	s := sourcetest.Workspace(t, map[string]string{"a": "a", "b": "b"}, map[string]string{
		"a/" + file: "package ok\n", "b/" + file: "package changed\n",
	})
	action := listing()
	want := Inputs{file: valueOf(execution.Written{Content: []byte("package ok\n")})}
	var edits Edits
	for i, repo := range []string{"a", "b", "a"} {
		action.Repository = repo
		if !edits.Record(i, &action, want, repo, file) {
			t.Fatal(repo)
		}
	}
	count := 0
	changed := new(Definitions).Invalidate(t.Context(), s, cutting{&count}, edits, map[int]bool{2: true})
	if count != 2 || len(changed) != 2 || !changed[1] || !changed[2] {
		t.Fatal(count, changed)
	}
	count = 0
	new(Definitions).Invalidate(t.Context(), s, cutting{&count}, edits, map[int]bool{0: true, 1: true, 2: true})
	if count != 0 {
		t.Fatal("probed an already invalidated reader")
	}
}

func TestCancelledDefinitionBatchStopsBeforeReadingFiles(t *testing.T) {
	s := sourcetest.Taken(t, map[string]string{"input": "body"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	count := 0
	a := listing()
	var edits Edits
	edits.Record(0, &a, Inputs{"input": {}}, "", "input")
	changed := new(Definitions).Invalidate(ctx, s, cutting{&count}, edits, nil)
	if !changed[0] || count != 0 || s.Hashed() != 0 {
		t.Fatal(changed, count, s.Hashed())
	}
}

type failedCut struct{ calls int }

func (f *failedCut) Excerpt(context.Context, string, []plan.Whole, func(string) ([]byte, error)) ([][]byte, error) {
	f.calls++
	return nil, fmt.Errorf("cannot excerpt")
}

func TestEvaluationReadersShareOneProjectionProbe(t *testing.T) {
	const file = "app/edited.go"
	s := sourcetest.Taken(t, map[string]string{file: "package p\nfunc edited() {}"})
	roots := []plan.Action{listing(), listing()}
	checks := make(plan.ProjectionChecks)
	var probes int
	for i, name := range []string{"first", "second"} {
		roots[i].Label.Name = name
		baseline := Inputs{file: valueOf(execution.Written{Content: []byte("package p\n")})}
		checks[roots[i].Label] = baseline.Check(cutting{&probes})
	}
	index, err := plan.IndexRoots(roots, nil)
	if err != nil {
		t.Fatal(err)
	}
	affected := func(files ...string) []plan.Action {
		return index.Affected(t.Context(), s, plan.Changes{"": files}, roots, nil, checks)
	}
	if got := affected(file); len(got) != 0 || probes != 1 {
		t.Fatalf("equal edit staged %d roots and probed %d files, want 0 and 1", len(got), probes)
	}
	for _, names := range [][]string{{file, "app/go.mod"}, {"app/go.mod", file}} {
		if got := affected(names...); len(got) != 2 || probes != 1 {
			t.Fatalf("mixed edit %v staged %d roots, probes now %d, want 2 and 1", names, len(got), probes)
		}
	}
	// One reader restaged against a different excerpt. The next batch
	// must still compare the other reader with its original input.
	checks[roots[0].Label] = Inputs{file: valueOf(execution.Written{Content: []byte("package q\n")})}.Check(cutting{&probes})
	s = sourcetest.Taken(t, map[string]string{file: "package q\n"})
	if got := affected(file); len(got) != 1 || got[0].Label != roots[1].Label || probes != 2 {
		t.Fatalf("different baselines staged %d roots with %d cumulative probes, want only second and 2", len(got), probes)
	}
}

func TestFailedExcerptInvalidatesEveryReaderWithOneProbe(t *testing.T) {
	const name = "app/edited.go"
	s := sourcetest.Taken(t, map[string]string{name: "package p"})
	f := new(failedCut)
	graph := new(Definitions)
	action := listing()
	for attempt := 1; attempt <= 2; attempt++ {
		var edits Edits
		for i, body := range []string{"first", "second"} {
			if !edits.Record(i, &action, Inputs{name: valueOf(execution.Written{Content: []byte(body)})}, "", name) {
				t.Fatal("missing projection")
			}
		}
		if got := graph.Invalidate(t.Context(), s, f, edits, nil); len(got) != 2 {
			t.Fatal("reused an unverified input", got)
		}
		if f.calls != attempt {
			t.Fatalf("%d probes after %d edits", f.calls, attempt)
		}
	}
}

func BenchmarkDefinitionEdit(b *testing.B) {
	const edited = "app/edited.go"
	s := sourcetest.Taken(b, map[string]string{edited: "package p\nfunc Edited(){}"})
	action := listing()

	values := make(map[string]inputValue)
	for i := range 1999 {
		values[fmt.Sprintf("app/%d.go", i)] = inputValue{}
	}
	values[edited] = valueOf(execution.Written{Content: []byte("package p\n")})
	count := 0
	var graph Definitions
	for b.Loop() {
		var edits Edits
		if !edits.Record(0, &action, values, "", edited) || len(graph.Invalidate(b.Context(), s, cutting{&count}, edits, nil)) != 0 {
			b.Fatal("different input")
		}
	}
	if count != b.N {
		b.Fatal(count)
	}
}

func TestPlaceholdersKeepNamesWithoutReadingContents(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/README": "secret", "app/new.unknown": "body", "app/a.go": "package a\nfunc A(){}", "app/go.mod": "module a"})
	action := listing()
	action.Sources[0].Takings[0].Placeholders = []string{"**", "!go.mod"}
	action.Sources = append(action.Sources, pattern.Group{Directory: "app", Patterns: []string{"README"}})
	asked := 0
	staged, err := Of(t.Context(), snapshot, cutting{&asked}, action, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sorted(staged.Inputs), []string{"app/README", "app/go.mod"}) || asked != 1 || string(staged.Written["app/a.go"].Content) != "package a\n" {
		t.Fatalf("full > excerpt > placeholder: %+v, calls %d", staged, asked)
	}
	if file, ok := staged.Written["app/new.unknown"]; !ok || len(file.Content) != 0 {
		t.Fatal("missing placeholder")
	}
	// The only name has no backing file. Even a stat or a hash would fail.
	kept, written, err := excerpted(t.Context(), snapshot, nil, action, "", []string{"app/unread"}, nil, nil)
	if _, ok := written["app/unread"]; err != nil || !ok || len(kept) != 0 {
		t.Fatalf("placeholder read: %v %v %v", err, kept, written)
	}
}

func TestArrangementCannotReplacePlaceholder(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/README": "body"})
	action := listing()
	action.Sources[0].Takings[0].Placeholders = []string{"**"}
	for _, at := range []string{"app/new", "app/README"} {
		action.Arranged = []plan.Arranged{{Path: at, Content: []byte("arranged")}}
		_, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		if at == "app/new" && err != nil {
			t.Fatal(err)
		}
		if at == "app/README" && (err == nil || !strings.Contains(err.Error(), at)) {
			t.Fatalf("collision not reported: %v", err)
		}
	}
}

func TestDefinitionRevisionsTrackBothStagedAndObservedValues(t *testing.T) {
	var graph Definitions
	action := listing()
	count := 0
	const a, b = "app/a.go", "app/b.go"
	if graph.Invalidate(t.Context(), nil, nil, nil, nil) != nil || graph.engine != nil {
		t.Fatal("unchanged build allocated graph")
	}
	for i, step := range []struct {
		name, staged, observed string
		changed                bool
	}{
		{a, "p", "p", false}, {a, "p", "q", true}, {a, "q", "q", false},
		{b, "q", "p", true}, {a, "q", "q", false}, {a, "q", "q", false},
	} {
		s := sourcetest.Taken(t, map[string]string{step.name: step.observed + "\n"})
		var edits Edits
		edits.Record(0, &action, Inputs{step.name: valueOf(execution.Written{Content: []byte(step.staged + "\n")})}, "", step.name)
		prior := graph.engine
		got := graph.Invalidate(t.Context(), s, cutting{&count}, edits, nil)
		if got[0] != step.changed || count != i+1 || graph.engine == nil || prior != nil && prior != graph.engine {
			t.Fatalf("revision %d changed %v probes %d", i, got, count)
		}
	}
}

func TestDefinitionRetainsImmutableBaseline(t *testing.T) {
	const name = "app/a.go"
	s := sourcetest.Taken(t, map[string]string{name: "p\n"})
	var graph Definitions
	var edits Edits
	action := listing()
	count := 0
	for _, body := range []string{"p\n", "q\n", "p\n"} {
		edits.Record(0, &action, Inputs{name: valueOf(execution.Written{Content: []byte(body)})}, "", name)
		if got := graph.Invalidate(t.Context(), s, cutting{&count}, edits, nil); got[0] != (body != "p\n") {
			t.Fatalf("staged %q, changed %v", body, got)
		}
	}
}

func TestDependencyExcerptsFollowTheProviderAndWholeSelectionsWin(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"lib/sub/a.go": "package a\nfunc A(){}\n", "lib/go.mod": "module a\n"})
	for _, into := range []string{"../lib", "deps/lib"} {
		t.Run(into, func(t *testing.T) {
			action := listing()
			action.Sources = nil
			h := plan.Handed{Root: "lib", Into: into, Patterns: []string{"**"}, Excerpted: []string{"sub/*.go"}}
			action.Handed = []plan.Handed{h}
			for _, whole := range []bool{false, true} {
				if whole {
					h.Excerpted = nil
					action.Handed = append(action.Handed, h)
				}
				asked := 0
				got, err := Of(t.Context(), snapshot, cutting{&asked}, action, installed(), nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				prefix, files, writes := "lib/", got.Inputs, got.Written
				if into == "deps/lib" {
					copy := got.Copies["app/deps/lib"]
					prefix, files, writes = "", copy.Files, copy.Written
				}
				name := prefix + "sub/a.go"
				if !slices.Contains(files, prefix+"go.mod") || slices.Contains(files, name) != whole {
					t.Fatal(files)
				}
				if whole && (asked != 0 || len(writes) != 0) || !whole && (asked != 1 || string(writes[name].Content) != "package a\n") {
					t.Fatalf("whole=%t asked=%d writes=%v", whole, asked, writes)
				}
			}
		})
	}
}

func TestCopiedExcerptCannotOccupyTheRuntimeDirectory(t *testing.T) {
	for _, at := range []string{"deps", RuntimeDirectory} {
		got := taken(nil, nil, nil, map[string]execution.Copy{at: {Written: map[string]execution.Written{"file": {}}}})
		if got != (at == RuntimeDirectory) {
			t.Fatalf("%s taken=%t", at, got)
		}
	}
}

func TestProviderEditsCompareWhatWasStagedAtEveryDestination(t *testing.T) {
	const name = "lib/sub/a.go"
	for _, into := range []string{"../lib", "deps/lib"} {
		for _, full := range []string{"", "other", "source", "workspace"} {
			t.Run(into+"/"+full, func(t *testing.T) {
				action := listing()
				action.Handed = []plan.Handed{{Root: "lib", Into: into, Patterns: []string{"**"}, Excerpted: []string{"sub/*.go"}}}
				switch full {
				case "other":
					action.Handed = append(action.Handed, plan.Handed{Root: "lib", Into: "other", Patterns: []string{"**"}})
				case "source":
					action.Sources = append(action.Sources, pattern.Group{Directory: "lib", Patterns: []string{"**"}})
				case "workspace":
					action.WorkspaceFiles = []string{name}
				}
				snapshot := func(body string) *source.Snapshot {
					return sourcetest.Taken(t, map[string]string{name: body, "app/main.go": "package main\n"})
				}
				var record Record
				count := 0
				_, err := OfRecording(t.Context(), snapshot("package a\nfunc A(){}"), cutting{&count}, action, installed(), nil, nil, &record)
				if err != nil {
					t.Fatal(err)
				}
				var edits Edits
				if edits.Record(0, &action, record.Inputs, "", name) != (full == "") {
					t.Fatalf("unexpected comparison for %v", record.Inputs)
				}
				if full != "" {
					return
				}
				if !edits.Record(0, &action, record.Inputs, "", "app/main.go") {
					t.Fatal("lost own projection")
				}
				var graph Definitions
				for _, pkg := range []string{"a", "b"} {
					changed := graph.Invalidate(t.Context(), snapshot("package "+pkg+"\nfunc B(){}"), cutting{&count}, edits, nil)
					if changed[0] != (pkg != "a") {
						t.Fatalf("package %s changed=%v", pkg, changed)
					}
				}
			})
		}
	}
}

func TestFullProviderCopyOverridesAnOwnExcerpt(t *testing.T) {
	action := listing()
	action.Handed = []plan.Handed{{Root: "app", Into: "other", Patterns: []string{"**"}}}
	s := sourcetest.Taken(t, map[string]string{"app/main.go": "package main\n"})
	var record Record
	count := 0
	_, err := OfRecording(t.Context(), s, cutting{&count}, action, installed(), nil, nil, &record)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := record.Inputs["app/main.go"]; ok {
		t.Fatal("full copy compared as excerpt")
	}
}

func (g *Definitions) Invalidate(ctx context.Context, s *source.Snapshot, excerpts plan.Excerpter, e Edits, changed map[int]bool) map[int]bool {
	a, changed := g.Begin(ctx, s, excerpts, e, changed)
	a.Close()
	return changed
}

func TestAttemptSharesOneLazyComparisonTransaction(t *testing.T) {
	var g Definitions
	idle, changed := g.Begin(t.Context(), nil, nil, nil, nil)
	idle.Close()
	if changed != nil || g.engine != nil {
		t.Fatal("idle attempt opened DICE")
	}
	const name = "app/a.go"
	snapshot := sourcetest.Taken(t, map[string]string{name: "p\n"})
	action := listing()
	var edits Edits
	edits.Record(0, &action, Inputs{name: valueOf(execution.Written{Content: []byte("p\n")})}, "", name)
	count := 0
	a, changed := g.Begin(t.Context(), snapshot, cutting{&count}, edits, nil)
	defer a.Close()
	if len(changed) != 0 {
		t.Fatal(changed)
	}
	if a.tx == nil || a.Transaction() != a.tx {
		t.Fatal("input and output comparisons need the same transaction")
	}
	b, _ := g.Begin(t.Context(), nil, nil, nil, nil)
	defer b.Close()
	if b.Transaction() == a.Transaction() {
		t.Fatal("overlapping builds shared a transaction")
	}
}

func TestOutputOnlyAttemptPreservesVerifiedInputs(t *testing.T) {
	const name = "app/a.go"
	s := sourcetest.Taken(t, map[string]string{name: "p\n"})
	var g Definitions
	action := listing()
	var edits Edits
	edits.Record(0, &action, Inputs{name: valueOf(execution.Written{Content: []byte("p\n")})}, "", name)
	count := 0
	first, changed := g.Begin(t.Context(), s, cutting{&count}, edits, nil)
	defer first.Close()
	if changed[0] {
		t.Fatal(changed)
	}
	outputs, _ := g.Begin(t.Context(), nil, nil, nil, nil)
	if outputs.Transaction() == nil {
		t.Fatal("missing output transaction")
	}
	closed := make(chan struct{})
	go func() {
		outputs.Close()
		close(closed)
	}()
	first.Close()
	<-closed

	// No new inputs supplied. Only a retained comparison can answer.
	probe, err := g.engine.Updater(nil).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ok, err := dice.Compute(probe, actionDefinitionKey(0))
	probe.Close()
	if err != nil || !ok {
		t.Fatal("lost verified input", ok, err)
	}
	edited := sourcetest.Taken(t, map[string]string{name: "q\n"})
	if !g.Invalidate(t.Context(), edited, cutting{&count}, edits, nil)[0] || count != 2 {
		t.Fatal("missed the next edit", count)
	}
}

func TestPluginBatchesShareOneFileObservation(t *testing.T) {
	const name = "input"
	root := t.TempDir()
	file := filepath.Join(root, name)
	if err := os.WriteFile(file, []byte("source"), 0644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, future, future); err != nil {
		t.Fatal(err)
	}
	keeper := source.OpenKeeper(filepath.Join(t.TempDir(), "state"), "test")
	s := sourcetest.Existing(t, keeper, root)
	var edits Edits
	for i, plugin := range []string{"first", "second"} {
		a := listing()
		a.Label.Plugin = plugin
		inputs := Inputs{name: valueOf(execution.Written{Content: []byte(plugin)})}
		if !edits.Record(i, &a, inputs, "", name) {
			t.Fatal(plugin)
		}
	}
	ctx, finish := s.WithValidation(t.Context())
	defer finish()
	if _, found, err := s.ValidationDigest(ctx, "", name); err != nil || !found {
		t.Fatal(found, err)
	}
	want := 1
	if len(keeper.Unkept()) != 0 {
		want = 2
	}
	got := new(Definitions).Invalidate(ctx, s, byPlugin{}, edits, nil)
	if len(got) != 0 || s.Hashed() != want {
		t.Fatalf("changed %v, hashed %d times", got, s.Hashed())
	}
}

type byPlugin struct{}

func (byPlugin) Excerpt(_ context.Context, plugin string, _ []plan.Whole, _ func(string) ([]byte, error)) ([][]byte, error) {
	return [][]byte{[]byte(plugin)}, nil
}

func TestProjectionRevisionsKeepTheirOwnFilesAndRetry(t *testing.T) {
	const path = "app/a.go"
	a := listing()
	var edits Edits
	expected := valueOf(execution.Written{Content: []byte("first\n")})
	if !edits.Record(0, &a, Inputs{path: expected}, "", path) {
		t.Fatal("missing edit")
	}
	first := sourcetest.Taken(t, map[string]string{path: "first\n"})
	second := sourcetest.Taken(t, map[string]string{path: "second\n"})
	count := 0
	var graph Definitions
	earlier, changed := graph.Begin(t.Context(), first, cutting{&count}, edits, nil)
	defer earlier.Close()
	if changed[0] {
		t.Fatal("first rejected")
	}
	later, changed := graph.Begin(t.Context(), second, cutting{&count}, edits, nil)
	defer later.Close()
	if !changed[0] {
		t.Fatal("second reused the first file")
	}
	if err := dice.Changed(graph.engine.Updater(nil), stagedKey{position: 0}); !errors.Is(err, dice.ErrInjectedKeyInvalidated) {
		t.Fatal("staged definition accepted a forced recomputation", err)
	}
	for attempt, want := range map[*Comparisons]bool{earlier: true, later: false} {
		match, err := dice.Compute(attempt.Transaction(), actionDefinitionKey(0))
		if err != nil || match != want {
			t.Fatal(match, err, want)
		}
	}
	earlier.Close()
	later.Close()
	if !graph.Invalidate(t.Context(), first, new(failedCut), edits, nil)[0] {
		t.Fatal("failed plugin reused a prior answer")
	}
	if graph.Invalidate(t.Context(), first, cutting{&count}, edits, nil)[0] || count != 3 {
		t.Fatal("retry failed", count)
	}
}
