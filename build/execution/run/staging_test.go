package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

type failedInstall struct{ calls int }

func (g *failedInstall) Execute(context.Context, execution.Action) (execution.Result, error) {
	g.calls++
	return execution.Result{}, execution.ErrNotKept
}

func (g *failedInstall) Prepare(context.Context, execution.Action) (execution.Prepared, error) {
	panic("a failed install must stop staging")
}

func TestStagingNeverRetriesAnInstallOutsideTheRunner(t *testing.T) {
	for _, warm := range []bool{false, true} {
		name := "cold"
		if warm {
			name = "retained"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			testpins.Go(t, root)
			s, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
			if err != nil {
				t.Fatal(err)
			}
			grid := new(failedInstall)
			a := plan.Action{Label: model.Label{Name: "compile"}, Declared: &pluginv1.Action{Name: "compile", Tools: []string{"go"}, Command: &pluginv1.Command{Arguments: []string{"go", "build"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}}
			r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, []plan.Action{a})}
			if warm {
				_, before, err := r.prepare(t.Context(), s, []plan.Action{a})
				if err != nil {
					t.Fatal(err)
				}
				before.next.held = s.Holding()
				if before.next.held == nil {
					t.Fatal("missing previous inputs")
				}
				before.next.keys[0] = &stagedKey{environment: new(tools.EnvironmentID)}
				r.Staging.last.Store(t.Context(), before.next)
			}
			events := told(make(chan buildv1.Outcome, 4))
			restarts := 0
			events.Restarted = func(string, string) { restarts++ }
			if err := r.Run(t.Context(), s, []plan.Action{a}, events); err != nil {
				t.Fatal(err)
			}
			if grid.calls != 2 || restarts != 1 {
				t.Fatalf("got %d calls and %d restarts, want one install per attempt and one restart", grid.calls, restarts)
			}
		})
	}
}

func stagedGraph(t testing.TB, actions []plan.Action) *stagedPlan {
	t.Helper()
	graph, err := schedule.Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &stagedPlan{graph: graph, keys: make([]*stagedKey, len(actions))}
}

func (p *stagedPlan) retainAll() {
	p.batch.Retain(p.graph.Topology, p.environment, func(int, int) bool { return true })
}

func (p *stagedPlan) replayCandidates(changed map[int]bool) ([]int, []int) {
	order, envs, err := p.batch.Validate(changed, p.environment, func(int) (bool, error) { return true, nil })
	if err != nil {
		panic(err)
	}
	return order, envs
}

func TestChangedProducerExcludesItsConsumersTools(t *testing.T) {
	producer := plan.Action{Label: model.Label{Name: "build"}, WorkspaceFiles: []string{"main.go"}}
	consumer := plan.Action{Label: model.Label{Name: "package"}, Needs: []model.Label{producer.Label}}
	independent := plan.Action{Label: model.Label{Name: "other"}}
	actions := []plan.Action{producer, consumer, independent}
	p := stagedGraph(t, actions)
	for i := range p.keys {
		p.keys[i] = &stagedKey{environment: new(tools.EnvironmentID)}
	}
	p.retainAll()
	whole, all := p.replayCandidates(nil)
	if len(whole) != 3 || len(all) != 3 {
		t.Fatal(whole, all)
	}
	order, envs := p.replayCandidates(plan.IndexInputs(actions).Readers(actions, plan.Changes{"": {"main.go"}}))
	if len(order) != 1 || order[0] != 2 || len(envs) != 1 || envs[0] != 2 {
		t.Fatal(order, envs)
	}
}

func TestReplayOrderAfterEditingAnySubset(t *testing.T) {
	actions := []plan.Action{
		{Label: model.Label{Name: "consumer"}, Needs: []model.Label{{Name: "producer"}}},
		{Label: model.Label{Name: "outside"}},
		{Label: model.Label{Name: "producer"}},
		{Label: model.Label{Name: "independent"}},
		{Label: model.Label{Name: "peer"}},
	}
	p := stagedGraph(t, actions)
	order, envs := []int{2, 0, 3, 4}, []int{2, 0}
	a, b := new(tools.EnvironmentID), new(tools.EnvironmentID)
	for pos, i := range order {
		p.keys[i] = &stagedKey{environment: []*tools.EnvironmentID{a, b, b, a}[pos]}
	}
	p.batch.Retain(p.graph.Topology, p.environment, func(i, first int) bool { return i != 1 })
	_, original := p.replayCandidates(nil)
	for mask := range 1 << len(actions) {
		changed := map[int]bool{}
		for i := range actions {
			if mask&(1<<i) != 0 {
				changed[i] = true
			}
		}
		var want, toolsFor []int
		seen := map[*tools.EnvironmentID]bool{}
		for _, i := range order {
			if changed[i] || i == 0 && changed[2] {
				continue
			}
			want = append(want, i)
			if id := p.keys[i].environment; !seen[id] {
				seen[id] = true
				toolsFor = append(toolsFor, i)
			}
		}
		got, check := p.replayCandidates(changed)
		if !slices.Equal(got, want) || !slices.Equal(check, toolsFor) {
			t.Fatalf("edit %v: got %v %v, want %v %v", changed, got, check, want, toolsFor)
		}
		if len(want) == len(order) && &got[0] != &p.batch.Order()[0] {
			t.Fatal("edit outside the closed batch copied its order")
		}
		if slices.Equal(toolsFor, envs) && &check[0] != &original[0] {
			t.Fatal("unaffected tool checks were rebuilt")
		}
		if !slices.Equal(p.batch.Order(), order) || !slices.Equal(original, envs) {
			t.Fatal("changed retained order")
		}
	}
}

func independentBatch(t testing.TB, n int) *stagedPlan {
	t.Helper()
	actions := make([]plan.Action, n)
	for i := range actions {
		actions[i].Label.Name = fmt.Sprint(i)
	}
	p := stagedGraph(t, actions)
	id := new(tools.EnvironmentID)
	for i := range p.keys {
		p.keys[i] = &stagedKey{environment: id}
	}
	p.retainAll()
	return p
}

func TestReplayOrderAcrossWordBoundaries(t *testing.T) {
	p := independentBatch(t, 131)
	changed := map[int]bool{0: true, 63: true, 64: true, 65: true, 128: true, 130: true}
	var want []int
	for i := range p.keys {
		if !changed[i] {
			want = append(want, i)
		}
	}
	order, envs := p.replayCandidates(changed)
	if !slices.Equal(order, want) || !slices.Equal(envs, []int{1}) {
		t.Fatal(order, envs)
	}
}

func BenchmarkReplayOrder(b *testing.B) {
	const n = 10000
	p := independentBatch(b, n)
	for _, edits := range []int{0, 1, n / 2, n} {
		b.Run(fmt.Sprint(edits), func(b *testing.B) {
			changed := map[int]bool{}
			for i := range edits {
				changed[i*(n/edits)] = true
			}
			for b.Loop() {
				order, envs := p.replayCandidates(changed)
				if len(order) != n-edits || (edits < n && (len(envs) != 1 || envs[0] != min(edits, 1))) {
					b.Fatal("wrong replay selection")
				}
			}
		})
	}
}

type recoveringGrid struct {
	fail          bool
	firstPrepared atomic.Int32
}

func (g *recoveringGrid) Execute(context.Context, execution.Action) (execution.Result, error) {
	return execution.Result{Stdout: []byte("/root\n{}")}, nil
}
func (g *recoveringGrid) Prepare(ctx context.Context, a execution.Action) (execution.Prepared, error) {
	if a.Label == "//:x.first" {
		g.firstPrepared.Add(1)
	}
	return execution.Prepared{Key: a.Label, Execute: func(context.Context) (execution.Result, error) {
		if g.fail && a.Label == "//:x.second" {
			return execution.Result{ExitCode: 1}, nil
		}
		return execution.Result{}, nil
	}}, nil
}

func TestEqualProducerReplayMissKeepsInputsForStaging(t *testing.T) {
	ctx := t.Context()
	producer := model.Label{Name: "compile"}
	consumer := plan.Action{Label: model.Label{Name: "link"}, Needs: []model.Label{producer}}
	actions := []plan.Action{{Label: producer}, consumer}
	left := map[string]execution.Held{"lib": {Digest: execution.Digest{Hash: "a"}}}
	edges := []schedule.Handed{{From: producer, Left: left, Unchanged: true}}
	env := new(tools.EnvironmentID)
	old := &stagedKey{environment: env, replayable: true, reads: schedule.NewOutputReads(edges)}
	s := sourcetest.Taken(t, nil)
	answers := &cache.Remembering{Executor: new(recoveringGrid)}
	if _, err := answers.ExecuteRecording(ctx, execution.Action{Label: "link", Files: s, Held: left}, &old.definition); err != nil {
		t.Fatal(err)
	}
	var group cache.Group
	if !group.Add(old.definition) || group.Lookup(ctx, answers) == nil {
		t.Fatal("consumer was never replayable")
	}
	answers.Forget()
	keys := &attemptKeys{previous: stagedGraph(t, actions), next: stagedGraph(t, actions)}
	keys.previous.keys[1] = old
	keys.next.keys[0] = &stagedKey{environment: env}
	r := Runner{keys: keys, Answers: answers}
	worker := edgeRunner{running: running{runner: r, source: s}, actions: actions}
	// The scheduler omits inputs for equal producers. Ordinary execution
	// supplies them after the exact answer was evicted.
	if _, hit := worker.ReplayEdge(ctx, 1, []int{0}, nil, true); hit {
		t.Fatal("replayed evicted answer")
	}
	got, err := r.selectOutputs(ctx, s.Tree, consumer, edges)
	if err != nil || got.matching != old || len(got.edges) != 1 || got.edges[0].Left["lib"] != left["lib"] {
		t.Fatal("lost producer input or reusable definition", got, err)
	}
	if !got.replayMiss {
		t.Fatal("ordinary execution will repeat the failed exact lookup")
	}
}

func TestSharedFetchReplayEligibility(t *testing.T) {
	fetch := &pluginv1.SharedFetch{}
	a := plan.Action{Declared: &pluginv1.Action{Kind: &pluginv1.Action_SharedFetch{SharedFetch: fetch}}}
	if canReuse(a) {
		t.Fatal("host unpack must stage")
	}
	a.Declared.Command = &pluginv1.Command{Arguments: []string{"fetch"}}
	if !canReuse(a) {
		t.Fatal("shared command should participate in replay")
	}
	a.Fresh = true
	if canReuse(a) {
		t.Fatal("fresh command must stage")
	}
	a.Fresh = false
	fetch.Downloads = []*pluginv1.Download{{File: "archive"}}
	if canReuse(a) {
		t.Fatal("asset download must stage")
	}
	a.Declared.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}
	if canReuse(a) {
		t.Fatal("project fetch must stage")
	}
}

func TestOnlyGeneratedSourceProducersStayOutOfReplay(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	time.Sleep(30 * time.Millisecond)
	grid := new(recoveringGrid)
	producer := model.Label{Plugin: "x", Name: "generate"}
	claims := []plan.GeneratedSource{{Producer: producer, Directory: "gen", Patterns: []string{"*.go"}, Output: "out/"}}
	var actions []plan.Action
	for _, label := range []model.Label{{Plugin: "x", Name: "first"}, producer} {
		actions = append(actions, plan.Action{Label: label, GeneratedSources: claims,
			Declared: &pluginv1.Action{Name: label.Name, Command: &pluginv1.Command{Arguments: []string{label.Name}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}})
	}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, actions)}
	for range 2 {
		s, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Run(t.Context(), s, actions, told(make(chan buildv1.Outcome, 2))); err != nil {
			t.Fatal(err)
		}
		last := r.Staging.last.Load()
		if last == nil || len(last.batch.Order()) != 1 || last.batch.Order()[0] != 0 {
			t.Fatal("only the ordinary action should be in the replay batch")
		}
	}
	if n := grid.firstPrepared.Load(); n != 1 {
		t.Fatalf("prepared ordinary action %d times, want once", n)
	}
}

func TestNewSuccessJoinsReplayedSubgraph(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	time.Sleep(30 * time.Millisecond)
	grid := &recoveringGrid{fail: true}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging)}
	var actions []plan.Action
	for _, name := range []string{"first", "second"} {
		actions = append(actions, plan.Action{Label: model.Label{Plugin: "x", Name: name}, Declared: &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{name}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}})
	}
	actions[0].Declared.Kind = &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}
	r.Selection = checkedSelection(t, actions)
	run := func() int {
		t.Helper()
		s, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
		if err != nil {
			t.Fatal(err)
		}
		events := told(make(chan buildv1.Outcome, 2))
		if err := r.Run(t.Context(), s, actions, events); err != nil {
			t.Fatal(err)
		}
		last := r.Staging.last.Load()
		if last == nil {
			t.Fatal("no settled staging record")
		}
		return len(last.batch.Order())
	}
	if n := run(); n != 1 {
		t.Fatalf("first run grouped %d actions", n)
	}
	grid.fail = false
	if n := run(); n != 2 {
		t.Fatalf("after recovery grouped %d actions", n)
	}
	if n := grid.firstPrepared.Load(); n != 1 {
		t.Fatalf("prepared shared fetch %d times across two builds, want once", n)
	}
}

func checkedSelection(t *testing.T, actions []plan.Action) *plan.Selection {
	t.Helper()
	s, err := plan.NewCheckedActions(actions)
	if err != nil {
		t.Fatal(err)
	}
	return s.Selection()
}

func TestChangingTargetsDoesNotInheritHiddenWatchInputs(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".cfg"), 0700); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(root, ".cfg/private")
	if err := os.WriteFile(hidden, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	keeper := new(source.Keeper)
	take := func() *source.Snapshot {
		return sourcetest.Existing(t, keeper, root)
	}
	a := plan.Action{Label: model.Label{Name: "a"}, WorkspaceFiles: []string{".cfg/private"}}
	b := plan.Action{Label: model.Label{Name: "b"}}
	both := []plan.Action{a, b}
	grid := new(failedInstall)
	checked, err := plan.NewCheckedActions(both)
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Answers: &cache.Remembering{Executor: grid}, Staging: new(Staging), Selection: checked.Selection()}
	first := take()
	if _, found, err := first.Read(t.Context(), "", ".cfg/private"); err != nil || !found {
		t.Fatal(found, err)
	}
	_, attempt, err := r.prepare(t.Context(), first, both)
	if err != nil {
		t.Fatal(err)
	}
	warm := attempt.next
	warm.held = first.Holding()
	if warm.held == nil {
		t.Fatal("missing initial evidence")
	}
	r.Staging.last.Store(t.Context(), warm)
	r.Selection = checked.Selection()
	second := take()
	if _, _, err := r.prepare(t.Context(), second, []plan.Action{b}); err != nil {
		t.Fatal(err)
	}
	held := second.Holding()
	if err := os.WriteFile(hidden, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if take().Holds(t.Context(), warm.held) {
		t.Fatal("control missed hidden edit")
	}
	if !take().Holds(t.Context(), held) {
		t.Fatal("unrelated hidden edit invalidated the new target")
	}
}

func TestLateCompletionDoesNotReplaceNewerStaging(t *testing.T) {
	s := sourcetest.Existing(t, new(source.Keeper), t.TempDir())
	actions := []plan.Action{{Label: model.Label{Name: "compile"}}}
	grid := new(failedInstall)
	r := Runner{Answers: &cache.Remembering{Executor: grid}, Staging: new(Staging), Selection: checkedSelection(t, actions)}
	prepare := func(ctx context.Context) Runner {
		run := r
		_, keys, err := run.prepare(ctx, s, actions)
		if err != nil || keys == nil {
			t.Fatal(keys, err)
		}
		run.keys = keys
		return run
	}
	var versions plan.Versions
	old, newer := versions.Next().Bind(t.Context()), versions.Next().Bind(t.Context())
	a, b := prepare(old), prepare(newer)
	b.publishKeys(newer, s, actions)
	if r.Staging.last.Load() != b.keys.next {
		t.Fatal("newer build was not retained")
	}
	a.publishKeys(old, s, actions)
	if r.Staging.last.Load() != b.keys.next {
		t.Fatal("late completion replaced newer staging")
	}
}
