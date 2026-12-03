package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// exportsOf is an action that builds and exports what at says: a path,
// or what its report names within a directory it leaves.
func exportsOf(name string, export *pluginv1.Export, outputs ...*pluginv1.Output) *pluginv1.Action {
	return &pluginv1.Action{
		Name:    name,
		Command: &pluginv1.Command{Arguments: []string{"make", name}},
		Inputs:  []*pluginv1.Input{pluginhost.SourceInput("src/**")},
		Outputs: outputs,
		Exports: []*pluginv1.Export{export},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	}
}

// exportedPath is an export of a path.
func exportedPath(name, at string) *pluginv1.Export {
	return &pluginv1.Export{Name: name, Contents: &pluginv1.Export_Path{Path: at}}
}

// exportedWithin is an export of what a report printed names within a
// directory.
func exportedWithin(name, within string) *pluginv1.Export {
	return &pluginv1.Export{Name: name, Contents: &pluginv1.Export_Reported{Reported: &pluginv1.ReportedExport{
		Report: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}, Within: within,
	}}}
}

// reading is an action that reads what its patterns select and an
// export of action.
func readingExport(name, action, export string, patterns ...string) *pluginv1.Action {
	inputs := []*pluginv1.Input{{Kind: &pluginv1.Input_Export{Export: &pluginv1.ExportRef{Action: action, Export: export}}}}
	for _, each := range patterns {
		inputs = append(inputs, pluginhost.SourceInput(each))
	}
	return &pluginv1.Action{
		Name:    name,
		Command: &pluginv1.Command{Arguments: []string{"publish", name}},
		Inputs:  inputs,
		Outputs: []*pluginv1.Output{{Path: name + ".out"}},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	}
}

// actionOf is the action of a label among actions, or fails the test.
func actionOf(t *testing.T, actions []plan.Action, of model.Label) plan.Action {
	t.Helper()
	at := slices.IndexFunc(actions, func(action plan.Action) bool { return action.Label == of })
	if at < 0 {
		t.Fatalf("no %s among %v", of, labels(actions))
	}
	return actions[at]
}

// What an action's patterns select holds nothing at a place an action of
// its repository exports, or beneath a directory a reported export is
// within: a copy the checkout holds there is neither given to it nor
// joins what the export hands it, whether Analyze or a Plan declared the
// actions. The control is the rest of what the patterns select, given.
func TestWhatAnActionsPatternsSelectHoldsNothingAnActionExports(t *testing.T) {
	site := func() []*pluginv1.Action {
		return []*pluginv1.Action{
			exportsOf("compile", exportedPath("site", "site/dist/")),
			exportsOf("package", exportedWithin("bundle", "out"), &pluginv1.Output{Path: "out/"}),
			readingExport("deploy", "compile", "site", "site/**", "out/**"),
		}
	}
	analyzed := dotnet("app", "App", false)
	analyzed.Actions = append(analyzed.Actions, site()...)
	out, _, _ := evaluated(t, compiles, analyzed)

	evaluatedProject := dotnet("app", "App", true)
	planned, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
		return &pluginv1.PlanResponse{Actions: site()}
	}, evaluatedProject)
	if _, err := plansBuild(t, fake, &planned, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")}); err != nil {
		t.Fatalf("the Plan's actions were not planned: %v", err)
	}
	for by, actions := range map[string][]plan.Action{"Analyze": out.Actions, "a Plan": planned.Actions} {
		deploy := actionOf(t, actions, label("app", "deploy"))
		for _, stale := range []string{"app/site/dist/old.html", "app/site/dist", "app/out/old.js", "app/out"} {
			if given(deploy, stale) {
				t.Errorf("declared by %s, what reads site/** is given %s, which the checkout holds where an action exports", by, stale)
			}
		}
		for _, file := range []string{"app/site/index.html", "app/site/distant.txt"} {
			if !given(deploy, file) {
				t.Errorf("the control: declared by %s, what reads site/** is not given %s", by, file)
			}
		}
	}
}

// What an action given the whole repository is given leaves out every
// place any action of the repository leaves, a Plan's of another project
// too: its outputs, the paths it exports, the directory a reported export
// is within and the file its test's runner reports in. An evaluation is
// given what Analyze's actions leave out alone, the same each round, so
// that it is not run again for what a Plan added. The control is a file
// no action leaves, given.
func TestTheWholeRepositoryLeavesOutWhatEveryPlanLeaves(t *testing.T) {
	report := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "report.xml"}}
	asRun := map[model.Label][]string{}
	out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		if asked.GetRoot() == "app" {
			return compiles(asked)
		}
		test := &pluginv1.Action{
			Name: "test", Command: &pluginv1.Command{Arguments: []string{"dotnet", "test"}},
			Inputs: []*pluginv1.Input{whole()},
			Kind:   &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: report}}},
		}
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{
			exportsOf("compile", exportedPath("site", "site/dist/"), &pluginv1.Output{Path: "gen/"}),
			exportsOf("package", exportedWithin("bundle", "pkg"), &pluginv1.Output{Path: "pkg/"}),
			test,
		}}
	}, dotnet("app", "App", true), dotnet("lib", "Lib", true))
	grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")}}
	err := planned(t.Context(), nil, nil, fake, &out, func(ctx context.Context, actions []plan.Action) map[model.Label]Evaluated {
		for _, each := range actions {
			if asRun[each.Label] == nil {
				asRun[each.Label] = each.Sources[len(each.Sources)-1].Patterns
			}
		}
		return grid.run(ctx, actions)
	})
	if err != nil {
		t.Fatalf("not planned: %v", err)
	}
	if len(grid.rounds) != 1 {
		t.Errorf("evaluated %v, want one round: what a Plan adds runs no evaluation again", grid.labelled())
	}
	compile := actionOf(t, out.Actions, label("app", "compile"))
	for _, left := range []string{"lib/gen/a.go", "lib/site/dist/index.html", "lib/pkg/a.js", "lib/report.xml", "app/bin/App.dll"} {
		if given(compile, left) {
			t.Errorf("the app's compile, given the whole repository, is given %s, which a Plan's action leaves", left)
		}
	}
	if !given(compile, "lib/Lib.cs") || !given(actionOf(t, out.Actions, label("lib", "test")), "lib/Lib.cs") {
		t.Error("the control: a file no action leaves is not given")
	}
	if given(actionOf(t, out.Actions, label("lib", "test")), "lib/report.xml") {
		t.Error("the test is given the file its runner reports in")
	}
	for _, evaluation := range out.Evaluations {
		if now := evaluation.Sources[len(evaluation.Sources)-1].Patterns; !slices.Equal(now, asRun[evaluation.Label]) {
			t.Errorf("%s is given %v once planned, and was given %v as it ran", evaluation.Label, now, asRun[evaluation.Label])
		}
	}
}

// What reads an export reads it of the action that exports it, where the
// export sits, and looks nothing up by a name: a project that exports
// build/ beside an action named build hands the export to what reads it.
// The control is a read of build by its name, which names the action and
// what an action leaves both, and is refused so.
func TestAnExportAtAPlaceNamedAsAnActionIsReadOfWhatExportsIt(t *testing.T) {
	project := func(read *pluginv1.Input) *pluginv1.Project {
		app := dotnet("app", "App", false)
		builds := exportsOf("build", exportedPath("bin", "bin/"))
		app.Actions = append(app.Actions, exportsOf("compile", exportedPath("dist", "build/")), builds)
		deploy := readingExport("deploy", "compile", "dist")
		deploy.Inputs = []*pluginv1.Input{read}
		app.Actions = append(app.Actions, deploy)
		return app
	}
	byExport := &pluginv1.Input{Kind: &pluginv1.Input_Export{Export: &pluginv1.ExportRef{Action: "compile", Export: "dist"}}}
	out, _, _ := evaluated(t, compiles, project(byExport))
	deploy := actionOf(t, out.Actions, label("app", "deploy"))
	if want := (plan.Read{From: label("app", "compile"), ProjectRoot: "app", Output: "build"}); !slices.Contains(deploy.Reads, want) {
		t.Errorf("what reads the export reads %+v, want %+v", deploy.Reads, want)
	}

	byName := &pluginv1.Input{Kind: &pluginv1.Input_Output{Output: "build"}}
	if _, _, _, err := evaluatedIn(t, workspaceOf(nil), compiles, map[string][]*pluginv1.Project{evaluating: {project(byName)}}); err == nil {
		t.Error("the control: a read of build by its name, which names an action and what one leaves, was taken")
	}
}

// What a project provides of an export is what the export holds: a
// path's whole, which its action is sure to leave, or what a report
// names within a directory, which may be nothing, and is then an empty
// export to what is handed it, as it is to an action of its project
// that reads it. The control is an artifact a project provides of an
// output it is sure to leave, which is no export.
func TestWhatAProjectProvidesOfAnExportIsWhatTheExportHolds(t *testing.T) {
	lib := built("lib", "Lib")
	lib.Actions = append(lib.Actions,
		exportsOf("site", exportedPath("site", "site/dist/")),
		exportsOf("package", exportedWithin("bundle", "out"), &pluginv1.Output{Path: "out/"}))
	lib.Provides[0].Exports = []*pluginv1.ExportRef{{Action: "site", Export: "site"}, {Action: "package", Export: "bundle"}}
	out, _, _ := evaluated(t, compiles, lib)
	at := slices.IndexFunc(out.Projects, func(p graph.Project) bool { return p.Root == "lib" })
	if at < 0 || len(out.Projects[at].Provides) != 1 {
		t.Fatalf("the projects are %v, want lib providing one coordinate", out.Projects)
	}
	got := out.Projects[at].Provides[0].Artifacts
	want := []graph.Produced{{Action: "compile", Output: "bin/Lib.dll"}, {Action: "site", Output: "site/dist"}, {Action: "package", Output: "out", Optional: true}}
	if !slices.Equal(got, want) {
		t.Errorf("lib provides %+v, want %+v", got, want)
	}
}

// What a plugin said of a report is kept by the report's digest, and a
// report of a digest it answered already is not brought to be read
// again: a warm build reads no report whose answer it holds. The control
// is the first time, when it is read.
func TestAReportWhoseAnswerIsKeptIsNotReadAgain(t *testing.T) {
	plugin := conformance.SDKExample(t, "evaluating")
	answers := &Answers{}
	action := plan.Action{Label: model.Label{Path: "app", Plugin: "evaluating", Name: "compile"}, ProjectRoot: "app", Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}}
	content := []byte("made out/a.js\n")
	sum := sha256.Sum256(content)
	read := 0
	report := ToolReport{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content)), Read: func(context.Context) ([]byte, error) {
		read++
		return content, nil
	}}
	for round, want := range []int{1, 1} {
		files, why, err := Exported(t.Context(), []*pluginhost.Plugin{plugin}, answers, action, "dist", report)
		if err != nil || why != "" || !slices.Equal(files, []string{"out/a.js"}) || read != want {
			t.Errorf("round %d: %v, %q, %v, the report read %d times; want out/a.js, read %d", round, files, why, err, read, want)
		}
	}
}
