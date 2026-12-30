package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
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

	runs, kept, selectionErr := Untested([]Action{compile, tested, lint, named}, []Action{tested, lint, named})
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	if labels(kept) != "//app:go.compile-tests //app:go.lint //docs:mk.test" {
		t.Errorf("kept %s, want what is no test and what the test needs", labels(kept))
	}
	if strings.Contains(labels(runs), tested.Label.String()) || !strings.Contains(labels(runs), compile.Label.String()) {
		t.Errorf("runs %s, want what the test needs and not the test", labels(runs))
	}

	report := Action{Label: model.Label{Path: "app", Plugin: "cover", Name: "report"}, Declared: &pluginv1.Action{Name: "report"}, Needs: []model.Label{tested.Label}}
	runs, _, selectionErr = Untested([]Action{compile, tested, report}, []Action{tested, report})
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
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
// and holds with it, once its selection is filtered, what generates in
// place that a project it runs reads (ReadBy), and what each needs. The
// controls: one that a project it runs does not read is not run, and the
// test filter and --only, which Verifying is not asked after, keep none.
func TestABuildHoldsWhatGeneratesInPlaceOfEachProjectItReads(t *testing.T) {
	inPlace := func(path string, readBy []string, needs ...model.Label) Action {
		action := Action{Label: model.Label{Path: path, Plugin: "go", Name: "generate"}, ProjectRoot: path, Needs: needs,
			Declared: &pluginv1.Action{Name: "generate", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Changes: &pluginv1.Changes{Patterns: []string{"**"}}}}
		for _, root := range readBy {
			action.ReadBy = append(action.ReadBy, model.NewProjectRef("", root, ""))
		}
		return action
	}
	fetch := Action{Label: model.Label{Path: "b", Plugin: "go", Name: "fetch"}, ProjectRoot: "b", Declared: &pluginv1.Action{Name: "fetch"}}
	compile := Action{Label: model.Label{Path: "a", Plugin: "go", Name: "compile"}, ProjectRoot: "a", Declared: &pluginv1.Action{Name: "compile"}}
	own, read, other := inPlace("a", []string{"a"}), inPlace("b", []string{"b", "a"}, fetch.Label), inPlace("c", []string{"c"})
	own.Label.Plugin = "buf"
	actions := []Action{fetch, compile, own, read, other}

	runs, asked, err := Of(actions, nil, []string{"//a:go.compile"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Errorf("the selection of a's compile holds %v; want the compile alone, before it is filtered", runs)
	}
	built, kept, selectionErr := Untested(runs, asked)
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	built, selectionErr = Verifying(actions, built)
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	var labels []string
	for _, action := range built {
		labels = append(labels, action.Label.String())
	}
	if want := []string{"//a:go.compile", "//a:buf.generate", "//b:go.fetch", "//b:go.generate"}; !slices.Equal(labels, want) {
		t.Errorf("a build of a's compile runs %v; want %v", labels, want)
	}
	if len(kept) != 1 || kept[0].Label != compile.Label {
		t.Errorf("a build of a's compile was asked %v; want the compile alone", kept)
	}
}

func TestBuildOrderReportsRootsInRequestOrder(t *testing.T) {
	action := func(name string) Action {
		return Action{Label: model.Label{Name: name}, Declared: &pluginv1.Action{Name: name}}
	}
	a, b, test := action("a"), action("b"), action("test")
	test.Declared.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	test.Needs = []model.Label{a.Label}
	b.Needs = []model.Label{a.Label}
	needed, asked := []Action{test, b, a}, []Action{b, test}
	s := new(Selection)
	for range 2 {
		clone, kept, err := s.PrepareUntested(needed, asked)
		if err != nil {
			t.Fatal(err)
		}
		runs := clone()
		if len(runs) != 2 || len(kept) != 2 ||
			runs[0].Label != a.Label || runs[1].Label != b.Label ||
			kept[0] != b.Label.String() || kept[1] != a.Label.String() || runs[0].Declared == a.Declared {
			t.Fatalf("runs %v, roots %v, error %v", labels(runs), kept, err)
		}
		if _, _, err := s.PrepareUntested(runs, asked); err == nil {
			t.Fatal("applied the original order to the filtered result")
		}
	}
}

func TestRetainedBuildOrderUsesThisRequestsActions(t *testing.T) {
	compile := Action{Label: model.Label{Name: "compile"}, Declared: &pluginv1.Action{Name: "compile"}}
	test := Action{Label: model.Label{Name: "test"}, Declared: &pluginv1.Action{Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}, Needs: []model.Label{compile.Label}}
	report := Action{Label: model.Label{Name: "report"}, Needs: []model.Label{test.Label}}
	needed := []Action{report, test, compile}
	selection := new(Selection)
	clone, _, selectionErr := selection.PrepareUntested(needed, needed[1:2])
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	first := clone()
	if len(first) != 1 || first[0].Label != compile.Label {
		t.Fatal(labels(first))
	}
	next := CloneActions(needed)
	first[0].Declared.Name = "changed by first request"
	first[0].Label.Name = "changed"
	clone, kept, selectionErr := selection.PrepareUntested(next, next[1:2])
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	runs := clone()
	if len(runs) != 1 || len(kept) != 1 || runs[0].Declared == next[2].Declared || kept[0] != next[2].Label.String() || runs[0].Declared.Name != "compile" || runs[0].Label.Name != "compile" {
		t.Fatal("retained actions escaped their request")
	}
	clone, _, selectionErr = new(Selection).PrepareUntested(next, next[:1])
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	other := clone()
	if labels(other) != labels([]Action{next[2], next[1], next[0]}) {
		t.Fatal(labels(other))
	}
}
