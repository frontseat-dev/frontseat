package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// Tests are chosen by what their plugins say of them, never by their
// names: an action that runs tests and is named "check" is one, and one
// named "test" that its plugin does not say runs tests is not. What a
// test needs is kept, and nothing else. A selection that holds no test
// is refused as NoTests, as Bazel ends a `bazel test` of no tests with
// exit code 4; the control is the same workspace pointed at a project
// with a test.
func TestTestsAreWhatPluginsSayRunTestsAndWhatTheyNeed(t *testing.T) {
	compile := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "compile"}, Declared: &pluginv1.Action{Name: "compile"}}
	tested := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "check"}, Declared: &pluginv1.Action{Name: "check", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}, Needs: []model.Label{compile.Label}}
	lint := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "lint"}, Declared: &pluginv1.Action{Name: "lint"}}
	named := Action{Label: model.Label{Path: "docs", Plugin: "mk", Name: "test"}, Declared: &pluginv1.Action{Name: "test"}}
	needed := []Action{compile, tested, lint, named}

	runs, asked, err := Tests(needed, []Action{tested, lint, named}, []string{"app", "docs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Label != tested.Label {
		t.Errorf("asked %v, want the action that runs tests alone", asked)
	}
	if len(runs) != 2 || runs[0].Label != compile.Label || runs[1].Label != tested.Label {
		t.Errorf("runs %v, want the test after what it needs", runs)
	}

	_, _, err = Tests([]Action{lint, named}, []Action{lint, named}, []string{"docs"})
	var none *NoTests
	if !errors.As(err, &none) || !strings.Contains(err.Error(), "nothing docs points at runs tests") {
		t.Errorf("a selection of no tests: %v", err)
	}
	_, _, err = Tests(nil, nil, nil)
	if !errors.As(err, &none) || !strings.Contains(err.Error(), "nothing the build was asked for runs tests") {
		t.Errorf("a workspace of no tests: %v", err)
	}
}

// A build runs no test: it leaves out the actions their plugins say run
// tests, whatever they are named, and builds what each needs, as `bazel
// build` links a test's program and runs nothing. The control: a test
// that an action the build keeps reads the result of is needed, and runs.
func TestABuildRunsNoTestAndBuildsWhatEachNeeds(t *testing.T) {
	compile := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "compile-tests"}, Declared: &pluginv1.Action{Name: "compile-tests"}}
	tested := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "check"}, Declared: &pluginv1.Action{Name: "check", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}, Needs: []model.Label{compile.Label}}
	lint := Action{Label: model.Label{Path: "app", Plugin: "go", Name: "lint"}, Declared: &pluginv1.Action{Name: "lint"}}
	named := Action{Label: model.Label{Path: "docs", Plugin: "mk", Name: "test"}, Declared: &pluginv1.Action{Name: "test"}}

	runs, kept := Untested([]Action{compile, tested, lint, named}, []Action{tested, lint, named})
	if labels(kept) != "//app:go.compile-tests //app:go.lint //docs:mk.test" {
		t.Errorf("kept %s, want what is no test and what the test needs", labels(kept))
	}
	if strings.Contains(labels(runs), tested.Label.String()) || !strings.Contains(labels(runs), compile.Label.String()) {
		t.Errorf("runs %s, want what the test needs and not the test", labels(runs))
	}

	report := Action{Label: model.Label{Path: "app", Plugin: "cover", Name: "report"}, Declared: &pluginv1.Action{Name: "report"}, Needs: []model.Label{tested.Label}}
	runs, _ = Untested([]Action{compile, tested, report}, []Action{tested, report})
	if !strings.Contains(labels(runs), tested.Label.String()) {
		t.Errorf("runs %s, want the test an action kept reads", labels(runs))
	}
}

// labels are the actions' labels, in their order, as one line.
func labels(actions []Action) string {
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		out = append(out, action.Label.String())
	}
	return strings.Join(out, " ")
}

// A build keeps what generates source in place that it was asked for,
// and holds with it what generates in place of each project it reads:
// one its actions are of, of whichever plugin, one an action of it is
// handed the files of, and one nested in what it selects of its own
// project, and what each needs. The controls: one of a project it reads
// nothing of, and one nested where its selection leaves it out, are not
// run, a test runs none, and a run told only what to keep (--only) adds
// none.
func TestABuildHoldsWhatGeneratesInPlaceOfEachProjectItReads(t *testing.T) {
	inPlace := func(path string, needs ...model.Label) Action {
		return Action{Label: model.Label{Path: path, Plugin: "go", Name: "generate"}, ProjectRoot: path, Needs: needs,
			Declared: &pluginv1.Action{Name: "generate", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Changes: &pluginv1.Changes{Patterns: []string{"**"}}}}
	}
	fetch := Action{Label: model.Label{Path: "b", Plugin: "go", Name: "fetch"}, ProjectRoot: "b", Declared: &pluginv1.Action{Name: "fetch"}}
	compile := Action{Label: model.Label{Path: "a", Plugin: "go", Name: "compile"}, ProjectRoot: "a", Declared: &pluginv1.Action{Name: "compile"}, Handed: []Handed{{Root: "b"}},
		Sources: []pattern.Group{{Directory: "a", Patterns: []string{"**/*.go", "!nested/**"}}}}
	named := Action{Label: model.Label{Path: "d", Plugin: "custom", Name: "compile"}, ProjectRoot: "d", Declared: &pluginv1.Action{Name: "compile"},
		Sources: []pattern.Group{{Directory: ".", Patterns: []string{"e/version.go", "f/*.go"}}, {Directory: ".", Patterns: []string{"**", "!.git/**"}}, {Directory: ".", Patterns: []string{"g/*.go", "!g/**"}}}}
	own, read, other := inPlace("a"), inPlace("b", fetch.Label), inPlace("c")
	own.Label.Plugin = "buf"
	within, left := inPlace("a/protocol"), inPlace("a/nested")
	within.Label.Plugin, left.Label.Plugin = "buf", "buf"
	actions := []Action{fetch, compile, own, read, other, within, left}

	runs, asked, err := Of(actions, nil, []string{"//a:go.compile"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	built, kept := Untested(runs, asked)
	var labels []string
	for _, action := range built {
		labels = append(labels, action.Label.String())
	}
	if want := []string{"//a:go.compile", "//a:buf.generate", "//b:go.fetch", "//b:go.generate", "//a/protocol:buf.generate"}; !slices.Equal(labels, want) {
		t.Errorf("a build of a's compile runs %v; want %v", labels, want)
	}
	if len(kept) != 1 || kept[0].Label != compile.Label {
		t.Errorf("a build of a's compile was asked %v; want the compile alone", kept)
	}
	// An entity's own action that names a file of another project from
	// the repository's root, or a pattern of its directory, reads it, and
	// its whole-repository pattern, and a pattern it leaves out after,
	// read no other's.
	everything := append(slices.Clone(actions), named, inPlace("e"), inPlace("f"), inPlace("g"))
	namedRuns, _, err := Of(everything, nil, []string{"//d:custom.compile"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var namedLabels []string
	for _, action := range namedRuns {
		namedLabels = append(namedLabels, action.Label.String())
	}
	if want := []string{"//d:custom.compile", "//e:go.generate", "//f:go.generate"}; !slices.Equal(namedLabels, want) {
		t.Errorf("a build of an action that names e/version.go and f/*.go runs %v; want %v", namedLabels, want)
	}
	if tested, _, err := Tests(runs, asked, nil); err == nil {
		t.Errorf("a test of no test ran %v", tested)
	}
	only, onlyAsked, err := Of(actions, nil, []string{"//a:go.compile"}, []string{"compile"})
	if err != nil {
		t.Fatal(err)
	}
	if built, _ := Untested(only, onlyAsked); len(built) != 1 {
		t.Errorf("a build of a's compile told --only compile runs %v; want the compile alone", built)
	}
}
