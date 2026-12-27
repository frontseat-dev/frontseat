package run

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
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
				before.next.keys[0].environment = new(tools.EnvironmentID)
				r.Staging.last.Store(before.next)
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

func TestChangedProducerExcludesItsConsumersTools(t *testing.T) {
	producer := plan.Action{Label: model.Label{Name: "build"}, WorkspaceFiles: []string{"main.go"}}
	consumer := plan.Action{Label: model.Label{Name: "package"}, Needs: []model.Label{producer.Label}}
	independent := plan.Action{Label: model.Label{Name: "other"}}
	actions := []plan.Action{producer, consumer, independent}
	graph, err := schedule.Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := stagedPlan{graph: graph, keys: make([]stagedKey, len(actions))}
	for i := range p.keys {
		p.keys[i].environment = new(tools.EnvironmentID)
	}
	p.batch.order = []int{0, 1, 2}
	p.batch.environments = []int{0, 1, 2}
	whole, all := p.unaffected(nil)
	if len(whole) != 3 || len(all) != 3 {
		t.Fatal(whole, all)
	}
	order, envs := p.unaffected(plan.IndexInputs(actions).Readers(actions, plan.Changes{"": {"main.go"}}))
	if len(order) != 1 || order[0] != 2 || len(envs) != 1 || envs[0] != 2 {
		t.Fatal(order, envs)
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
		if last == nil || len(last.batch.order) != 1 || last.batch.order[0] != 0 {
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
		return len(last.batch.order)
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
		return takeRunSnapshot(t, keeper, root)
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
	r.Staging.last.Store(warm)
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
