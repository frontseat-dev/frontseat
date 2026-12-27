package evaluate

import (
	"context"
	"errors"
	"strings"
	"testing"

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
	src := hintsOrderSource{Source: snap, hint: func(string, string) bool { return false }, digest: func(ctx context.Context, repo, path string) (string, bool, error) {
		if path == "missing" {
			return "", false, fail
		}
		return snap.Digest(ctx, repo, path)
	}}
	count := 0
	ok, err := trace.same(t.Context(), src, p.answers, &count, &Work{})
	if ok || !errors.Is(err, fail) || count != 1 || trace.queries[0].value != q.value {
		t.Fatalf("published after failure: %v %v %d", ok, err, count)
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
