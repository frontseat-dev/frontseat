package evaluate

import (
	"fmt"
	"math/rand/v2"
	"path"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// shadowedPairwise is what an action given the whole repository was
// shadowed by before what the actions leave was read once into an index
// (placesLeft): each other action of the repository looked through for
// each such action, and each place it leaves asked whether the action's
// own groups reach it. It stays as the oracle the index is held to.
func shadowedPairwise(action plan.Action, own []pattern.Group, guarded []string, groups ...[]plan.Action) []plan.Shadow {
	if len(own) == 0 {
		return nil
	}
	reaches := func(place string) bool {
		for _, group := range own {
			if within, beneath := holds(path.Clean(group.Directory), place); beneath && (within == "" || !pattern.Excludes(group.Patterns, within)) {
				return true
			}
			if _, beneath := holds(place, path.Clean(group.Directory)); beneath {
				return true
			}
		}
		return false
	}
	var out []plan.Shadow
	for _, actions := range groups {
		for _, other := range actions {
			if other.Repository != action.Repository || other.Label == action.Label {
				continue
			}
			for _, place := range leftBy(nil, other) {
				if place = path.Clean(place); !slices.Contains(guarded, place) && reaches(place) {
					out = append(out, plan.Shadow{Place: place, By: other.Label})
				}
			}
		}
	}
	return out
}

// What an action given the whole repository is shadowed by is the same,
// read of the index made once of what every action leaves, as looking
// through every other action for it: the same places, by the same
// actions, in the same order, each as often, of workspaces made at
// random of repositories, projects nested in one another, places that
// clean to one another, are named like a directory's neighbours ("a-b"
// beside "a/b"), are the top or are in a home, groups at the top, at a
// place, above one and beside one, patterns that leave places out, and
// places guarded. The control is a workspace in which something is
// shadowed at all, which the oracle says of most of them.
func TestShadowingReadOfAnIndexIsShadowingReadPairByPair(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	roots := []string{".", "a", "a/b", "a-b", "a.b", "c", "c/d/e"}
	leaves := []string{"out", "out/", "out/x", "out/./y", "b", "b/c", "~/cache", ".", "x/../z", "d/e", "-b", "gen/**"}
	directories := []string{"", ".", "a", "a/b", "a-b", "c/d", "c/d/e/out", "z", "a/b/out"}
	patterns := [][]string{{"**"}, {"*.go"}, {"**", "!out/**"}, {"b/**"}, {"out"}, {"!**"}, {"**/*.txt", "!x/**"}, {"e/out/**"}}
	pick := func(from []string) string { return from[random.IntN(len(from))] }
	shadowedAny := 0
	for round := range 400 {
		var actions, evaluations []plan.Action
		for i := range 2 + random.IntN(10) {
			declared := &pluginv1.Action{Name: fmt.Sprintf("a%d", i)}
			for range random.IntN(5) {
				declared.Outputs = append(declared.Outputs, &pluginv1.Output{Path: pick(leaves)})
			}
			if random.IntN(4) == 0 {
				declared.Exports = []*pluginv1.Export{{Name: "dist", Contents: &pluginv1.Export_Path{Path: pick(leaves)}}}
			}
			repository := pick([]string{"one", "two"})
			root := pick(roots)
			action := plan.Action{Repository: repository, ProjectRoot: root, Label: model.Label{Path: root, Plugin: "p", Name: fmt.Sprintf("a%d", i%7)}, Declared: declared}
			if random.IntN(3) == 0 {
				evaluations = append(evaluations, action)
			} else {
				actions = append(actions, action)
			}
		}
		left := placesLeftOf(actions, evaluations)
		for _, action := range slices.Concat(actions, evaluations) {
			var own []pattern.Group
			for range random.IntN(4) {
				own = append(own, pattern.Group{Directory: pick(directories), Patterns: patterns[random.IntN(len(patterns))]})
			}
			var guarded []string
			for range random.IntN(3) {
				guarded = append(guarded, path.Join(pick(roots), pick(leaves)))
			}
			want := shadowedPairwise(action, own, guarded, actions, evaluations)
			got := left.shadowed(action, own, guarded)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d, %s with own %v and guarded %v: the index shadows it by\n%v\nand pair by pair by\n%v", round, action.Label, own, guarded, got, want)
			}
			if len(want) > 0 {
				shadowedAny++
			}
		}
	}
	if shadowedAny < 100 {
		t.Fatalf("only %d actions were shadowed by anything: the workspaces made shadow too little to hold the index to", shadowedAny)
	}
}

// manyPlaces is a repository of so many projects, each with an action
// that leaves so many files, as a Go module's gathering of what it is
// built with does, and an evaluation given the whole repository and its
// project's manifest by its own pattern; and what each is given of its
// own (own).
func manyPlaces(projects, outputs int) (actions, evaluations []plan.Action, own [][]pattern.Group) {
	for i := range projects {
		root := fmt.Sprintf("p%02d", i)
		declared := &pluginv1.Action{Name: "gather"}
		for n := range outputs {
			declared.Outputs = append(declared.Outputs, &pluginv1.Output{Path: fmt.Sprintf("out/many/%s-%d", root, n)})
		}
		actions = append(actions, plan.Action{Repository: "one", ProjectRoot: root, Label: model.Label{Path: root, Plugin: "p", Name: "gather"}, Declared: declared})
		evaluations = append(evaluations, plan.Action{Repository: "one", ProjectRoot: root, Label: model.Label{Path: root, Plugin: "p", Name: "evaluate"}, Declared: &pluginv1.Action{Name: "evaluate"}})
		own = append(own, []pattern.Group{{Directory: root, Patterns: []string{"evaluating.txt", "**/*.go"}}})
	}
	return actions, evaluations, own
}

// BenchmarkShadowingAWorkspaceOfManyPlaces is what planning a workspace
// of 24 projects, each leaving 4,000 files, costs for what each of its
// evaluations given the whole repository is shadowed by: what every
// action leaves read once, and each evaluation shadowed of it.
func BenchmarkShadowingAWorkspaceOfManyPlaces(b *testing.B) {
	actions, evaluations, own := manyPlaces(24, 4000)
	for b.Loop() {
		left := placesLeftOf(actions, evaluations)
		for i, evaluation := range evaluations {
			if shadows := left.shadowed(evaluation, own[i], nil); len(shadows) != 4000 {
				b.Fatalf("%s is shadowed at %d places, want the 4000 its project's gathering leaves", evaluation.Label, len(shadows))
			}
		}
	}
}

// What shadowing a workspace of many places may cost. Measured
// 2026-12-19 on an Apple M4 Max, five runs of `go test -run
// '^TestBudgetOfShadowingAWorkspaceOfManyPlaces$' -v
// ./build/engine/engine/evaluate/`: 48.2 to 63.4 ms and 387,199 to
// 387,200 allocations, the median 48.6 ms. The time allowed is ten times
// that, the allocations a tenth more. Each evaluation looking through
// every other action, each action's places computed again for it and
// their duplicates found by a search, as before, took 4.59 s and
// 2,512,527 allocations of the same workspace (one run of the same
// benchmark over shadowed at bca37ae2).
func TestBudgetOfShadowingAWorkspaceOfManyPlaces(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 490 * time.Millisecond, Allocs: 426_000}, BenchmarkShadowingAWorkspaceOfManyPlaces)
}
