package pluginhost

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// wholeRepository is the input of the whole repository, less the
// project's untracked build directories.
func wholeRepository() *pluginv1.Input {
	return &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Exclude: []string{"app/bin", "app/obj"}}}}
}

// evaluationProject is a project with a fetch of its lock, an observed
// compile given the whole repository and an evaluation given the whole
// repository and what the fetch left, as change leaves the evaluation
// and more the project.
func evaluationProject(change func(evaluation *pluginv1.Action), more ...func(*pluginv1.Project)) *pluginv1.Project {
	evaluation := &pluginv1.Action{
		Name:    "evaluate",
		Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "app.csproj", "-getItem:Compile", "-getResultOutputFile:obj/evaluation.json"}},
		Inputs:  []*pluginv1.Input{wholeRepository(), {Kind: &pluginv1.Input_Output{Output: "fetch"}}},
		Outputs: []*pluginv1.Output{{Path: "obj/evaluation.json"}},
		Tools:   []string{"dotnet"},
		Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{}},
	}
	change(evaluation)
	project := &pluginv1.Project{
		Root: "app", Kind: "dotnet-project", Name: "App", Manifest: "app/app.csproj",
		Requires: []*pluginv1.Requirement{{Coordinate: &pluginv1.Coordinate{Ecosystem: "nuget", Name: "Lib"}, Origin: &pluginv1.Origin{Path: "app/app.csproj", Line: 1}}},
		Actions: []*pluginv1.Action{
			{Name: "fetch", Command: &pluginv1.Command{Arguments: []string{"dotnet", "restore", "--locked-mode"}}, Inputs: []*pluginv1.Input{SourceInput("app.csproj"), SourceInput("packages.lock.json")}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "compile", Observed: true, Command: &pluginv1.Command{Arguments: []string{"dotnet", "build"}}, Inputs: []*pluginv1.Input{wholeRepository()}, Outputs: []*pluginv1.Output{{Path: "bin/"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			evaluation,
		},
	}
	for _, each := range more {
		each(project)
	}
	return project
}

// An evaluation is given the whole repository and what a fetch left, and
// nothing else of what actions leave: what it reads must be there before
// the workspace is planned, with nothing of a build run. Only an
// observed action is given the whole repository, and a fetch reads its
// lock and what restoring reads, never the whole repository. An
// evaluation leaves one file for its own project, beneath it, that it is
// sure to leave, or what it prints, and is given no version; it may
// cover other projects, each once and with a file of its own, and never
// its own project. The controls are the evaluation as a plugin for
// MSBuild declares it, and one of what it prints.
func TestAnEvaluationIsHeldToWhatAnEvaluationIs(t *testing.T) {
	analysis := func(change func(*pluginv1.Action), more ...func(*pluginv1.Project)) *pluginv1.AnalyzeResponse {
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{evaluationProject(change, more...)}}}}
	}
	plain := func(*pluginv1.Action) {}
	covers := func(coverage ...*pluginv1.Coverage) func(*pluginv1.Action) {
		return func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Covers: coverage}}
		}
	}
	for name, c := range map[string]struct {
		project func(*pluginv1.Project)
		says    string
	}{
		"a fetch given the whole repository": {func(p *pluginv1.Project) {
			p.Actions[0].Inputs = []*pluginv1.Input{wholeRepository()}
		}, `the action fetch is given the whole repository: a fetch reads its lock and what restoring from it reads`},
		"the whole repository given an action that is not observed": {func(p *pluginv1.Project) {
			p.Actions[1].Observed = false
		}, `the action compile is given the whole repository and is not observed`},
		"a requirement Analyze says is direct": {func(p *pluginv1.Project) {
			p.Requires[0].Direct = true
		}, `it requires Lib, and says it is direct: that is a Plan's to say`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(plain, c.project)), c.says)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Action)
		says   string
	}{
		"what it prints, and an output": {func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true}}
		}, `the evaluation evaluate leaves what it prints for its project, and declares an output for it`},
		"a pattern excluded": {func(a *pluginv1.Action) {
			a.Inputs[0] = &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Exclude: []string{"**/bin/**"}}}}
		}, `the evaluation evaluate excludes "**/bin/**", which is no directory of the repository written plainly`},
		"covering its own project": {covers(&pluginv1.Coverage{Root: "app", Output: "obj/app.json"}),
			`the evaluation evaluate covers its own project app`},
		"covering what is no directory of the repository": {covers(&pluginv1.Coverage{Root: "../elsewhere", Output: "obj/elsewhere.json"}),
			`the evaluation evaluate covers "../elsewhere", which is no directory of the repository`},
		"covering a project twice": {covers(&pluginv1.Coverage{Root: "lib", Output: "obj/lib.json"}, &pluginv1.Coverage{Root: "lib", Output: "obj/lib2.json"}),
			`the evaluation evaluate covers lib twice`},
		"covering a project with a file it does not leave": {covers(&pluginv1.Coverage{Root: "lib", Output: "obj/lib.json"}),
			`the evaluation evaluate covers lib with "obj/lib.json", which it does not leave`},
		"not given the repository": {func(a *pluginv1.Action) {
			a.Inputs = []*pluginv1.Input{SourceInput("app.csproj"), {Kind: &pluginv1.Input_Output{Output: "fetch"}}}
		}, `the evaluation evaluate is not given the whole repository: a tool that evaluates a project reads wherever its files lead`},
		"nothing left": {func(a *pluginv1.Action) { a.Outputs = nil }, `the evaluation evaluate leaves nothing for its project`},
		"a directory":  {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "obj/"}} }, `the evaluation evaluate leaves the directory "obj/": it leaves files`},
		"in its home": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "~/evaluation.json"}} },
			`the evaluation evaluate leaves "~/evaluation.json" in its home: it leaves files beneath its project`},
		"what it may not leave": {func(a *pluginv1.Action) { a.Outputs[0].Optional = true }, `the evaluation evaluate may not leave "obj/evaluation.json"`},
		"what a compile left": {func(a *pluginv1.Action) {
			a.Inputs = append(a.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Output{Output: "compile"}})
		}, `the evaluation evaluate reads what compile leaves: an evaluation is given the repository and what a fetch left`},
		"what it is handed": {func(a *pluginv1.Action) {
			a.Inputs = append(a.Inputs, DependencyInput(&pluginv1.Coordinate{Ecosystem: "nuget", Name: "Lib"}, ".deps/{name}"))
		}, `the evaluation evaluate reads what its project is handed: an evaluation is given the repository and what a fetch left`},
		"versioned": {func(a *pluginv1.Action) {
			a.Versioned = true
			a.Command.Arguments = append(a.Command.Arguments, "-p:Version={frontseat.version}")
		}, `the action evaluate is versioned, and is an evaluation: only a step of a build is given the version`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(c.change)), c.says)
	}
	for name, change := range map[string]func(*pluginv1.Action){
		"the control: an evaluation that leaves a file": func(*pluginv1.Action) {},
		"the control: an evaluation of what it prints": func(a *pluginv1.Action) {
			a.Outputs = nil
			a.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true}}
		},
	} {
		if err := CheckAnalysis("dotnet", []string{"app"}, analysis(change)); err != nil {
			t.Errorf("%s: refused, %v", name, err)
		}
	}
}

// An action that is kept by what it is seen to read runs on a worker
// that sees what it touches, and reads only files: a fetch and a shared
// fetch reach the network, and a program and what publishes run where
// the daemon is; each that says it is observed is refused by name. The
// control is an observed compile.
func TestOnlyAnActionThatReadsFilesOnAWorkerIsObserved(t *testing.T) {
	observed := func(name string, kind func(*pluginv1.Action)) *pluginv1.Action {
		action := &pluginv1.Action{Name: name, Observed: true, Command: &pluginv1.Command{Arguments: []string{"tool"}}, Outputs: []*pluginv1.Output{{Path: "out/x"}}}
		kind(action)
		return action
	}
	analysis := func(action *pluginv1.Action) *pluginv1.AnalyzeResponse {
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{{Root: "app", Kind: "dotnet-project", Name: "App", Manifest: "app/app.csproj", Actions: []*pluginv1.Action{action}}}}}}
	}
	for name, c := range map[string]struct {
		action *pluginv1.Action
		says   string
	}{
		"a fetch": {observed("fetch", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}} }),
			`the action fetch is observed, and is a fetch: the network is no file`},
		"a shared fetch": {observed("fetch/x", func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}
		}), `the action fetch/x is observed, and is a shared fetch: the network is no file`},
		"a program": {observed("run/app", func(a *pluginv1.Action) {
			a.Outputs = nil
			a.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
		}), `the action run/app is observed, and is a program to run: it runs where the daemon is`},
		"what publishes": {observed("publish", func(a *pluginv1.Action) {
			a.Outputs = nil
			a.Kind = &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}}
		}), `the action publish is observed, and publishes: it runs where the daemon is`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(c.action)), c.says)
	}
	if err := CheckAnalysis("dotnet", []string{"app"}, analysis(observed("compile", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}} }))); err != nil {
		t.Errorf("the control: an observed compile was refused: %v", err)
	}
}
