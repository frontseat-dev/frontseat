package pluginhost

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// Files are given as their excerpt only to what is kept by what its tool
// reads of them: a test that takes a set that excerpts is refused by
// name, and so is a set whose excerpt is no pattern of a source. The
// controls are a build, an evaluation and a test that takes the set's
// files whole.
func TestOnlyAnEvaluationAndABuildAreGivenExcerpts(t *testing.T) {
	t.Parallel()
	analysis := func(excerpted []string, kind func(*pluginv1.Action), inputs ...*pluginv1.Input) *pluginv1.AnalyzeResponse {
		action := &pluginv1.Action{Name: "act", Inputs: inputs, Command: &pluginv1.Command{Arguments: []string{"go", "list"}}, Outputs: []*pluginv1.Output{{Path: "out/x"}}}
		kind(action)
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{{
			Root: "app", Kind: "go-module", Name: "app", Manifest: "app/go.mod",
			InputSets: []*pluginv1.InputSet{
				{Name: "listed", Inputs: []*pluginv1.Input{SourceInput("**/*.go")}, Excerpted: excerpted},
				{Name: "within", Inputs: []*pluginv1.Input{SetInput("listed")}},
			},
			Actions: []*pluginv1.Action{action},
		}}}}}
	}
	test := func(a *pluginv1.Action) {
		a.Outputs = nil
		a.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	}
	build := func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}} }
	excerpts := []string{"**/*.go", "!**/*_test.go"}
	dep := &pluginv1.Input{Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_All{All: &pluginv1.AllRequirements{}}, Into: "deps/{name}", Excerpted: excerpts}}}
	refusedAs(t, "a test given dependency excerpts", CheckAnalysis("go", []string{"app"}, analysis(nil, test, dep)),
		`the action act is given files as their excerpt, which only an evaluation and a build are given`)
	refusedAs(t, "a test", CheckAnalysis("go", []string{"app"}, analysis(excerpts, test, SetInput("listed"))),
		`the action act is given files as their excerpt, which only an evaluation and a build are given`)
	refusedAs(t, "a test of a set within", CheckAnalysis("go", []string{"app"}, analysis(excerpts, test, SetInput("within"))),
		`the action act is given files as their excerpt, which only an evaluation and a build are given`)
	refusedAs(t, "a test given the whole repository's excerpts", CheckAnalysis("go", []string{"app"}, analysis(nil, test,
		&pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Excerpted: excerpts}}})),
		`the action act is given files as their excerpt, which only an evaluation and a build are given`)
	refusedAs(t, "an excerpt above the project", CheckAnalysis("go", []string{"app"}, analysis([]string{"../**/*.go"}, build, SetInput("listed"))),
		`the input set listed, of what it excerpts,`)
	placeholder := func(pattern string, kind func(*pluginv1.Action)) *pluginv1.AnalyzeResponse {
		response := analysis(nil, kind, SetInput("within"))
		response.Analyses[0].Projects[0].InputSets[0].Placeholders = []string{pattern}
		return response
	}
	refusedAs(t, "a placeholder outside the project", CheckAnalysis("go", []string{"app"}, placeholder("../**", build)), "of its placeholders")
	refusedAs(t, "a test using placeholders", CheckAnalysis("go", []string{"app"}, placeholder("**", test)), "only an evaluation and a build")
	for name, response := range map[string]*pluginv1.AnalyzeResponse{
		"a build using placeholders": placeholder("**", build),
		"a build":                    analysis(excerpts, build, SetInput("listed")),
		"a build given the whole repository's excerpts": analysis(nil, build, &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Excerpted: excerpts}}}),
		"a build given dependency excerpts":             analysis(nil, build, dep),
		"a test given the files whole":                  analysis(nil, test, SetInput("listed")),
	} {
		if err := CheckAnalysis("go", []string{"app"}, response); err != nil {
			t.Errorf("the control, %s, was refused: %v", name, err)
		}
	}
}

// A file is given as its excerpt only where every selection of the
// action that takes it excerpts it: what a source pattern beside the set
// names is given whole, and so is what the set takes beyond what it
// excerpts. The control is what only the set takes, as far as it
// excerpts, which is given as its excerpt.
func TestAFileIsExcerptedOnlyWhereEverySelectionThatTakesItExcerptsIt(t *testing.T) {
	t.Parallel()
	sets := map[string]*pluginv1.InputSet{
		"listed": {Name: "listed", Inputs: []*pluginv1.Input{SourceInput("**/*.go"), SourceInput("go.mod")}, Excerpted: []string{"**/*.go", "!**/*_test.go"}},
		"whole":  {Name: "whole", Inputs: []*pluginv1.Input{SourceInput("**/*.go")}},
	}
	raw := map[string][]*pluginv1.Input{}
	for name, set := range sets {
		raw[name] = set.GetInputs()
	}
	takings, err := Takings([]*pluginv1.Input{SetInput("listed"), SourceInput("embedded.go")}, sets, raw)
	if err != nil {
		t.Fatal(err)
	}
	group := pattern.Group{Directory: "app", Patterns: []string{"**/*.go", "go.mod", "embedded.go"}, Takings: takings}
	for file, want := range map[string]bool{
		"app/a.go":        true,
		"app/b/b.go":      true,
		"app/a_test.go":   false,
		"app/go.mod":      false,
		"app/embedded.go": false,
	} {
		if got := pattern.ContentOf([]pattern.Group{group}, file) == pattern.Excerpt; got != want {
			t.Errorf("%s is given as its excerpt: %v; want %v", file, got, want)
		}
	}
	// Another group that takes it whole: it is given whole.
	other := pattern.Group{Directory: "", Patterns: []string{"**"}}
	if pattern.ContentOf([]pattern.Group{group, other}, "app/a.go") == pattern.Excerpt {
		t.Error("a file a whole repository takes whole was given as its excerpt")
	}
	// A set that takes the same files whole beside: whole.
	if takings, err = Takings([]*pluginv1.Input{SetInput("listed"), SetInput("whole")}, sets, raw); err != nil {
		t.Fatal(err)
	}
	group.Takings = takings
	if pattern.ContentOf([]pattern.Group{group}, "app/a.go") == pattern.Excerpt {
		t.Error("a file another set takes whole was given as its excerpt")
	}
	// Nothing excerpts: no takings at all.
	if takings, err = Takings([]*pluginv1.Input{SetInput("whole")}, sets, raw); err != nil || takings != nil {
		t.Errorf("an action that takes nothing as an excerpt has takings %v, %v", takings, err)
	}
}
