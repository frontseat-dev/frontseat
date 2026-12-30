package plan

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// ReportAtMost is the most a tool's report may hold, a test's runner's
// or what an export's tool reported, and the most an evaluation may say
// of the projects it is asked of: what a plugin is given whole, and never
// cut.
const ReportAtMost = 16 << 20

// NoTests is what a build of tests is refused with where what it was
// pointed at holds no action that runs tests: Bazel ends a `bazel test`
// of no test targets so, with exit code 4 (NO_TESTS_FOUND).
type NoTests struct {
	// Targets are what the build was pointed at; none is the workspace.
	Targets []string
}

func (n *NoTests) Error() string {
	if len(n.Targets) == 0 {
		return "nothing the build was asked for runs tests: no action of it is one its plugin says runs tests"
	}
	return "nothing " + strings.Join(n.Targets, ", ") + " points at runs tests: no action of it is one its plugin says runs tests"
}

// Tests keeps, of what a build was asked, the actions that run tests, as
// the plugin that declared each says (its test flag), whatever they are
// named; and of what it needed, what those need. needed holds all that
// asked needs. Where asked holds no test, it is *NoTests.
func Tests(needed, asked []Action, targets []string) (runs, tests []Action, err error) {
	for _, action := range asked {
		if action.IsTest() {
			tests = append(tests, action)
		}
	}
	if len(tests) == 0 {
		return nil, nil, &NoTests{Targets: targets}
	}
	runs, err = With(needed, tests)
	return runs, tests, err
}

// Untested leaves out, of what a build was asked, the actions that run
// tests, as the plugin that declared each says (its test flag), and asks
// instead for what each of them needs: a build builds what its tests
// would run and runs none of them, as `bazel build` links a test's
// program and runs nothing, and `frontseat test` runs them. A test that
// an action kept reads the result of is no test left out: it is needed,
// and runs. An action that generates source in place is kept, whether
// it was asked or is of a project the build reads (Verifying): nothing
// the build makes reads it, and it holds the checkout to what it
// generates. needed holds all that asked needs.
func Untested(needed, asked []Action) (runs, kept []Action, err error) {
	order := orderBuild(needed, asked)
	return pickActions(needed, order.runs), pickActions(needed, order.kept), order.err
}

// Selection identifies one immutable set of actions and roots in their
// original order. Requests own separate copies of those same actions.
type Selection struct {
	inputs     *DefinitionInputs
	actions    []Action
	once       sync.Once
	order      buildOrder
	rootLabels []string
}

type buildOrder struct {
	needed, asked int
	runs, kept    []int
	err           error
}

// PrepareUntested defers copying the execution payloads and reports roots in request
// order. Only the original selection can supply the positions in this order.
func (s *Selection) PrepareUntested(needed, asked []Action) (func() []Action, []string, error) {
	s.once.Do(func() {
		s.order = orderBuild(needed, asked)
		s.rootLabels = make([]string, len(s.order.kept))
		for i, pos := range s.order.kept {
			s.rootLabels[i] = needed[pos].Label.String()
		}
		s.order.kept = nil
	})
	order := s.order
	if order.err != nil {
		return nil, nil, order.err
	}
	if order.needed != len(needed) || order.asked != len(asked) {
		return nil, nil, fmt.Errorf("build order requires the original %d actions and %d roots", order.needed, order.asked)
	}
	return func() []Action {
		runs := pickActions(needed, order.runs)
		clonePayloads(runs)
		return runs
	}, slices.Clone(s.rootLabels), nil
}

func pickActions(actions []Action, positions []int) []Action {
	if len(positions) == 0 {
		return nil
	}
	out := make([]Action, len(positions))
	for i, pos := range positions {
		out[i] = actions[pos]
	}
	return out
}

func orderBuild(needed, asked []Action) buildOrder {
	graph, err := Dependencies(needed, nil)
	if err != nil {
		return buildOrder{err: err}
	}
	order := buildOrder{needed: len(needed), asked: len(asked)}
	var roots []int
	seen := make([]bool, len(needed))
	var keep func(int)
	keep = func(i int) {
		if seen[i] {
			return
		}
		seen[i] = true
		action := &needed[i]
		if !action.IsTest() {
			order.kept = append(order.kept, i)
			roots = append(roots, i)
			return
		}
		for _, need := range graph.Needs(i) {
			keep(need)
		}
	}
	for i := range asked {
		pos, ok := graph.Position(asked[i].Label)
		if !ok {
			return buildOrder{err: fmt.Errorf("unknown build root %s", asked[i].Label)}
		}
		keep(pos)
	}
	for i := range needed {
		if needed[i].InPlace() && !seen[i] {
			roots = append(roots, i)
		}
	}
	order.runs = graph.Select(roots)
	return order
}
