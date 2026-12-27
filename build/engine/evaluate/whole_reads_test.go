package evaluate

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// What an action given the whole repository says it reads of it
// (WholeRepository.reads) is held as its own source: refused at a place
// another action leaves (Shadowed), and in a generated region not bound
// into it (Unexcluded, which stage reads with the regions). An
// evaluation given the whole repository is held so too, at a place an
// action Analyze declared leaves. The controls: a place it does not
// read, and an action that says it reads nothing beside its project,
// are held to nothing there.
func TestWhatAnActionSaysItReadsOfTheWholeRepositoryIsHeldAsItsOwnSource(t *testing.T) {
	whole := func(reads ...string) *pluginv1.Input {
		return &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Reads: reads}}}
	}
	stamp := plan.Action{Label: model.Label{Path: "shared", Plugin: "custom", Name: "stamp"}, ProjectRoot: "shared",
		Declared: &pluginv1.Action{Name: "stamp", Outputs: []*pluginv1.Output{{Path: "made/stamp.txt"}}}}
	other := plan.Action{Label: model.Label{Path: "other", Plugin: "custom", Name: "stamp"}, ProjectRoot: "other",
		Declared: &pluginv1.Action{Name: "stamp", Outputs: []*pluginv1.Output{{Path: "made/stamp.txt"}}}}
	image := plan.Action{Label: model.Label{Path: "app", Plugin: "gib", Name: "package"}, ProjectRoot: "app",
		Declared: &pluginv1.Action{Name: "package", Inputs: []*pluginv1.Input{whole("shared/made", "shared/made/**")}}}
	evaluation := plan.Action{Label: model.Label{Path: "app", Plugin: "go", Name: "evaluate"}, ProjectRoot: "app",
		Declared: &pluginv1.Action{Name: "evaluate", Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{}}, Inputs: []*pluginv1.Input{whole("shared/**")}}}
	unsaid := plan.Action{Label: model.Label{Path: "lib", Plugin: "gib", Name: "package"}, ProjectRoot: "lib",
		Declared: &pluginv1.Action{Name: "package", Inputs: []*pluginv1.Input{whole()}}}
	// An evaluation whose own source selects where an action leaves is
	// given nothing of the checkout there by it either.
	sourced := plan.Action{Label: model.Label{Path: "shared", Plugin: "go", Name: "evaluate"}, ProjectRoot: "shared",
		Sources:  []pattern.Group{{Directory: "shared", Patterns: []string{"**"}}},
		Declared: &pluginv1.Action{Name: "evaluate", Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{}}, Inputs: []*pluginv1.Input{whole()}}}
	image.Declared.Inputs[0].GetRepository().OnlyReads = true
	out := Evaluation{Actions: []plan.Action{stamp, other, image, unsaid}, Evaluations: []plan.Action{evaluation, sourced}}
	givenWhole("", &out)
	leftOut("", &out, out.planningState().wholes[""])

	reads := pattern.Group{Directory: ".", Patterns: []string{"shared/made", "shared/made/**"}}
	held := out.Actions[2]
	if !given(held, "shared/made/config.yaml") || given(held, "shared/unrelated") || given(held, "shared/made/stamp.txt") || !given(out.Actions[3], "shared/unrelated") {
		t.Errorf("unexpected repository selection: %v", held.Sources)
	}
	if !slices.ContainsFunc(held.Unexcluded, func(group pattern.Group) bool {
		return group.Directory == reads.Directory && slices.Equal(group.Patterns, reads.Patterns)
	}) {
		t.Errorf("the image holds as its own source %v, without what it reads of the repository", held.Unexcluded)
	}
	if want := []plan.Shadow{{Place: "shared/made/stamp.txt", By: stamp.Label}}; !slices.Equal(held.Shadowed, want) {
		t.Errorf("the image is held at %v, want %v", held.Shadowed, want)
	}
	if want := []plan.Shadow{{Place: "shared/made/stamp.txt", By: stamp.Label}}; !slices.Equal(out.Evaluations[0].Shadowed, want) {
		t.Errorf("the evaluation is held at %v, want %v", out.Evaluations[0].Shadowed, want)
	}
	own := out.Evaluations[1].Sources[0]
	if pattern.Within(own.Directory, "shared/made/stamp.txt", own.Patterns) || !pattern.Within(own.Directory, "shared/main.go", own.Patterns) {
		t.Errorf("the evaluation's own source selects %v, want all of its project but where the stamp leaves", own.Patterns)
	}
	if len(out.Evaluations[1].Unexcluded) == 0 || !pattern.Within("shared", "shared/made/stamp.txt", out.Evaluations[1].Unexcluded[0].Patterns) {
		t.Errorf("the evaluation is held to its own source as %v, want it as it declared it", out.Evaluations[1].Unexcluded)
	}
	if len(out.Actions[3].Unexcluded) != 0 || len(out.Actions[3].Shadowed) != 0 {
		t.Errorf("the control: an image that says it reads nothing beside its project is held to %v at %v", out.Actions[3].Unexcluded, out.Actions[3].Shadowed)
	}
}

func TestPlanCanBeFirstToRequestTheWholeRepository(t *testing.T) {
	app := dotnet("app", "App", true)
	app.Actions[1].Inputs[0] = pluginhost.SourceInput("*.csproj")
	out, fake, _ := evaluated(t, compiles, app)
	if given(out.Evaluations[0], "shared/Extra.cs") {
		t.Fatal("discovery received source outside its manifest selection")
	}
	if _, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("model")}); err != nil {
		t.Fatal(err)
	}
	for _, action := range out.Actions {
		if action.Label == label("app", "compile") {
			if !given(action, "shared/Extra.cs") || given(action, "app/bin/App.dll") || given(action, ".frontseat/home/private") {
				t.Fatalf("planned compile inputs %v", action.Sources)
			}
			return
		}
	}
	t.Fatal("missing compile action")
}

func TestRestrictedRepositoryDoesNotExpandGeneratedInputs(t *testing.T) {
	one := plan.GeneratedSource{Producer: label("one", "generate"), Directory: "one/gen"}
	two := plan.GeneratedSource{Producer: label("two", "generate"), Directory: "two/gen"}
	evaluation := func(narrow bool) plan.Action {
		input := &pluginv1.WholeRepository{Reads: []string{"shared/config.yaml"}, OnlyReads: narrow}
		return plan.Action{ProjectRoot: "app", Declared: &pluginv1.Action{Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: input}}}},
			Artifacts: []plan.ArtifactInput{{Source: one, Into: "..", Within: one.Directory, Patterns: []string{"*.go"}}}}
	}
	out := Evaluation{Actions: []plan.Action{{Label: one.Producer, Declared: &pluginv1.Action{}}, {Label: two.Producer, Declared: &pluginv1.Action{}}},
		Generated: []plan.GeneratedSource{one, two}, Evaluations: []plan.Action{evaluation(true), evaluation(false)}}
	if err := wholeGenerated(&out); err != nil {
		t.Fatal(err)
	}
	if got := out.Evaluations[1].Artifacts; len(got) != 2 || !wholly(got[0]) || !wholly(got[1]) {
		t.Fatalf("whole repository did not receive both regions: %v", got)
	}
	if got := out.Evaluations[0].Artifacts; len(got) != 1 || !slices.Equal(got[0].Patterns, []string{"*.go"}) {
		t.Fatalf("restricted selection expanded: %v", got)
	}
}
