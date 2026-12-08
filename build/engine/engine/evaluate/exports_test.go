package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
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

// What an action's patterns select holds nothing at a place it exports,
// nor at the place of an export it is handed: a copy the checkout holds
// there is neither given to the action that exports it nor joins what
// the export hands, whether Analyze or a Plan declared the actions. The
// controls: the rest of what the patterns select, given; and an action
// neither exporting nor handed the export, which reads the checkout at
// the place as it is, as its tool would (a Go program that embeds what
// the repository commits there).
func TestWhatAnActionsPatternsSelectHoldsNothingItExportsOrIsHanded(t *testing.T) {
	site := func() []*pluginv1.Action {
		compile := exportsOf("compile", exportedPath("site", "site/dist/"))
		compile.Inputs = []*pluginv1.Input{pluginhost.SourceInput("site/**")}
		embeds := readingExport("embed", "compile", "site", "site/**")
		embeds.Inputs = embeds.Inputs[1:]
		return []*pluginv1.Action{
			compile,
			exportsOf("package", exportedWithin("bundle", "out"), &pluginv1.Output{Path: "out/"}),
			readingExport("deploy", "compile", "site", "site/**", "out/**"),
			embeds,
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
		for _, guarded := range []string{"compile", "deploy"} {
			action := actionOf(t, actions, label("app", guarded))
			for _, stale := range []string{"app/site/dist/old.html", "app/site/dist"} {
				if given(action, stale) {
					t.Errorf("declared by %s, %s is given %s, which the checkout holds where the export it makes or is handed sits", by, guarded, stale)
				}
			}
			if !given(action, "app/site/index.html") {
				t.Errorf("the control: declared by %s, %s is not given app/site/index.html", by, guarded)
			}
		}
		if deploy := actionOf(t, actions, label("app", "deploy")); !given(deploy, "app/out/old.js") {
			t.Errorf("the control: declared by %s, deploy, handed no bundle, is not given app/out/old.js as the checkout holds it", by)
		}
		if embed := actionOf(t, actions, label("app", "embed")); !given(embed, "app/site/dist/index.html") {
			t.Errorf("the control: declared by %s, what neither exports site/dist nor is handed it is not given what the checkout holds there", by)
		}
	}
}

// What a provider hands of its source holds nothing at the place of an
// export it hands: the checkout's copy there would sit beside the export
// as though its run had left it. The controls: the rest of the source
// handed, and the place of an artifact that is no export, which hands
// what the checkout holds beside it as it is.
func TestWhatAProviderHandsOfItsSourceHoldsNothingWhereAnExportItHandsSits(t *testing.T) {
	lib := built("lib", "Lib")
	lib.InputSets = []*pluginv1.InputSet{{Name: "src", Inputs: []*pluginv1.Input{pluginhost.SourceInput("**")}}}
	lib.Actions = append(lib.Actions, exportsOf("site", exportedPath("site", "site/dist/")))
	lib.Provides[0].Sources = "src"
	lib.Provides[0].Exports = []*pluginv1.ExportRef{{Action: "site", Export: "site"}}
	app := dotnet("app", "App", false)
	app.Requires = []*pluginv1.Requirement{requires("app", "Lib", false)}
	app.Actions = append(app.Actions, &pluginv1.Action{
		Name:    "compile",
		Command: &pluginv1.Command{Arguments: []string{"dotnet", "build"}},
		Inputs:  []*pluginv1.Input{pluginhost.SourceInput("**/*.cs"), pluginhost.DependencyInput(coordinate("Lib"), "deps/{name}")},
		Outputs: []*pluginv1.Output{{Path: "bin/"}},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	})
	out, _, _ := evaluated(t, compiles, app, lib)
	compile := actionOf(t, out.Actions, label("app", "compile"))
	if len(compile.Handed) != 1 {
		t.Fatalf("app's compile is handed %+v, want lib's", compile.Handed)
	}
	handed := compile.Handed[0].Patterns
	for _, stale := range []string{"site/dist/old.html", "site/dist"} {
		if pattern.Select(handed, stale) {
			t.Errorf("what lib hands of its source, %v, holds %s, which the checkout holds where the export it hands sits", handed, stale)
		}
	}
	for _, file := range []string{"site/index.html", "Lib.cs", "bin/old.txt"} {
		if !pattern.Select(handed, file) {
			t.Errorf("the control: what lib hands of its source, %v, does not hold %s", handed, file)
		}
	}
}

// A group's patterns are held to the places left out of them however
// its directory is spelled, as pattern.Within reads it, and a group at a
// place or beneath it selects nothing. The control: a place beside the
// group's directory, which leaves it as it was.
func TestWhatIsLeftOutOfAGroupIsLeftOutHoweverItsDirectoryIsSpelled(t *testing.T) {
	for directory, file := range map[string]string{"": "app/dist/a.js", ".": "app/dist/a.js", "./app": "app/dist/a.js", "app/": "app/dist/a.js", "app/.": "app/dist/a.js", "app/dist": "app/dist/a.js", "app/dist/css": "app/dist/css/a.css"} {
		group := pattern.Group{Directory: directory, Patterns: []string{"**"}}
		group.Patterns = withoutPlaces(group, []string{"app/dist"})
		if group.Accepts(file) {
			t.Errorf("a group of %q is given %s, left out: %v", directory, file, group.Patterns)
		}
		if beside := "app/index.html"; directory != "app/dist" && directory != "app/dist/css" && !group.Accepts(beside) {
			t.Errorf("the control: a group of %q is not given %s: %v", directory, beside, group.Patterns)
		}
	}
	beside := pattern.Group{Directory: "lib", Patterns: []string{"**"}}
	if got := withoutPlaces(beside, []string{"app/dist", "library/x"}); !slices.Equal(got, beside.Patterns) {
		t.Errorf("the control: a group of lib is held to %v, want %v", got, beside.Patterns)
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

// An action given the whole repository is given nothing of the checkout
// where an action leaves by any other pattern of it either: a package's
// own files, which it reads to accept what is generated into it, hold no
// copy of what an action of the repository leaves there. The control is
// a file no action leaves, given by that pattern; and an action given no
// whole repository, which reads the checkout's copy as its tool would.
func TestAnActionGivenTheWholeRepositoryIsGivenNothingAnActionLeavesByAnyOtherPattern(t *testing.T) {
	read := func(inputs ...*pluginv1.Input) []plan.Action {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			if asked.GetRoot() == "app" {
				return compiles(asked)
			}
			test := &pluginv1.Action{Name: "test", Command: &pluginv1.Command{Arguments: []string{"dotnet", "test"}}, Inputs: inputs,
				Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "report.xml"}}}}}}
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{exportsOf("compile", exportedPath("site", "site/dist/"), &pluginv1.Output{Path: "gen/"}), test}}
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true))
		grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")}}
		if err := planned(t.Context(), nil, nil, fake, &out, grid.run); err != nil {
			t.Fatalf("not planned: %v", err)
		}
		return out.Actions
	}
	source := &pluginv1.Input{Kind: &pluginv1.Input_Source{Source: "**"}}
	test := actionOf(t, read(whole(), source), label("lib", "test"))
	for _, left := range []string{"lib/gen/a.go", "lib/site/dist/index.html"} {
		if given(test, left) {
			t.Errorf("the test, given the whole repository and its project's files, is given %s, which an action leaves", left)
		}
	}
	if !given(test, "lib/Lib.cs") {
		t.Error("the control: a file no action leaves is not given by the project's files")
	}
	if alone := actionOf(t, read(source), label("lib", "test")); !given(alone, "lib/gen/a.go") {
		t.Error("the control: an action given no whole repository is not given the checkout's copy of what an action leaves")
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

// What an action is handed of another project's export, at the place its
// dependency input puts it, is never also what the checkout holds there:
// a root project whose patterns select web/** and that is handed what
// web provides at web's root is given neither web/dist nor anything
// beneath it from the checkout. The controls: the rest of web is given,
// and a root project not handed the export reads the checkout at
// web/dist as it is.
func TestAnExportHandedToAnotherProjectWinsOverTheCheckout(t *testing.T) {
	coordinate := model.Coordinate{Ecosystem: "fixture-install", Name: "web"}
	vite := model.Label{Path: "web", Plugin: "vite", Name: "build"}
	for name, handed := range map[string]bool{"handed": true, "the control: not handed": false} {
		provider := graph.Project{Root: "web", Plugin: "vite", Provides: []graph.Provide{{Coordinate: coordinate, Artifacts: []graph.Produced{{Action: "build", Output: "dist"}}}}}
		consumer := graph.Project{Root: "", Plugin: "go", Requires: []graph.Requirement{{Coordinate: coordinate}}}
		read := &pluginv1.Action{Name: "compile", Inputs: []*pluginv1.Input{pluginhost.SourceInput("web/**")}}
		if handed {
			read.Inputs = append(read.Inputs, pluginhosttest.AllDependencies("{root}"))
		}
		out := Evaluation{Projects: []graph.Project{provider, consumer}, Actions: []plan.Action{
			{Label: vite, ProjectRoot: "web", Declared: exportsOf("build", exportedPath("dist", "dist/"))},
			{Label: model.Label{Plugin: "go", Name: "compile"}, Declared: read, Sources: []pattern.Group{{Patterns: []string{"web/**"}}}},
		}}
		if _, err := hand(t.Context(), nil, nil, nil, &assembly{profile: typev1.Profile_PROFILE_DEVELOPMENT}, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		compile := out.Actions[1]
		if !given(compile, "web/src/a.ts") {
			t.Errorf("the control: %s, the root's compile is not given web/src/a.ts", name)
		}
		for _, stale := range []string{"web/dist/old.html", "web/dist"} {
			if given(compile, stale) == handed {
				t.Errorf("%s, the root's compile is given %s: %v, want %v", name, stale, given(compile, stale), !handed)
			}
		}
	}
}

// A group of what exports a place, or of what reads the export, that is
// at the place or beneath it selects nothing of the checkout there. The
// control: a group of another project nested beneath the place, which
// neither exports it nor reads it, keeps what it selects.
func TestAGroupBeneathAnExportOfWhatMakesOrReadsItSelectsNothing(t *testing.T) {
	compile := exportsOf("compile", exportedPath("site", "site/dist/"))
	deploy := readingExport("deploy", "compile", "site")
	nested := &pluginv1.Action{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"lint"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}
	beneath := func(directory string) []pattern.Group {
		return []pattern.Group{{Directory: directory, Patterns: []string{"**"}}}
	}
	out := Evaluation{Actions: []plan.Action{
		{Label: model.Label{Path: "app", Plugin: evaluating, Name: "compile"}, ProjectRoot: "app", Declared: compile, Sources: beneath("app/site/dist/css")},
		{Label: model.Label{Path: "app", Plugin: evaluating, Name: "deploy"}, ProjectRoot: "app", Declared: deploy, Sources: beneath("app/site/dist")},
		{Label: model.Label{Path: "app/site/dist/sub", Plugin: "other", Name: "lint"}, ProjectRoot: "app/site/dist/sub", Declared: nested, Sources: beneath("app/site/dist/sub")},
	}}
	leftOut("", &out, nil)
	for i, file := range []string{"app/site/dist/css/a.css", "app/site/dist/index.html"} {
		if given(out.Actions[i], file) {
			t.Errorf("%s, whose group is beneath what it exports or reads, is given %s: %v", out.Actions[i].Label, file, out.Actions[i].Sources)
		}
	}
	if !given(out.Actions[2], "app/site/dist/sub/a.txt") {
		t.Errorf("the control: the nested project is not given what it selects: %v", out.Actions[2].Sources)
	}
}

// One action made of two plugins' builds of one command holds nothing at
// the place of an export either was handed, whichever plugin's group
// selects it: the other's, which was never handed it, is held so too
// once they are one. The controls: the rest of what they select is
// given, and two builds neither of which was handed it read the checkout
// there as it is.
func TestABuildMadeOfTwoPluginsHoldsNothingWhereAnExportEitherWasHandedSits(t *testing.T) {
	provider := model.Label{Path: "web", Plugin: "vite", Name: "build"}
	for name, handed := range map[string]bool{"one handed": true, "the control: neither handed": false} {
		build := func(plugin string) plan.Action {
			return plan.Action{
				Label:    model.Label{Plugin: plugin, Name: "compile"},
				Declared: &pluginv1.Action{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"npm", "run", "build"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
				Sources:  []pattern.Group{{Patterns: []string{"web/**", "!" + plugin + ".txt"}}},
			}
		}
		vite, tsc := build("vite"), build("typescript")
		if handed {
			vite.Handed = []plan.Handed{{Root: "web", Into: "web", Artifacts: []plan.Read{{From: provider, ProjectRoot: "web", Output: "dist"}}}}
			filter(&vite, handedPlaces(vite, map[model.Label]*pluginv1.Action{provider: exportsOf("build", exportedPath("dist", "dist/"))}), nil)
		}
		out := Evaluation{Actions: []plan.Action{
			{Label: provider, ProjectRoot: "web", Declared: exportsOf("build", exportedPath("dist", "dist/"))},
			vite, tsc,
		}}
		if err := merged(&out); err != nil || len(out.Actions) != 2 {
			t.Fatalf("%s: %v, %v: want the two builds one", name, err, labels(out.Actions))
		}
		one := out.Actions[1]
		if !given(one, "web/src/a.ts") {
			t.Errorf("the control: %s, the build is not given web/src/a.ts: %v", name, one.Sources)
		}
		if given(one, "web/dist/old.html") == handed {
			t.Errorf("%s, the build is given web/dist/old.html: %v, want %v (%v)", name, given(one, "web/dist/old.html"), !handed, one.Sources)
		}
	}
}

// Two builds of one command that select alike are one group once they
// are one action and held to what either was handed: what the key is
// made of does not grow by a copy. Groups alike but for the order of the
// places they leave out at their end are one, the first kept. The
// controls: a group whose order matters, a place left out and then
// selected again, and a group of another directory, are each kept.
func TestABuildMadeOfTwoPluginsKeepsEachGroupOnce(t *testing.T) {
	provider := model.Label{Path: "web", Plugin: "vite", Name: "build"}
	build := func(plugin string) plan.Action {
		return plan.Action{
			Label:    model.Label{Plugin: plugin, Name: "compile"},
			Declared: &pluginv1.Action{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"npm", "run", "build"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			Sources:  []pattern.Group{{Patterns: []string{"web/**"}}},
		}
	}
	vite, tsc := build("vite"), build("typescript")
	vite.Handed = []plan.Handed{{Root: "web", Into: "web", Artifacts: []plan.Read{{From: provider, ProjectRoot: "web", Output: "dist"}}}}
	filter(&vite, handedPlaces(vite, map[model.Label]*pluginv1.Action{provider: exportsOf("build", exportedPath("dist", "dist/"))}), nil)
	out := Evaluation{Actions: []plan.Action{{Label: provider, ProjectRoot: "web", Declared: exportsOf("build", exportedPath("dist", "dist/"))}, vite, tsc}}
	if err := merged(&out); err != nil {
		t.Fatal(err)
	}
	if sources := out.Actions[1].Sources; len(sources) != 1 {
		t.Errorf("the build selects %v, want one group", sources)
	}

	groups := []pattern.Group{
		{Patterns: []string{"**", "!a", "!b"}},
		{Patterns: []string{"**", "!b", "!a"}},
		{Patterns: []string{"**", "!a", "a/keep", "!b"}},
		{Patterns: []string{"**", "!b", "a/keep", "!a"}},
		{Directory: "lib", Patterns: []string{"**", "!a", "!b"}},
	}
	if got := distinctGroups(groups); !reflect.DeepEqual(got, []pattern.Group{groups[0], groups[2], groups[3], groups[4]}) {
		t.Errorf("distinct groups are %v, want all but the second", got)
	}
}
