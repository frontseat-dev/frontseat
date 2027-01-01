package pluginhost

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// wholeRepository is the input of the whole repository.
func wholeRepository() *pluginv1.Input {
	return &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}
}

// evaluationProject is a project with a fetch of its lock, a compile
// given the whole repository and an evaluation given the whole
// repository and what the fetch left, as change leaves the evaluation
// and more the project.
func evaluationProject(change func(evaluation *pluginv1.Action), more ...func(*pluginv1.Project)) *pluginv1.Project {
	evaluation := &pluginv1.Action{
		Name:    "evaluate",
		Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "app.csproj", "-getItem:Compile", "-getResultOutputFile:obj/evaluation.json"}},
		Inputs:  []*pluginv1.Input{wholeRepository(), {Kind: &pluginv1.Input_Output{Output: "fetch"}}},
		Tools:   []string{"dotnet"},
		Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultFile("obj/evaluation.json")}},
	}
	change(evaluation)
	project := &pluginv1.Project{
		Root: "app", Kind: "dotnet-project", Name: "App", Manifest: "app/app.csproj",
		Requires: []*pluginv1.Requirement{{Coordinate: &pluginv1.Coordinate{Ecosystem: "nuget", Name: "Lib"}, Origin: &pluginv1.Origin{Path: "app/app.csproj", Line: 1}}},
		Actions: []*pluginv1.Action{
			{Name: "fetch", Command: &pluginv1.Command{Arguments: []string{"dotnet", "restore", "--locked-mode"}}, Inputs: []*pluginv1.Input{SourceInput("app.csproj"), SourceInput("packages.lock.json")}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"dotnet", "build"}}, Inputs: []*pluginv1.Input{wholeRepository()}, Outputs: []*pluginv1.Output{{Path: "bin/"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			evaluation,
		},
	}
	for _, each := range more {
		each(project)
	}
	return project
}

// An evaluation is given the whole repository, or its project's own
// directory, what a fetch left and what one coordinate its project
// requires hands, and nothing else of what actions leave: what it reads
// must be there before the workspace is planned. One given neither the
// repository nor its directory is refused by name. A fetch reads its lock and what restoring reads, never the
// whole repository. An evaluation says where its result is, a file
// beneath its project that is none of its outputs or what it prints, and
// is given no version; it may cover other projects, each once and with a
// file of its own, and never its own project. The controls are the
// evaluation as a plugin for MSBuild declares it, one of what it prints,
// one handed what one coordinate names, and one given its project's own
// directory less the project nested in it.
func TestAnEvaluationIsHeldToWhatAnEvaluationIs(t *testing.T) {
	t.Parallel()
	analysis := func(change func(*pluginv1.Action), more ...func(*pluginv1.Project)) *pluginv1.AnalyzeResponse {
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{evaluationProject(change, more...)}}}}
	}
	plain := func(*pluginv1.Action) {}
	covers := func(coverage ...*pluginv1.Coverage) func(*pluginv1.Action) {
		return func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultFile("obj/evaluation.json"), Covers: coverage}}
		}
	}
	for name, c := range map[string]struct {
		project func(*pluginv1.Project)
		says    string
	}{
		"a fetch given the whole repository": {func(p *pluginv1.Project) {
			p.Actions[0].Inputs = []*pluginv1.Input{wholeRepository()}
		}, `the action fetch is given the whole repository: a fetch reads its lock and what restoring from it reads`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(plain, c.project)), c.says)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Action)
		says   string
	}{
		"covering its own project": {covers(&pluginv1.Coverage{Root: "app", Output: "obj/app.json"}),
			`the evaluation evaluate covers its own project app`},
		"covering what is no directory of the repository": {covers(&pluginv1.Coverage{Root: "../elsewhere", Output: "obj/elsewhere.json"}),
			`the evaluation evaluate covers "../elsewhere", which is no directory of the repository`},
		"covering a project twice": {covers(&pluginv1.Coverage{Root: "lib", Output: "obj/lib.json"}, &pluginv1.Coverage{Root: "lib", Output: "obj/lib2.json"}),
			`the evaluation evaluate covers lib twice`},
		"covering a project with a file it does not leave": {covers(&pluginv1.Coverage{Root: "lib", Output: "obj/lib.json"}),
			`the evaluation evaluate covers lib with "obj/lib.json", which it does not leave`},
		"given neither the repository nor its project": {func(a *pluginv1.Action) {
			a.Inputs = []*pluginv1.Input{{Kind: &pluginv1.Input_Output{Output: "fetch"}}}
		}, `the evaluation evaluate is given neither the whole repository nor its project's own directory`},
		"no result": {func(a *pluginv1.Action) { a.GetEvaluate().Result = nil }, `the evaluation evaluate says nowhere its result is: a file it writes, or its standard output`},
		"a result that is a directory": {func(a *pluginv1.Action) { a.GetEvaluate().Result = resultFile("obj/") },
			`the evaluation evaluate's result says "obj/", which is not a plain file beneath the project`},
		"a result in its home": {func(a *pluginv1.Action) { a.GetEvaluate().Result = resultFile("~/evaluation.json") },
			`the evaluation evaluate's result says "~/evaluation.json", which is not a plain file beneath the project`},
		"its result as an output": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "obj/evaluation.json"}} },
			`the evaluation evaluate's result says "obj/evaluation.json", which is one of its outputs`},
		"an output for no project it covers": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "obj/other.json"}} },
			`the evaluation evaluate leaves "obj/other.json", which is for no project it covers: what it says of its own project is its result`},
		"a directory": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "obj/"}} }, `the evaluation evaluate leaves the directory "obj/": it leaves files`},
		"in its home": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "~/lib.json"}} },
			`the evaluation evaluate leaves "~/lib.json" in its home: it leaves files beneath its project`},
		"what it may not leave": {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "obj/lib.json", Optional: true}} }, `the evaluation evaluate may not leave "obj/lib.json"`},
		"what a compile left": {func(a *pluginv1.Action) {
			a.Inputs = append(a.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Output{Output: "compile"}})
		}, `the evaluation evaluate reads what compile leaves: an evaluation is given the repository and what a fetch left`},
		"all it is handed": {func(a *pluginv1.Action) {
			a.Inputs = append(a.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_All{All: &pluginv1.AllRequirements{}}, Into: ".deps/{name}"}}})
		}, `the evaluation evaluate reads all its project is handed: an evaluation is handed what one coordinate its project requires names`},
		"versioned": {func(a *pluginv1.Action) {
			a.Versioned = true
			a.Command.Arguments = append(a.Command.Arguments, "-p:Version={frontseat.version}")
		}, `the action evaluate is versioned, and is an evaluation: only a step of a build is given the version`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(c.change)), c.says)
	}
	installation := &pluginv1.Coordinate{Ecosystem: "javascript-install", Name: "web"}
	requiring := func(p *pluginv1.Project) {
		p.Requires = append(p.Requires, &pluginv1.Requirement{Coordinate: installation, Origin: &pluginv1.Origin{Path: p.GetManifest(), Line: 1}})
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Action)
		more   []func(*pluginv1.Project)
	}{
		"the control: an evaluation whose result is a file": {change: func(*pluginv1.Action) {}},
		"the control: an evaluation given its project's own directory": {change: func(a *pluginv1.Action) {
			a.Inputs = []*pluginv1.Input{SourceInput("**"), SourceInput("!inner/**"), {Kind: &pluginv1.Input_Output{Output: "fetch"}}}
		}},
		"the control: an evaluation whose result is what it prints": {change: func(a *pluginv1.Action) {
			a.GetEvaluate().Result = &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
		}},
		"the control: an evaluation that covers a project with a file of its own": {change: func(a *pluginv1.Action) {
			a.Outputs = []*pluginv1.Output{{Path: "obj/lib.json"}}
			a.GetEvaluate().Covers = []*pluginv1.Coverage{{Root: "lib", Output: "obj/lib.json"}}
		}},
		"the control: an evaluation handed what one coordinate its project requires names": {change: func(a *pluginv1.Action) {
			a.Inputs = append(a.Inputs, DependencyInput(installation, "{root}"))
		}, more: []func(*pluginv1.Project){requiring}},
	} {
		if err := CheckAnalysis("dotnet", []string{"app"}, analysis(c.change, c.more...)); err != nil {
			t.Errorf("%s: refused, %v", name, err)
		}
	}
}

// An action given the whole repository is kept by what its worker sees
// it read, and reads only files there: a fetch and a shared fetch reach
// the network, and a program and what publishes run where the daemon
// is; each given the whole repository is refused by name, and so is an
// action given it twice, or saying it reads of it what is no pattern of
// its files. The control is a compile given it, saying what it reads.
func TestOnlyAnActionThatReadsFilesOnAWorkerIsGivenTheWholeRepository(t *testing.T) {
	t.Parallel()
	given := func(name string, kind func(*pluginv1.Action)) *pluginv1.Action {
		action := &pluginv1.Action{Name: name, Inputs: []*pluginv1.Input{wholeRepository()}, Command: &pluginv1.Command{Arguments: []string{"tool"}}, Outputs: []*pluginv1.Output{{Path: "out/x"}}}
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
		"a fetch": {given("fetch", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}} }),
			`the action fetch is given the whole repository: a fetch reads its lock and what restoring from it reads`},
		"a program": {given("run/app", func(a *pluginv1.Action) {
			a.Outputs = nil
			a.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
		}), `the action run/app is given the whole repository, and is a program to run: it runs where the daemon is`},
		"what publishes": {given("publish", func(a *pluginv1.Action) {
			a.Outputs = nil
			a.Kind = &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}}
		}), `the action publish is given the whole repository, and publishes: it runs where the daemon is`},
		"given twice": {given("compile", func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
			a.Inputs = append(a.Inputs, wholeRepository())
		}), `the action compile is given the whole repository twice`},
		"no positive selection": {given("compile", func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
			a.Inputs[0].GetRepository().OnlyReads = true
			a.Inputs[0].GetRepository().Reads = []string{"!shared/**"}
		}), "only_reads requires a positive repository pattern"},
		"what it reads is no pattern": {given("compile", func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
			a.Inputs[0].GetRepository().Reads = []string{"../shared/**"}
		}), `the action compile says it reads of the whole repository what is no pattern of its files (entry 1 of its reads)`},
	} {
		refusedAs(t, name, CheckAnalysis("dotnet", []string{"app"}, analysis(c.action)), c.says)
	}
	if err := CheckAnalysis("dotnet", []string{"app"}, analysis(given("compile", func(a *pluginv1.Action) {
		a.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
		a.Inputs[0].GetRepository().OnlyReads = true
		a.Inputs[0].GetRepository().Reads = []string{"shared/**"}
	}))); err != nil {
		t.Errorf("the control: a compile given the whole repository was refused: %v", err)
	}
}

// resultFile is a result source of a file beneath the project.
func resultFile(at string) *pluginv1.ResultSource {
	return &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: at}}
}

// What a shared build leaves is read by its name alone, as the plan
// resolves it: an evaluation that reads a place a fetch leaves is given
// what the fetch left, though a shared build declared before the fetch
// leaves the same place. The control is the shared build read by its
// name, which is no fetch's and is refused.
func TestAnEvaluationReadsWhatAFetchLeavesThoughASharedBuildLeavesThereToo(t *testing.T) {
	t.Parallel()
	sharing := func(p *pluginv1.Project) {
		shared := &pluginv1.Action{
			Name:    "compile/std",
			Kind:    &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
			Command: &pluginv1.Command{Arguments: []string{"dotnet", "build"}},
			Tools:   []string{"dotnet"},
			Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/"}},
		}
		p.Actions = append([]*pluginv1.Action{shared}, p.Actions...)
	}
	analysis := func(read string) *pluginv1.AnalyzeResponse {
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{evaluationProject(func(a *pluginv1.Action) {
			a.Inputs = []*pluginv1.Input{wholeRepository(), {Kind: &pluginv1.Input_Output{Output: read}}}
		}, sharing)}}}}
	}
	if err := CheckAnalysis("dotnet", []string{"app"}, analysis("~/.nuget/packages/")); err != nil {
		t.Errorf("an evaluation that reads the place a fetch leaves was refused: %v", err)
	}
	refusedAs(t, "the control: the shared build by its name", CheckAnalysis("dotnet", []string{"app"}, analysis("compile/std")),
		`the evaluation evaluate reads what compile/std leaves: an evaluation is given the repository and what a fetch left`)
}

func TestSelectedEvaluationNamesAnActionOfItsProject(t *testing.T) {
	for _, tc := range []struct {
		names []string
		valid bool
	}{
		{[]string{"compile"}, true},
		{[]string{"unknown"}, false},
		{[]string{"compile", "compile"}, false},
		{[]string{"evaluate"}, false},
		{[]string{"fetch"}, false},
	} {
		project := evaluationProject(func(a *pluginv1.Action) {
			a.GetEvaluate().WhenSelected = tc.names
		})
		err := checkEvaluation(project, project.Actions[2])
		if (err == nil) != tc.valid {
			t.Errorf("when_selected %v: %v", tc.names, err)
		}
	}
}
