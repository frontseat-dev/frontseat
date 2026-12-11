package pluginhost_test

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// sharedBuilding is sound with a shared build of the standard library,
// which the compile reads, beside the project's own actions.
func sharedBuilding() *pluginv1.AnalyzeResponse {
	a := sound()
	p := a.GetAnalyses()[0].GetProjects()[0]
	p.Actions = append(p.Actions, &pluginv1.Action{
		Name:    "compile/std",
		Kind:    &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
		Command: &pluginv1.Command{Arguments: []string{"go", "build", "-trimpath", "std"}, Environment: map[string]string{"GOOS": "linux"}},
		Tools:   []string{"go"},
		Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}},
	})
	p.Actions[1].Inputs = append(p.Actions[1].Inputs, pluginhosttest.OutputInput("compile/std"))
	return a
}

// A shared build belongs to no project, as a shared fetch does, and is
// held as one: nothing of a project reaches it, it leaves only what its
// home holds and says nowhere it runs; and it runs a command, is never
// versioned, and is never declared by a Plan, as nothing that belongs to
// no project is. The control is the sound one, accepted.
func TestASharedBuildIsHeldToWhatNoProjectGivesIt(t *testing.T) {
	t.Parallel()
	roots := []string{"services"}
	if err := pluginhost.CheckAnalysis("go", roots, sharedBuilding()); err != nil {
		t.Fatalf("a sound shared build was refused, so this test proves nothing: %v", err)
	}
	for name, change := range map[string]func(*pluginv1.AnalyzeResponse){
		"one that runs nothing": func(a *pluginv1.AnalyzeResponse) { lastAction(a).Command = nil },
		"one that reads source": func(a *pluginv1.AnalyzeResponse) {
			lastAction(a).Inputs = []*pluginv1.Input{pluginhost.SourceInput("go.mod")}
		},
		"one that reads what another left": func(a *pluginv1.AnalyzeResponse) {
			lastAction(a).Inputs = []*pluginv1.Input{pluginhosttest.OutputInput("fetch")}
		},
		"one that leaves in a project": func(a *pluginv1.AnalyzeResponse) { lastAction(a).Outputs[0].Path = "bin/" },
		"one that says where it runs":  func(a *pluginv1.AnalyzeResponse) { lastAction(a).Command.Directory = "sub" },
		"one that is versioned": func(a *pluginv1.AnalyzeResponse) {
			lastAction(a).Versioned = true
			lastAction(a).Command.Arguments = append(lastAction(a).Command.Arguments, "{frontseat.version}")
		},
		"one that exports": func(a *pluginv1.AnalyzeResponse) {
			lastAction(a).Exports = []*pluginv1.Export{{Name: "std", Contents: &pluginv1.Export_Path{Path: "~/.cache/go-build/"}}}
		},
	} {
		refused(t, name, "go", roots, sharedBuilding, change)
	}
	// A Plan declares none: what belongs to no project is Analyze's to
	// say. The control is the same Plan without it.
	planned := planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}})
	if _, err := pluginhost.CheckPlan("evaluating", handing(), planned); err != nil {
		t.Fatalf("the control Plan was refused: %v", err)
	}
	planned.Actions = append(planned.Actions, lastAction(sharedBuilding()))
	if _, err := pluginhost.CheckPlan("evaluating", handing(), planned); err == nil {
		t.Error("a Plan that declares a shared build was accepted")
	}
}
