package evaluate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
)

type analysisFiles struct {
	planFiles
	changes map[string][]string
}

func (s analysisFiles) Repositories() []string          { return []string{"app"} }
func (s analysisFiles) Holding() any                    { return true }
func (s analysisFiles) Holds(context.Context, any) bool { return false }
func (s analysisFiles) InputChanges(context.Context, any) (map[string][]string, bool) {
	return s.changes, true
}

func TestAnalysisTracksAnOptionalNamedFileThroughDICE(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	files := new(source.Keeper)
	const name = ".settings/optional"
	first := retainedTake(t, files, root)
	observe := func(src Source, path string) pluginhost.Read {
		t.Helper()
		read, err := pluginhost.Observe(ctx, repositoryView{source: src}, pluginhost.Read{Import: "read", Argument: path})
		if err != nil {
			t.Fatal(err)
		}
		return read
	}
	g := new(pluginSession).record(analysisRoot, []pluginCall{
		{reads: []pluginhost.Read{observe(first, "./"+name)}},
		{reads: []pluginhost.Read{observe(first, ".settings/other")}},
	}, nil)
	held := first.Holding()
	retainedWrite(t, root, name, "new")
	next := retainedTake(t, files, root)
	changes, ok := next.InputChanges(ctx, held)
	if !ok || !slices.Equal(changes[""], []string{name}) {
		t.Fatalf("optional input forced global validation: %v %v", changes, ok)
	}
	if _, ok := plan.Since(ctx, next, held); ok {
		t.Fatal("action staging confused a new input with a content edit")
	}
	var calls []int
	same, err := g.validate(ctx, changes, false, nil, func(int) Source { return next }, func(i int) ([]pluginhost.Read, error) {
		calls = append(calls, i)
		return []pluginhost.Read{observe(next, "./"+name)}, nil
	})
	if err != nil || !same || !slices.Equal(calls, []int{0}) {
		t.Fatalf("same %v, calls %v, error %v", same, calls, err)
	}
}

func TestAnalysisGraphSharesReadsAndValidatesOnlyEditedFiles(t *testing.T) {
	src := analysisFiles{planFiles: planFiles{hashes: map[string]string{"app/shared": "1", "app/other": "2"}, reads: map[string]int{}}}
	query := func(method, name string) retainedQuery {
		return retainedQuery{method: method, repository: "app", value: &answer{reads: []pluginhost.Read{{Import: "read", Argument: name, Found: true, Digest: src.hashes["app/"+name]}}}}
	}
	trace := &retainedTrace{structural: &trackedReads{repositories: src.Repositories()}, queries: []retainedQuery{query("Analyze", "shared"), query("Arrange", "shared"), query("Analyze", "other")}}
	check := func() {
		t.Helper()
		clear(src.reads)
		if ok, err := trace.same(t.Context(), src, &Answers{}, new(int), &Work{}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	check()
	if src.reads["app/shared"] != 1 || src.reads["app/other"] != 1 {
		t.Fatal(src.reads)
	}
	src.changes = map[string][]string{"app": {"shared"}}
	check()
	if src.reads["app/shared"] != 1 || len(src.reads) != 1 {
		t.Fatal(src.reads)
	}
	src.changes = nil
	check()
	if len(src.reads) != 0 {
		t.Fatal(src.reads)
	}
}

func TestAnalysisGraphKeepsGeneratedReadsSeparate(t *testing.T) {
	src := analysisFiles{planFiles: planFiles{reads: map[string]int{}}}
	q := retainedQuery{method: "Analyze", repository: "app", value: &answer{reads: []pluginhost.Read{{Import: "read", Argument: "generated/output.go"}}}}
	trace := &retainedTrace{structural: &trackedReads{repositories: src.Repositories()}, queries: []retainedQuery{q, q}}
	trace.queries[1].guarded = true
	trace.queries[1].generated = []plan.GeneratedSource{{Repository: "app", Directory: "generated", Patterns: []string{"*.go"}}}
	ok, err := trace.same(t.Context(), src, &Answers{}, new(int), &Work{})
	if ok || err == nil || !strings.Contains(err.Error(), "analysis cannot read generated source") || src.reads["app/generated/output.go"] != 1 {
		t.Fatal(ok, err, src.reads)
	}
}

func TestAnalysisGraphPublishesEqualAnswersOnlyAfterValidation(t *testing.T) {
	root, p, files := warmRetained(t, 1)
	q := *queryProbe(t, p)
	fail := errors.New("second read failed")
	trace := &retainedTrace{structural: &trackedReads{repositories: []string{""}}, queries: []retainedQuery{q, {method: "Arrange", value: &answer{reads: []pluginhost.Read{{Import: "read", Argument: "missing"}}}}}}
	retainedWrite(t, root, "m0000/go.mod", "module example.com/m0000\n\ngo 1.27\n// comment\n")
	snap := retainedTake(t, files, root)
	digests := 0
	src := hintsOrderSource{Source: snap, hint: func(string, string) bool { return false }, digest: func(ctx context.Context, repo, path string) (string, bool, error) {
		if path == "missing" {
			return "", false, fail
		}
		if path == "m0000/go.mod" {
			digests++
		}
		return snap.Digest(ctx, repo, path)
	}}
	count := 0
	ok, err := trace.same(t.Context(), src, p.answers, &count, &Work{})
	if ok || !errors.Is(err, fail) || count != 1 || trace.queries[0].value != q.value {
		t.Fatalf("published after failure: %v %v %d", ok, err, count)
	}
	if digests != 1 {
		t.Errorf("checked the changed Analyze input %d times, want once", digests)
	}
	ok, err = trace.same(t.Context(), retainedTake(t, new(source.Keeper), root), p.answers, &count, &Work{})
	if !ok || err != nil || count != 2 || trace.queries[0].value == q.value {
		t.Fatalf("retry: %v %v %d", ok, err, count)
	}
}

func TestStructuralReadsShareAnalysisObservationsAndInvalidateFirst(t *testing.T) {
	src := analysisFiles{planFiles: planFiles{hashes: map[string]string{"app/config": "1", "app/shared": "2"}, reads: map[string]int{}}}
	config := pluginhost.Read{Import: "read", Argument: "config", Found: true, Digest: "1"}
	shared := pluginhost.Read{Import: "read", Argument: "shared", Found: true, Digest: "2"}
	trace := &retainedTrace{
		structural: &trackedReads{repositories: src.Repositories(), byRepository: map[string][]pluginhost.Read{"app": {config, shared}}},
		queries:    []retainedQuery{{method: "Analyze", repository: "app", value: &answer{reads: []pluginhost.Read{shared}}}},
	}
	validate := func(want bool) {
		t.Helper()
		clear(src.reads)
		count := 0
		ok, err := trace.same(t.Context(), src, &Answers{}, &count, &Work{})
		if ok != want || err != nil || count != 0 {
			t.Fatalf("same=%v error=%v reasked=%d", ok, err, count)
		}
	}
	validate(true)
	if src.reads["app/shared"] != 1 {
		t.Fatalf("duplicate structural and plugin reads: %v", src.reads)
	}
	src.changes = map[string][]string{"app": {"other"}}
	validate(true)
	if len(src.reads) != 0 {
		t.Fatal(src.reads)
	}
	src.hashes["app/config"] = "3"
	src.hashes["app/shared"] = "4"
	src.changes = map[string][]string{"app": {"shared", "config"}}
	validate(false)
	if src.reads["app/config"] != 1 || len(src.reads) != 1 {
		t.Fatal(src.reads)
	}
	src.hashes["app/config"] = "1"
	validate(false)
	src.hashes["app/shared"] = "2"
	validate(true)
}

func TestStructuralReadsWithoutPluginQueriesUseSnapshotChanges(t *testing.T) {
	src := analysisFiles{planFiles: planFiles{hashes: map[string]string{}, reads: map[string]int{}}}
	trace := &retainedTrace{structural: &trackedReads{repositories: src.Repositories(), byRepository: map[string][]pluginhost.Read{"app": {{Import: "read", Argument: "config"}}}}}
	for _, want := range []int{1, 0} {
		clear(src.reads)
		if ok, err := trace.same(t.Context(), src, nil, nil, nil); err != nil || !ok || src.reads["app/config"] != want {
			t.Fatal(ok, err, src.reads)
		}
	}
	src.hashes["app/config"] = "1"
	src.changes = map[string][]string{"app": {"config"}}
	if ok, err := trace.same(t.Context(), src, nil, nil, nil); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestStructuralGlobsDetectNewProjectsWithoutPluginQueries(t *testing.T) {
	for _, dir := range []string{"projects", ".projects"} {
		t.Run(dir, func(t *testing.T) {
			root := t.TempDir()
			keeper := new(source.Keeper)
			take := func() *source.Snapshot { return retainedTake(t, keeper, root) }
			retainedWrite(t, root, dir+"/a/project.yaml", "a")
			observed := &trackedSource{Source: take(), recorders: map[string]*pluginhost.Recorder{}}
			found, err := observed.Within(t.Context(), "", ".", []string{dir + "/*/project.yaml"})
			if err != nil || len(found) != 1 {
				t.Fatal(found, err)
			}
			trace := &retainedTrace{structural: observed.reads()}
			trace.hold(observed.Source)
			if trace.held == nil {
				t.Fatal("missing initial snapshot")
			}
			check := func(want bool) {
				t.Helper()
				if ok, err := trace.same(t.Context(), take(), nil, nil, nil); err != nil || ok != want {
					t.Fatal(ok, err)
				}
			}
			check(true)
			retainedWrite(t, root, dir+"/b/readme.txt", "unrelated")
			check(true)
			retainedWrite(t, root, dir+"/b/project.yaml", "b")
			check(false)
		})
	}
}

func TestUnchangedAnalysisRejectsConflictingObservations(t *testing.T) {
	src := analysisFiles{}
	first := pluginhost.Read{Import: "read", Argument: "config", Found: true, Digest: "first"}
	second := first
	second.Digest = "second"
	trace := &retainedTrace{
		structural: &trackedReads{repositories: src.Repositories(), byRepository: map[string][]pluginhost.Read{"app": {first}}},
		queries:    []retainedQuery{{repository: "app", method: "Analyze", value: &answer{reads: []pluginhost.Read{second}}}},
	}
	trace.hold(src)
	if ok, err := trace.same(t.Context(), src, nil, nil, nil); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestUnchangedAnalysisDefersGraphUntilFirstEdit(t *testing.T) {
	src := analysisFiles{planFiles: planFiles{hashes: map[string]string{"app/config": "1"}, reads: map[string]int{}}}
	trace := &retainedTrace{structural: &trackedReads{repositories: src.Repositories(), byRepository: map[string][]pluginhost.Read{
		"app": {{Import: "read", Argument: "config", Found: true, Digest: "1"}},
	}}}
	trace.hold(src)
	check := func(want bool) {
		t.Helper()
		if ok, err := trace.same(t.Context(), src, nil, nil, nil); err != nil || ok != want {
			t.Fatalf("same = %v, want %v, error %v", ok, want, err)
		}
	}
	check(true)
	if trace.session.engine != nil || len(src.reads) != 0 {
		t.Error("seeded DICE or reread the snapshot without any edits")
	}
	src.changes = map[string][]string{"app": {"unread"}}
	check(true)
	if trace.session.engine != nil || len(src.reads) != 0 {
		t.Fatal("unrelated edit seeded structural dependencies")
	}
	src.changes = map[string][]string{"app": {"config"}}
	src.hashes["app/config"] = "2"
	check(false)
	if trace.session.engine == nil || src.reads["app/config"] != 1 {
		t.Fatal(src.reads)
	}
}

func TestAnalysisAndPlanValidateOneDigestPerSnapshot(t *testing.T) {
	root := t.TempDir()
	const file = "manifest"
	retainedWrite(t, root, file, "one")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, file), future, future); err != nil {
		t.Fatal(err)
	}
	// Only a keeper configured for persistence reports untrusted filesystems.
	files := source.OpenKeeper(filepath.Join(t.TempDir(), "state"), "test")
	original := retainedTake(t, files, root)
	digest, ok, err := original.Digest(t.Context(), "", file)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	reads := []pluginhost.Read{{Import: "read", Argument: file, Digest: digest, Found: true}}
	trace := &retainedTrace{structural: &trackedReads{repositories: original.Repositories(), byRepository: map[string][]pluginhost.Read{"": reads}}}
	ref := model.NewProjectRef("", "app", "tool")
	plans, err := trace.session.plan(t.Context(), targetRoot, map[model.ProjectRef]*askedPlan{ref: {reads: reads}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	k := &keptPlanning{plans: plans}
	s := retainedTake(t, files, root)
	ctx, finish := s.WithValidation(t.Context())
	defer finish()
	if ok, err := trace.same(ctx, s, nil, new(int), &Work{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := new(retainedEngine).holds(ctx, s, k, nil, &Work{}, new(checkedBatch)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	want := 1
	if len(files.Unkept()) != 0 {
		want = 2
	}
	if n := s.Hashed(); n != want {
		t.Fatalf("hashed one manifest %d times, want %d", n, want)
	}
	guarded := retainedQuery{guarded: true, generated: []plan.GeneratedSource{{Directory: ".", Patterns: []string{file}}}}
	if _, _, err := guarded.view(pluginInputs(s)).Digest(ctx, "", file); err == nil || !strings.Contains(err.Error(), "cannot read generated source") {
		t.Fatalf("shared digest bypassed guard: %v", err)
	}
	retainedWrite(t, root, file, "two")
	next := retainedTake(t, files, root)
	if ok, err := trace.same(ctx, next, nil, new(int), &Work{}); ok || err != nil {
		t.Fatalf("different snapshot reused an earlier digest: %v %v", ok, err)
	}
}
