package evaluate

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// An evaluation may be given its project's own directory in place of
// the whole repository, where its tool reads nothing above its project:
// `**` of the project, less each project of its plugin nested in it. It
// is given its project's files and none above it or of the project
// nested in it, and is planned. One whose patterns may select a file of
// a project of its plugin nested in its own is refused by name, naming
// that project, before anything runs; a project of another plugin there
// is no part of it.
func TestAnEvaluationGivenItsProjectsDirectoryIsGivenNoProjectNestedInIt(t *testing.T) {
	src := workspaceOf(map[string]string{"app/inner/inner.csproj": "<Project/>\n", "app/inner/Inner.cs": "class Inner {}\n"})
	of := func(patterns ...string) map[string][]*pluginv1.Project {
		app := dotnet("app", "App", true)
		inputs := []*pluginv1.Input{pluginhosttest.OutputInput("fetch")}
		for _, each := range patterns {
			inputs = append(inputs, pluginhost.SourceInput(each))
		}
		app.Actions[1].Inputs = inputs
		return map[string][]*pluginv1.Project{evaluating: {app, dotnet("app/inner", "Inner", false)}, "other": {dotnet("app/web", "Web", false)}}
	}
	left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(`{}`)}

	out, fake, asked, err := evaluatedIn(t, src, compiles, of("**", "!inner/**"))
	if err != nil {
		t.Fatalf("an evaluation given its project's own directory was refused: %v", err)
	}
	for file, want := range map[string]bool{"app/app.csproj": true, "app/Program.cs": true, "app/inner/Inner.cs": false, "app/inner/inner.csproj": false, "shared/Extra.cs": false, "Directory.Build.props": false} {
		if given(out.Evaluations[0], file) != want {
			t.Errorf("the evaluation is given %s: %v, want %v", file, !want, want)
		}
	}
	if _, err := plansBuild(t, fake, &out, left); err != nil || len(*asked) != 1 {
		t.Errorf("an evaluation given its project's own directory: planned %d times, %v; want its project planned once", len(*asked), err)
	}

	for name, patterns := range map[string][]string{
		"all of its directory":                    {"**"},
		"its directory but the nested one's top":  {"**", "!inner/*"},
		"the nested one excluded, then its files": {"**", "!inner/**", "**/*.cs"},
	} {
		out, fake, _, err := evaluatedIn(t, src, compiles, of(patterns...))
		if err == nil {
			_, err = plansBuild(t, fake, &out, left)
		}
		answeredAs(t, name, err, `the evaluation //app:`+evaluating+`.evaluate may be given files of app/inner, a project of plugin `+evaluating+` nested in its own: an evaluation given its project's own directory excludes each one nested in it, "!inner/**"`)
	}
}
