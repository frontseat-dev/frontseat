package plan

import "strings"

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
	return With(needed, tests), tests, nil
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
func Untested(needed, asked []Action) (runs, kept []Action) {
	byLabel := make(map[string]Action, len(needed))
	for _, action := range needed {
		byLabel[action.Label.String()] = action
	}
	seen := map[string]bool{}
	var keep func(action Action)
	keep = func(action Action) {
		label := action.Label.String()
		if seen[label] {
			return
		}
		seen[label] = true
		if !action.IsTest() {
			kept = append(kept, action)
			return
		}
		for _, need := range action.Needs {
			keep(byLabel[need.String()])
		}
	}
	for _, action := range asked {
		keep(action)
	}
	held := kept
	for _, action := range needed {
		if action.InPlace() && !seen[action.Label.String()] {
			held = append(held, action)
		}
	}
	return With(needed, held), kept
}
