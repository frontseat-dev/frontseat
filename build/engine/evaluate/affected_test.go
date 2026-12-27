package evaluate

import (
	"context"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
)

type inputEdit struct {
	Source
	repo, file string
}

func (e inputEdit) InputChanges(context.Context, any) (map[string][]string, bool) {
	return map[string][]string{e.repo: {e.file}}, true
}

func (e inputEdit) Read(_ context.Context, repo, file string) ([]byte, bool, error) {
	if file != "mise.lock" || repo != "app" {
		return nil, false, nil
	}
	return []byte("[[tools.node]]\naube = {path='locks/node', digest='abc'}\n"), true, nil
}

func TestEvaluationChangesFollowProducerInputs(t *testing.T) {
	makeAction := func(name string) plan.Action {
		return plan.Action{
			Label: model.Label{Name: name}, Repository: "app",
			Sources: []pattern.Group{{Directory: name, Patterns: []string{"**"}}},
		}
	}
	first, second, a, b := makeAction("first"), makeAction("second"), makeAction("a"), makeAction("b")
	first.Handed = []plan.Handed{{Repository: "other", Root: "lib", Patterns: []string{"**"}}}
	second.Needs = []model.Label{first.Label}
	a.Needs = []model.Label{second.Label}
	b.WorkspaceFiles = []string{"root.cfg"}
	k := keptPlanning{held: true, needed: []plan.Action{first, second}, ran: []plan.Action{a, b}}
	for _, tc := range []struct {
		repo, file string
		want       []string
	}{
		{"app", "first/code", []string{"a"}},
		{"other", "lib/code", []string{"a"}},
		{"app", "lib/code", nil},
		{"app", "root.cfg", []string{"b"}},
		{"app", "a/package.json", []string{"a"}},
		{"app", "locks/node/package.json", []string{"a", "b"}},
		{"app", "mise.toml", []string{"a", "b"}},
	} {
		again := k.affected(t.Context(), inputEdit{repo: tc.repo, file: tc.file}).again
		var got []string
		for _, a := range again {
			got = append(got, a.Label.Name)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s/%s: got %v want %v", tc.repo, tc.file, got, tc.want)
		}
	}
}

func TestEditedEvaluationReachesConsumersOnceInOriginalOrder(t *testing.T) {
	first := plan.Action{Label: model.Label{Name: "first"}, WorkspaceFiles: []string{"config"}}
	left := plan.Action{Label: model.Label{Name: "left"}, Needs: []model.Label{first.Label}}
	right := plan.Action{Label: model.Label{Name: "right"}, Needs: []model.Label{first.Label}}
	last := plan.Action{Label: model.Label{Name: "last"}, Needs: []model.Label{left.Label, right.Label}}
	other := plan.Action{Label: model.Label{Name: "other"}}
	k := keptPlanning{held: true, ran: []plan.Action{first, other, last}, needed: []plan.Action{left, right}}
	again := k.affected(t.Context(), inputEdit{file: "config"}).again
	if len(again) != 2 || again[0].Label != first.Label || again[1].Label != last.Label {
		t.Fatalf("wrong evaluation order or count: %v", again)
	}
}

func TestIncompleteEvaluationDependenciesRequireFullValidation(t *testing.T) {
	producer := model.Label{Name: "producer"}
	root := plan.Action{Label: model.Label{Name: "evaluate"}, Needs: []model.Label{producer}}
	k := keptPlanning{held: true, ran: []plan.Action{root}}
	if change := k.affected(t.Context(), inputEdit{file: "other"}); !change.full || len(change.again) != 1 {
		t.Fatal("incomplete graph treated as proof that the evaluation was unaffected")
	}
	k = keptPlanning{held: true, ran: []plan.Action{root}, needed: []plan.Action{{Label: producer}}}
	if change := k.affected(t.Context(), inputEdit{file: "other"}); change.full || len(change.again) != 0 {
		t.Fatal("unrelated edit reached a complete graph")
	}
}
