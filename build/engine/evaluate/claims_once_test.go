package evaluate

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// A project with evaluations that generates source is admitted again
// once it is planned, with the claims Analyze said, which go first: so
// the workspace claims each place once, and every evaluation, a further
// one its Plan declares among them, is given every claim of the
// workspace once. The control is the workspace before planning, whose
// one evaluation is given the claim once too.
func TestEveryEvaluationIsGivenEveryClaimOfTheWorkspaceOnce(t *testing.T) {
	app := dotnet("app", "App", true)
	app.Actions = append(app.Actions, &pluginv1.Action{
		Name:    "generate",
		Command: &pluginv1.Command{Arguments: []string{"dotnet", "tool", "run", "generate"}},
		Inputs:  []*pluginv1.Input{pluginhost.SourceInput("*.csproj")},
		Outputs: []*pluginv1.Output{{Path: "out/"}},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	})
	app.InputSets = []*pluginv1.InputSet{{Name: "sources", Inputs: []*pluginv1.Input{pluginhost.SourceInput("**/*.cs")}, AcceptsGenerated: true}}
	app.GeneratedSources = []*pluginv1.GeneratedSource{{Action: "generate", Output: "out/", Directory: "gen", Patterns: []string{"**/*.cs"}}}
	further := &pluginv1.Action{Name: "evaluate/more", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "-getItem:Content"}}, Inputs: []*pluginv1.Input{whole(), pluginhosttest.OutputInput("fetch")}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/more.txt")}}}
	plugin := &pluginhost.Plugin{Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}, GeneratesSources: true}}
	asked := &[]*pluginv1.PlanRequest{}
	fake := planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {app}}, asked: asked, plan: func(request *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile(request.GetRoot(), nil, pluginhost.SetInput("sources")), further}}
	}}
	src := workspaceOf(nil)
	out, err := evaluate(t.Context(), src, []*pluginhost.Plugin{plugin}, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	once := func(when string, e *Evaluation) {
		t.Helper()
		if len(e.Generated) != 1 {
			t.Errorf("%s: the workspace claims %+v; want the one claim", when, e.Generated)
		}
		for _, evaluation := range e.Evaluations {
			if len(evaluation.GeneratedSources) != 1 {
				t.Errorf("%s: %s is given the claims %+v; want the one claim", when, evaluation.Label, evaluation.GeneratedSources)
			}
		}
	}
	once("the control, before planning", &out)
	left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("app", "evaluate/more"): evaluatedOf("{}")}
	grid := &leaving{left: left}
	if err := planned(t.Context(), src, []*pluginhost.Plugin{plugin}, fake, &out, grid.run); err != nil {
		t.Fatal(err)
	}
	if len(grid.rounds) != 2 {
		t.Fatalf("evaluated %v; want the further evaluation run in a round of its own", grid.labelled())
	}
	once("planned", &out)
	for _, round := range grid.rounds {
		for _, evaluation := range round {
			if len(evaluation.GeneratedSources) != 1 {
				t.Errorf("%s ran given the claims %+v; want the one claim", evaluation.Label, evaluation.GeneratedSources)
			}
		}
	}
}
