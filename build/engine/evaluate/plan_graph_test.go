package evaluate

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/dice"
)

type planFiles struct {
	Source
	hashes map[string]string
	reads  map[string]int
}

func (s planFiles) Digest(_ context.Context, repo, file string) (string, bool, error) {
	key := repo + "/" + file
	s.reads[key]++
	digest, ok := s.hashes[key]
	return digest, ok, nil
}

func TestPlanGraphChecksSharedReadsOnceAndFollowsEqualReplies(t *testing.T) {
	ctx := t.Context()
	a := model.NewProjectRef("app", "a", "plugin")
	b := model.NewProjectRef("app", "b", "plugin")
	file := func(name, digest string) pluginhost.Read {
		return pluginhost.Read{Import: "read", Argument: name, Found: true, Digest: digest}
	}
	initial := func(name string) *askedPlan {
		return &askedPlan{answer: &pluginv1.PlanResponse{}, reads: []pluginhost.Read{file("shared", "1"), file(name, "1")}}
	}
	calls := map[model.ProjectRef]*askedPlan{a: initial("a"), b: initial("b")}
	src := planFiles{hashes: map[string]string{"app/shared": "1", "app/a": "1", "app/b": "1", "app/./new": "1"}, reads: map[string]int{}}
	g, err := new(pluginSession).plan(ctx, targetRoot, calls, nil)
	if err != nil {
		t.Fatal(err)
	}
	var asked []model.ProjectRef
	again := func(ref model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
		asked = append(asked, ref)
		if ref != a {
			t.Fatalf("unexpected project %v", ref)
		}
		if src.hashes["app/./new"] == "2" {
			return nil, nil, errReplyChanged
		}
		return &pluginv1.PlanResponse{}, []pluginhost.Read{file("shared", "1"), file("./new", "1")}, nil
	}
	check := func(changes plan.Changes, full bool, want bool) {
		t.Helper()
		same, err := g.validate(ctx, src, changes, full, nil, again)
		if err != nil || same != want {
			t.Fatalf("same=%t err=%v", same, err)
		}
	}
	check(nil, true, true)
	if src.reads["app/shared"] != 1 || len(asked) != 0 {
		t.Fatal(src.reads, asked)
	}
	clear(src.reads)
	check(plan.Changes{"app": {"shared", "shared"}}, false, true)
	if src.reads["app/shared"] != 1 || len(asked) != 0 {
		t.Fatal("duplicate source notifications", src.reads, asked)
	}
	clear(src.reads)
	src.hashes["app/a"] = "2"
	check(plan.Changes{"app": {"a"}}, false, true)
	if len(asked) != 1 || src.reads["app/b"] != 0 || src.reads["app/shared"] != 0 {
		t.Fatal(src.reads, asked)
	}
	clear(src.reads)
	src.hashes["app/a"] = "3"
	check(plan.Changes{"app": {"a"}}, false, true)
	if len(asked) != 1 || len(src.reads) != 0 {
		t.Fatal("retained obsolete edge", src.reads, asked)
	}
	src.hashes["app/./new"] = "2"
	check(plan.Changes{"app": {"new"}}, false, false)
	if len(asked) != 2 {
		t.Fatal(asked)
	}
}

func TestPlanGraphInvalidatesAliasedFileAndRejectsChangedReply(t *testing.T) {
	ctx := t.Context()
	ref := model.NewProjectRef("repo", "pkg", "plugin")
	file := pluginhost.Read{Import: "read", Argument: "./main.go", Found: true, Digest: "before"}
	g, err := new(pluginSession).plan(ctx, targetRoot, map[model.ProjectRef]*askedPlan{ref: {answer: new(pluginv1.PlanResponse), reads: []pluginhost.Read{file}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := planFiles{hashes: map[string]string{"repo/./main.go": "after"}, reads: map[string]int{}}
	changed := func(model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
		file.Digest = "after"
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{{Name: "changed"}}}, []pluginhost.Read{file}, nil
	}
	for _, delta := range []plan.Changes{{"repo": {"main.go"}}, nil} {
		if same, err := g.validate(ctx, src, delta, false, nil, changed); err != nil || same {
			t.Fatalf("changed Plan reused: same=%v err=%v", same, err)
		}
	}
	src.hashes["repo/./main.go"] = "before"
	if same, err := g.validate(ctx, src, nil, false, nil, changed); err != nil || !same {
		t.Fatalf("original reply not recovered: same=%v err=%v", same, err)
	}
}

func (s planFiles) Within(_ context.Context, repo, dir string, patterns []string) ([]string, error) {
	s.reads[repo+"/glob"]++
	if _, ok := s.hashes[repo+"/new"]; ok {
		return []string{"new"}, nil
	}
	return nil, nil
}

func TestPlanGraphRechecksGlobAndAbsentFileWithoutADelta(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"read", "glob"} {
		t.Run(kind, func(t *testing.T) {
			ref := model.NewProjectRef("app", "pkg", "plugin")
			src := planFiles{hashes: map[string]string{}, reads: map[string]int{}}
			view := repositoryView{source: src, repository: "app"}
			in, err := pluginhost.Observe(ctx, view, pluginhost.Read{Import: kind, Argument: "new"})
			if err != nil {
				t.Fatal(err)
			}
			g, err := new(pluginSession).plan(ctx, targetRoot, map[model.ProjectRef]*askedPlan{ref: {answer: new(pluginv1.PlanResponse), reads: []pluginhost.Read{in}}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			ask := func(model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
				calls++
				return nil, nil, errReplyChanged
			}
			if same, err := g.validate(ctx, src, nil, true, nil, ask); err != nil || !same || calls != 0 {
				t.Fatal(same, err, calls)
			}
			src.hashes["app/new"] = "created"
			if same, err := g.validate(ctx, src, nil, true, nil, ask); err != nil || same || calls != 1 {
				t.Fatal(same, err, calls)
			}
		})
	}
}

func TestRetainedPlanRequiresProviderEvidenceEvenWithEqualReply(t *testing.T) {
	ctx := t.Context()
	const manifest = "lib/lib.csproj"
	out, fake, _ := evaluated(t, func(req *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		resp := compiles(req)
		replaced(resp).Requires = needs(requires("app", "Lib", false))
		return resp
	}, dotnet("app", "App", true), built("lib", "Lib"))
	out.Root = ""
	fake.planReads = []pluginhost.Read{{Import: "read", Argument: manifest, Found: true, Digest: "before"}}
	grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")}}
	var universe []plan.Action
	calls, err := plannedReads(ctx, nil, nil, fake, &out, grid.run, &universe)
	if err != nil {
		t.Fatal(err)
	}
	src := planFiles{hashes: map[string]string{"/" + manifest: "after"}, reads: map[string]int{}}
	for _, keep := range []bool{false, true} {
		g, err := new(pluginSession).plan(ctx, targetRoot, calls, nil)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := g.validate(ctx, src, nil, true, nil, func(ref model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
			var inputs []pluginhost.Read
			if keep {
				inputs = []pluginhost.Read{{Import: "read", Argument: manifest, Found: true, Digest: "after"}}
			}
			return calls[ref].answer, inputs, nil
		})
		if err != nil || ok != keep {
			t.Fatalf("keep exact read=%v: held=%v err=%v", keep, ok, err)
		}
	}
}

func TestWorkerEvidenceParticipatesInPlanValidation(t *testing.T) {
	left := evaluatedOf("{}")
	left.Touched = []string{"a", "b"}
	before := digestsOf(left)
	left.Touched = []string{"b", "a"}
	if !slices.Equal(before, digestsOf(left)) {
		t.Fatal("read order influenced validation")
	}
	left.Touched = []string{"a"}
	if slices.Equal(before, digestsOf(left)) {
		t.Fatal("lost provider read ignored")
	}
}

func BenchmarkRetainedPluginPlans(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			calls := make(map[model.ProjectRef]*askedPlan, n)
			src := planFiles{hashes: map[string]string{}, reads: map[string]int{}}
			for i := range n {
				name := strconv.Itoa(i)
				ref := model.NewProjectRef("app", name, "plugin")
				calls[ref] = &askedPlan{answer: &pluginv1.PlanResponse{}, reads: []pluginhost.Read{{Import: "read", Argument: name, Found: true, Digest: "1"}}}
				src.hashes["app/"+name] = "1"
			}
			g, err := new(pluginSession).plan(b.Context(), targetRoot, calls, nil)
			if err != nil {
				b.Fatal(err)
			}
			changed := plan.Changes{"app": {"0"}}
			count := 0
			ask := func(ref model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
				count++
				return &pluginv1.PlanResponse{}, []pluginhost.Read{{Import: "read", Argument: ref.Root, Found: true, Digest: src.hashes["app/"+ref.Root]}}, nil
			}
			if held, err := g.validate(b.Context(), src, nil, true, nil, nil); err != nil || !held {
				b.Fatal(held, err)
			}
			clear(src.reads)
			for b.Loop() {
				if count%2 == 0 {
					src.hashes["app/0"] = "2"
				} else {
					src.hashes["app/0"] = "1"
				}
				if held, err := g.validate(b.Context(), src, changed, false, nil, ask); !held || err != nil {
					b.Fatal(held, err)
				}
			}
			if count != b.N || len(src.reads) != 1 || src.reads["app/0"] != b.N {
				b.Fatalf("%d calls for %d edits, %d distinct reads", count, b.N, len(src.reads))
			}
			b.ReportMetric(float64(count)/float64(b.N), "plans/op")
		})
	}
}

func TestPlanRootsShareEngineAndRetireIndependently(t *testing.T) {
	ctx := t.Context()
	session := new(pluginSession)
	ref := model.NewProjectRef("app", "a", "plugin")
	plans := func(digest string) map[model.ProjectRef]*askedPlan {
		return map[model.ProjectRef]*askedPlan{ref: {answer: new(pluginv1.PlanResponse), reads: []pluginhost.Read{{Import: "read", Argument: "file", Found: true, Digest: digest}}}}
	}
	build, err := session.plan(ctx, targetRoot, plans("build"), nil)
	if err != nil {
		t.Fatal(err)
	}
	query, err := session.plan(ctx, wholeRoot, plans("query"), nil)
	if err != nil {
		t.Fatal(err)
	}
	src := planFiles{hashes: map[string]string{}, reads: map[string]int{}}
	check := func(p *planGraph, digest string, full bool) {
		t.Helper()
		src.hashes["app/file"] = digest
		if same, err := p.validate(ctx, src, nil, full, nil, nil); err != nil || !same {
			t.Fatal(digest, same, err)
		}
	}
	check(build, "build", false)
	if session.engine != nil {
		t.Fatal("unchanged plan seeded the graph")
	}
	check(build, "build", true)
	check(query, "query", true)
	analysis := session.record(analysisRoot, nil, &trackedReads{repositories: []string{"app"}, byRepository: map[string][]pluginhost.Read{"app": plans("analysis")[ref].reads}})
	checkAnalysis := func() {
		t.Helper()
		src.hashes["app/file"] = "analysis"
		if same, err := analysis.validate(ctx, nil, true, nil, func(int) Source { return src }, nil); err != nil || !same {
			t.Fatal("analysis root lost", same, err)
		}
	}
	checkAnalysis()
	if build.graph.session != query.graph.session || build.graph.session != analysis.session || session.engine == nil {
		t.Fatal("separate engines")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := session.plan(cancelled, targetRoot, plans("cancelled"), nil); err == nil {
		t.Fatal("cancelled replacement succeeded")
	}
	check(build, "build", true)
	build, err = session.plan(ctx, targetRoot, plans("new"), nil)
	if err != nil {
		t.Fatal(err)
	}
	check(build, "new", true)
	check(query, "query", true)
	checkAnalysis()
}

func TestUnchangedPlanRejectsConflictingObservations(t *testing.T) {
	calls := map[model.ProjectRef]*askedPlan{}
	for _, digest := range []string{"old", "new"} {
		ref := model.NewProjectRef("app", digest, "plugin")
		calls[ref] = &askedPlan{reads: []pluginhost.Read{{Import: "read", Argument: "shared", Found: true, Digest: digest}}}
	}
	p, err := new(pluginSession).plan(t.Context(), targetRoot, calls, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.validate(t.Context(), nil, nil, false, nil, nil); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestFirstUnrelatedEditDefersPluginGraph(t *testing.T) {
	for _, scope := range []int{0, 1} {
		for _, file := range []string{"config", "./config"} {
			session := new(pluginSession)
			call := pluginCall{repository: "app", scope: scope, reads: []pluginhost.Read{{Import: "read", Argument: file, Found: true, Digest: "before"}}}
			graph := session.record(targetRoot, []pluginCall{call}, nil)
			src := planFiles{hashes: map[string]string{"app/" + file: "after"}, reads: map[string]int{}}
			view := func(i int) Source {
				if i != scope {
					t.Fatalf("view %d, want %d", i, scope)
				}
				return src
			}
			asked := 0
			ask := func(int) ([]pluginhost.Read, error) { asked++; return nil, errReplyChanged }
			files := plan.Changes{"other": {"config"}, "app": {"unread"}}
			same, err := graph.validate(t.Context(), files, false, nil, view, ask)
			if !same || err != nil || session.engine != nil || len(src.reads) != 0 || asked != 0 {
				t.Fatalf("unrelated edit seeded or replayed %q in view %d: same=%v err=%v", file, scope, same, err)
			}
			files["app"] = append(files["app"], "config")
			same, err = graph.validate(t.Context(), files, false, nil, view, ask)
			if same || err != nil || asked != 1 || src.reads["app/"+file] != 1 {
				t.Fatalf("missed %q in view %d: same=%v err=%v asked=%d reads=%v", file, scope, same, err, asked, src.reads)
			}
		}
	}
}

func BenchmarkFirstPluginEdit(b *testing.B) {
	for _, tc := range []struct {
		name, edit string
		shared     bool
	}{
		{"unread", "unread", false},
		{"relevant", "0", false},
		{"shared", "0", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			calls := make([]pluginCall, 1000)
			for i := range calls {
				file := strconv.Itoa(i)
				if tc.shared {
					file = "0"
				}
				calls[i] = pluginCall{repository: "app", reads: []pluginhost.Read{{Import: "read", Argument: file, Found: true, Digest: "1"}}}
			}
			src := planFiles{hashes: map[string]string{"app/0": "1"}, reads: map[string]int{}}
			files := plan.Changes{"app": {tc.edit}}
			b.ReportAllocs()
			for b.Loop() {
				graph := new(pluginSession).record(targetRoot, calls, nil)
				if ok, err := graph.validate(b.Context(), files, false, nil, func(int) Source { return src }, nil); !ok || err != nil {
					b.Fatal(ok, err)
				}
			}
		})
	}
}

func TestEvaluationOutputsArePlanDependenciesWithoutFileReads(t *testing.T) {
	ctx := t.Context()
	session := new(pluginSession)
	id := model.Label{Name: "evaluate"}
	for _, changed := range [][]string{{"old", "other-shard"}, {"new", "shard"}, nil} {
		build, err := session.plan(ctx, targetRoot, nil, evaluationOutputs{id: {"old", "shard"}})
		if err != nil {
			t.Fatal(err)
		}
		query, err := session.plan(ctx, wholeRoot, nil, evaluationOutputs{id: {"query"}})
		if err != nil {
			t.Fatal(err)
		}
		check := func(g *planGraph, outputs []string, want bool) {
			t.Helper()
			ok, err := g.validate(ctx, nil, nil, false, evaluationOutputs{id: outputs}, nil)
			if err != nil || ok != want {
				t.Fatalf("outputs %v: held %v want %v, err %v", outputs, ok, want, err)
			}
		}
		check(build, []string{"old", "shard"}, true)
		check(query, []string{"query"}, true)
		check(build, changed, false)
		check(build, []string{"old", "shard"}, true)
		check(build, changed, false)
		if ok, err := build.validate(ctx, nil, nil, false, nil, nil); err != nil || !ok {
			t.Fatalf("reverted edit without a new grid result: held %v, err %v", ok, err)
		}
		check(query, []string{"query"}, true)
	}
}

func TestRejectedValidationRetainsInjectedEvaluationEvidence(t *testing.T) {
	id := model.Label{Name: "evaluate"}
	original := []string{"result", "provider"}
	session := new(pluginSession)
	ctx := t.Context()
	p, err := session.plan(ctx, targetRoot, nil, evaluationOutputs{id: original})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range [][]string{original, {"result", "changed"}, nil, original} {
		held, err := p.validate(ctx, nil, nil, false, evaluationOutputs{id: value}, nil)
		if err != nil || held != slices.Equal(value, original) {
			t.Fatalf("evidence %v: held %v, error %v", value, held, err)
		}
		// Read directly from DICE with no grid result or plan callback.
		tx, err := session.engine.Updater(&pluginRevision{}).Commit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := dice.Compute(tx, evaluationKey{root: targetRoot, label: id})
		tx.Close()
		if err != nil || !slices.Equal(got, original) {
			t.Fatalf("after %v, retained %v, error %v", value, got, err)
		}
	}
}

func TestCancelledPlanValidationCannotRestoreOverNewerEvidence(t *testing.T) {
	var versions dice.Versions
	ctx, cancel := context.WithCancel(versions.Next().Bind(t.Context()))
	defer cancel()
	next := versions.Next().Bind(t.Context())
	session := new(pluginSession)
	ref := model.NewProjectRef("repo", "pkg", "plugin")
	read := pluginhost.Read{Import: "read", Argument: "file", Found: true, Digest: "previous"}
	id := model.Label{Name: "evaluate"}
	grid := evaluationOutputs{id: {"previous"}}
	p, err := session.plan(ctx, targetRoot, map[model.ProjectRef]*askedPlan{ref: {reads: []pluginhost.Read{read}}}, grid)
	if err != nil {
		t.Fatal(err)
	}
	key := evaluationKey{root: targetRoot, label: id}
	src := planFiles{hashes: map[string]string{"repo/file": "changed"}, reads: map[string]int{}}
	held, err := p.validate(ctx, src, nil, true, grid, func(model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
		// Advance DICE while the older callback is still active.
		u := session.engine.Updater(nil)
		dice.ChangedTo(u, key, []string{"newer"})
		newer, err := u.Commit(next)
		if err != nil {
			t.Fatal(err)
		}
		newer.Close()
		cancel()
		return nil, nil, ctx.Err()
	})
	if held || !errors.Is(err, context.Canceled) {
		t.Fatalf("held %v, error %v", held, err)
	}
	tx, err := session.engine.Updater(nil).Commit(next)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if got, err := dice.Compute(tx, key); err != nil || !slices.Equal(got, []string{"newer"}) {
		t.Fatalf("after cancellation, retained %v, error %v", got, err)
	}
}

func BenchmarkReassertEvaluationEvidence(b *testing.B) {
	outputs := make(evaluationOutputs)
	for i := range 1000 {
		outputs[model.Label{Name: strconv.Itoa(i)}] = []string{"result", "provider"}
	}
	p, err := new(pluginSession).plan(b.Context(), targetRoot, nil, outputs)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if held, err := p.validate(b.Context(), nil, nil, false, outputs, nil); err != nil || !held {
			b.Fatal(held, err)
		}
	}
}

func TestOneChangedEvaluationCanInvalidateBothPlans(t *testing.T) {
	ctx := t.Context()
	id := model.Label{Name: "evaluate"}
	grid := &printing{said: "changed"}
	engine := &retainedEngine{grid: grid.run}
	var session pluginSession
	var checked checkedBatch
	for _, root := range []pluginRoot{wholeRoot, targetRoot} {
		plans, err := session.plan(ctx, root, nil, evaluationOutputs{id: digestsOf(evaluatedOf("original"))})
		if err != nil {
			t.Fatal(err)
		}
		k := keptPlanning{plans: plans, ran: []plan.Action{{Label: id}}}
		if held, err := engine.holds(ctx, planFiles{}, &k, nil, &Work{}, &checked); err != nil || held {
			t.Fatalf("root %v held=%v err=%v", root, held, err)
		}
	}
	if grid.ran != 1 {
		t.Fatalf("the same validation ran %d times", grid.ran)
	}
}

func TestFailedEvaluationCannotSeedAReusablePlan(t *testing.T) {
	ctx := t.Context()
	id := model.Label{Name: "evaluate"}
	for _, failed := range []bool{true, false} {
		result := evaluatedOf("{}")
		if failed {
			result = Evaluated{}
		}
		plans, err := new(pluginSession).plan(ctx, targetRoot, nil, evaluationOutputs{id: digestsOf(result)})
		if err != nil {
			t.Fatal(err)
		}
		k := keptPlanning{failed: failed, plans: plans, ran: []plan.Action{{Label: id}}}
		calls := 0
		grid := func(context.Context, Source, []plan.Action, []plan.Action) map[model.Label]Evaluated {
			calls++
			return map[model.Label]Evaluated{id: evaluatedOf("{}")}
		}
		wantCalls := 1
		if failed {
			wantCalls = 0
		}
		engine := &retainedEngine{grid: grid}
		if ok, err := engine.holds(ctx, planFiles{}, &k, nil, &Work{}, new(checkedBatch)); err != nil || ok == failed || calls != wantCalls {
			t.Fatalf("failed %v: held %v, grid calls %d, err %v", failed, ok, calls, err)
		}
	}
}

func TestPluginObservationsAreComputedWhileGridOutputsAreInjected(t *testing.T) {
	ctx := t.Context()
	s := new(pluginSession)
	ref := model.NewProjectRef("repo", "pkg", "plugin")
	read := pluginhost.Read{Import: "read", Argument: "config", Found: true, Digest: "original"}
	id := model.Label{Name: "evaluate"}
	p, err := s.plan(ctx, targetRoot, map[model.ProjectRef]*askedPlan{ref: {reads: []pluginhost.Read{read}}}, evaluationOutputs{id: {"grid"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.graph.seed(ctx); err != nil {
		t.Fatal(err)
	}
	src := planFiles{hashes: map[string]string{"repo/config": "edited"}, reads: make(map[string]int)}
	input := &pluginRevision{view: func(int) Source { return src }}
	key := p.graph.calls[0].key(read)
	before, err := s.engine.Updater(input).Commit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	if got, err := dice.Compute(before, key); err != nil || got != read || len(src.reads) != 0 {
		t.Fatal("seed did not preserve the original observation", got, src.reads, err)
	}
	u := s.engine.Updater(input)
	u.Clear()
	after, err := u.Commit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	grid := evaluationKey{root: targetRoot, label: id}
	if err := dice.Changed(s.engine.Updater(input), grid); !errors.Is(err, dice.ErrInjectedKeyInvalidated) {
		t.Fatal("grid evidence accepted a forced recomputation", err)
	}
	if got, err := dice.Compute(after, grid); err != nil || !slices.Equal(got, []string{"grid"}) {
		t.Fatal(got, err)
	}
	if got, err := dice.Compute(after, key); err != nil || got.Digest != "edited" || src.reads["repo/config"] != 1 {
		t.Fatal("stale observation survived clear", got, src.reads, err)
	}
}
