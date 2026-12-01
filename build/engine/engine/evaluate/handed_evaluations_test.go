package evaluate

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// handedApp is app, whose evaluation is handed what Lib's provider hands,
// as a JavaScript package's evaluation is handed its installation: what
// its Analyze requires.
func handedApp() *pluginv1.Project {
	app := dotnet("app", "App", true)
	app.Requires = []*pluginv1.Requirement{requires("app", "Lib", false)}
	evaluation := app.Actions[len(app.Actions)-1]
	evaluation.Inputs = append(evaluation.Inputs, pluginhost.DependencyInput(coordinate("Lib"), "deps/{name}"))
	return app
}

// An evaluation is handed what its project's Analyze requires of a
// provider built before anything is planned: the provider's actions run
// beside it, and it waits for them. Refused by name: a provider an
// evaluation covers, a requirement no project of the workspace provides,
// and a provider whose handoff is left by an action handed what another
// project provides; each would have a build of the workspace run before
// it is planned. The control is a provider of no evaluation whose compile
// reads only what its fetch left.
func TestAnEvaluationIsHandedOnlyWhatIsBuiltBeforePlanning(t *testing.T) {
	// The Plan says the whole of what app needs, the requirement its
	// evaluation is handed among it, as any Plan says it.
	stillNeeding := func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		planned := compiles(asked)
		planned.Requires = needs(requires("app", "Lib", false))
		return planned
	}
	out, fake, _ := evaluated(t, stillNeeding, handedApp(), built("lib", "Lib"))
	evaluation := out.Evaluations[0]
	compiled := label("lib", "compile")
	if len(evaluation.Handed) != 1 || !slices.Contains(evaluation.Needs, compiled) {
		t.Fatalf("the control: the evaluation is handed %v and needs %v, want lib's compile", evaluation.Handed, evaluation.Needs)
	}
	grid, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{evaluation.Label: evaluatedOf("planned")})
	if err != nil {
		t.Fatalf("the control was not planned: %v", err)
	}
	if ran := grid.rounds[0][0]; !slices.Contains(ran.Needs, compiled) || len(ran.Handed) != 1 {
		t.Errorf("the evaluation ran needing %v, handed %v: want it to wait for lib's compile, handed it", ran.Needs, ran.Handed)
	}

	covered := built("lib", "Lib")
	covered.Actions = append(covered.Actions, dotnet("lib", "Lib", true).Actions[1])
	outside := handedApp()
	outside.Requires = []*pluginv1.Requirement{requires("app", "Lib", true)}
	twice := built("lib", "Lib")
	twice.Requires = []*pluginv1.Requirement{requires("lib", "Extra", false)}
	twice.Actions[1].Inputs = append(twice.Actions[1].Inputs, pluginhost.DependencyInput(coordinate("Extra"), "deps/{name}"))
	for name, c := range map[string]struct {
		projects []*pluginv1.Project
		says     string
	}{
		"a provider an evaluation covers": {[]*pluginv1.Project{handedApp(), covered}, "which an evaluation covers"},
		"a requirement outside":           {[]*pluginv1.Project{outside, built("lib", "Lib")}, "provided by no project of the workspace, or is outside"},
		"a provider handed another's":     {[]*pluginv1.Project{handedApp(), twice, built("extra", "Extra")}, "is handed what another project provides"},
	} {
		_, _, _, err := evaluatedIn(t, workspaceOf(nil), compiles, map[string][]*pluginv1.Project{evaluating: c.projects})
		answeredAs(t, name, err, c.says)
	}
}

// A catalog file's action that reads what a plugin's Plan declares of an
// evaluated project is resolved once that project is planned: before, the
// action is not there to name. The control: one that reads an action no
// Plan declares is still refused by name, once the project is planned.
func TestACatalogActionReadsWhatAPlanDeclaresOnceItsProjectIsPlanned(t *testing.T) {
	for name, c := range map[string]struct {
		reads, says string
	}{
		"what the Plan declares": {":evaluating.compile", ""},
		"what no Plan declares":  {":evaluating.absent", "reads :evaluating.absent, which names no action and nothing an action leaves"},
	} {
		t.Run(name, func(t *testing.T) {
			src := workspaceOf(map[string]string{
				"frontseat.yaml":        "plugins: {" + evaluating + ": {}, backstage: {}}\n",
				"app/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: app}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      bundled:\n        command: [dotnet, --info]\n        tools: [dotnet]\n        inputs: [\"" + c.reads + "\"]\n",
			})
			plugins := []*pluginhost.Plugin{loadedPlugin(t, "backstage"), {Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}}}}
			asked := &[]*pluginv1.PlanRequest{}
			fake := planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true)}}, plan: compiles, asked: asked}
			out, err := evaluate(t.Context(), src, plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "")
			if err != nil {
				t.Fatalf("refused before its project was planned: %v", err)
			}
			_, err = plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("planned")})
			if !answeredAs(t, name, err, c.says) || c.says != "" {
				return
			}
			bundled := slices.IndexFunc(out.Actions, func(a plan.Action) bool { return a.Label.Name == "bundled" })
			if bundled < 0 || !slices.Contains(out.Actions[bundled].Needs, label("app", "compile")) {
				t.Errorf("the catalog's action does not wait for the compile its Plan declared")
			}
		})
	}
}
