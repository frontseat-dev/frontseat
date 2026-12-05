package evaluate

import (
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A project whose evaluation failed fails only what reaches it: a build
// pointed at it, or at a project that requires what it provides, however
// indirectly, is refused naming it and why; a build pointed at a project
// that reaches none of it is planned. The control is the same workspace
// whose evaluations all pass, where every build is planned.
func TestAnEvaluationThatFailedFailsOnlyWhatReachesItsProject(t *testing.T) {
	for name, broken := range map[string]bool{"broken": true, "the control: none broken": false} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			return compilesRequiring(asked, map[string]string{"app": "Lib", "lib": "Broken"})
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true), dotnet("broken", "Broken", true), dotnet("extra", "Extra", true))
		left := map[model.Label]Evaluated{}
		for _, root := range []string{"app", "lib", "broken", "extra"} {
			left[label(root, "evaluate")] = evaluatedOf("{}")
		}
		if broken {
			left[label("broken", "evaluate")] = Evaluated{Failed: errors.New("MSB4025: the project file could not be loaded")}
		}
		if _, err := plansBuild(t, fake, &out, left); broken != (err != nil) {
			t.Errorf("%s: a build of the whole workspace: %v", name, err)
		}
		if err := builtOf(out, "extra/"); err != nil {
			t.Errorf("%s: a build of extra, which reaches nothing broken: %v", name, err)
		}
		for _, reaching := range []string{"broken/", "lib/", "app/"} {
			err := builtOf(out, reaching)
			switch {
			case broken && (err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "MSB4025")):
				t.Errorf("%s: a build of %s: %v, want it refused naming broken and why", name, reaching, err)
			case !broken && err != nil:
				t.Errorf("%s: a build of %s: %v", name, reaching, err)
			}
		}
	}
}

// compilesRequiring is a Plan that compiles, whose project, where
// requirements names its root, says the whole of what it requires is the
// coordinate named.
func compilesRequiring(asked *pluginv1.PlanRequest, requirements map[string]string) *pluginv1.PlanResponse {
	answer := compiles(asked)
	if coordinate, found := requirements[asked.GetRoot()]; found {
		replaced(answer).Requires = needs(requires(asked.GetRoot(), coordinate, false))
	}
	return answer
}

// Two plugins' projects in one directory are each planned apart: where
// one could not be planned, an action of the other plugin there is
// built, and the control, an action of the one that failed, is refused
// naming why.
func TestAnActionOfAnotherPluginInTheDirectoryOfAProjectThatFailedIsBuilt(t *testing.T) {
	broken := graph.Project{Root: "api", Plugin: "go", Failure: "errors parsing go.mod"}
	lint := plan.Action{Label: model.Label{Path: "api", Plugin: "buf", Name: "lint"}}
	e := Evaluation{
		Projects:  []graph.Project{{Root: "api", Plugin: "buf"}, broken},
		Actions:   []plan.Action{lint},
		Unplanned: map[model.ProjectRef]string{broken.Ref(): broken.Failure},
		reaching:  map[model.ProjectRef]string{broken.Ref(): broken.Failure},
	}
	if err := e.ReachesUnplanned([]string{"//api:buf.lint"}); err != nil {
		t.Errorf("a build of buf's lint, beside a Go module that could not be planned: %v, want it built", err)
	}
	if err := e.ReachesUnplanned([]string{"//api:go.compile"}); err == nil || !strings.Contains(err.Error(), "errors parsing go.mod") {
		t.Errorf("a build of the Go module's compile: %v, want it refused saying why", err)
	}
}

// A project may require another through a cycle, even where their
// actions do not depend on one another.
func TestAProjectReachesAFailedPlanThroughACycle(t *testing.T) {
	for _, outside := range []bool{false, true} {
		name := "workspace requirement"
		if outside {
			name = "external requirement"
		}
		t.Run(name, func(t *testing.T) {
			app := dotnet("app", "App", true)
			lib := dotnet("lib", "Lib", true)
			broken := dotnet("broken", "Broken", true)
			out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
				answer := compiles(asked)
				switch asked.GetRoot() {
				case "app":
					replaced(answer).Provides = []*pluginv1.Provision{{Coordinate: coordinate("App")}}
					replaced(answer).Requires = needs(requires("app", "Lib", false), requires("app", "Broken", outside))
				case "lib":
					replaced(answer).Provides = []*pluginv1.Provision{{Coordinate: coordinate("Lib")}}
					replaced(answer).Requires = needs(requires("lib", "App", false))
				}
				return answer
			}, app, lib, broken)
			const failure = "MSB4025: the project file could not be loaded"
			left := map[model.Label]Evaluated{
				label("app", "evaluate"):    evaluatedOf("{}"),
				label("lib", "evaluate"):    evaluatedOf("{}"),
				label("broken", "evaluate"): {Failed: errors.New(failure)},
			}
			if _, err := plansBuild(t, fake, &out, left); err == nil || !strings.Contains(err.Error(), failure) {
				t.Fatalf("whole workspace build: %v, want failure of broken", err)
			}
			for _, target := range []string{"app/", "lib/", label("lib", "compile").String()} {
				why := failure
				if outside {
					why = ""
				}
				answeredAs(t, target, builtOf(out, target), why)
			}
		})
	}
}
