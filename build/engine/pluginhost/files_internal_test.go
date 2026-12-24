package pluginhost

import (
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// filesAnalysis is the evaluation project (evaluationProject) with its
// compile told an import configuration in its home and a file of its own
// directory, as change leaves the compile, and what leaves the project.
func filesAnalysis(change func(compile *pluginv1.Action), more ...func(*pluginv1.Project)) *pluginv1.AnalyzeResponse {
	project := evaluationProject(func(*pluginv1.Action) {}, more...)
	compile := project.GetActions()[1]
	compile.Files = []*pluginv1.File{
		{Path: "~/compile/importcfg", Content: []byte("packagefile fmt=~/std/fmt.a\n")},
		{Path: "_compile/embedcfg", Content: []byte(`{"Patterns":{},"Files":{}}`)},
	}
	change(compile)
	return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{project}}}}
}

// An action may be told files (Action.files) only where it runs on the
// grid and they are written for it: a build, a package, a check with no
// fix and a shared fetch. Each is a file of its own directory or of its
// home, named once, beneath no other, and none names what the host fills
// of a version. The controls are a build, a package and a check with no
// fix told files, and a check with a fix told none.
func TestOnlyABuildAPackageACheckWithNoFixAndASharedFetchAreToldFiles(t *testing.T) {
	t.Parallel()
	check := func(answer *pluginv1.AnalyzeResponse) error {
		return CheckAnalysis("dotnet", []string{"app"}, answer)
	}
	as := func(kind func(*pluginv1.Action)) func(*pluginv1.Action) { return kind }
	for name, compile := range map[string]func(*pluginv1.Action){
		"a build": func(*pluginv1.Action) {},
		"a package": as(func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Package{Package: &pluginv1.Package{}}
			a.Outputs = []*pluginv1.Output{{Path: "bin/app"}}
		}),
		"a check with no fix": as(func(a *pluginv1.Action) {
			a.Name, a.Outputs = "vet", nil
			a.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{}}
		}),
		"files within the contract's size": func(a *pluginv1.Action) {
			a.Files = []*pluginv1.File{{Path: "importcfg", Content: make([]byte, FilesAtMost)}}
		},
		"files in a directory of their own": func(a *pluginv1.Action) {
			a.Files = []*pluginv1.File{{Path: "~/cfg/a"}, {Path: "~/cfg/b"}}
		},
		"a file beside what it leaves": func(a *pluginv1.Action) {
			a.Files = []*pluginv1.File{{Path: "binary.cfg"}, {Path: "~/bin/cfg"}}
		},
		"a file beside what it exports": func(a *pluginv1.Action) {
			a.Exports = []*pluginv1.Export{{Name: "site", Contents: &pluginv1.Export_Path{Path: "site/"}}}
		},
	} {
		if err := check(filesAnalysis(compile)); err != nil {
			t.Errorf("%s told files was refused: %v", name, err)
		}
	}
	// The control for a fix: a check with a fix, told no file.
	if err := check(filesAnalysis(func(a *pluginv1.Action) {
		a.Name, a.Outputs, a.Files = "format", nil, nil
		a.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"gofmt", "-w", "."}}, Rewrites: []string{"**/*.go"}}}
	})); err != nil {
		t.Errorf("a check with a fix and no files was refused: %v", err)
	}
	for name, compile := range map[string]func(*pluginv1.Action){
		"a test told files": func(a *pluginv1.Action) {
			a.Name, a.Outputs = "test", nil
			a.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
		},
		"a fetch told files": func(a *pluginv1.Action) {
			a.Name, a.Inputs = "download", []*pluginv1.Input{SourceInput("app.csproj")}
			a.Outputs = []*pluginv1.Output{{Path: "~/.nuget/more/"}}
			a.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}
		},
		"a program told files": func(a *pluginv1.Action) {
			a.Name, a.Outputs = "run/app", nil
			a.Inputs = []*pluginv1.Input{{Kind: &pluginv1.Input_Output{Output: "~/bin/app"}}}
			a.Command = &pluginv1.Command{Arguments: []string{"~/bin/app"}}
			a.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
		},
		"a check with a fix told files": func(a *pluginv1.Action) {
			a.Name, a.Outputs = "format", nil
			a.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"gofmt", "-w", "."}}, Rewrites: []string{"**/*.go"}}}
		},
		"a file above its directory":     func(a *pluginv1.Action) { a.Files[1].Path = "../importcfg" },
		"a file by its full path":        func(a *pluginv1.Action) { a.Files[1].Path = "/importcfg" },
		"a file with no name":            func(a *pluginv1.Action) { a.Files[1].Path = "" },
		"a file that is its directory":   func(a *pluginv1.Action) { a.Files[1].Path = "." },
		"a file above its home":          func(a *pluginv1.Action) { a.Files[0].Path = "~/../importcfg" },
		"a file that is its home":        func(a *pluginv1.Action) { a.Files[0].Path = "~/" },
		"a file where the host hands":    func(a *pluginv1.Action) { a.Files[1].Path = ".frontseat/go/x" },
		"one file twice":                 func(a *pluginv1.Action) { a.Files[1].Path = "~/./compile/importcfg" },
		"a file beneath another":         func(a *pluginv1.Action) { a.Files[1].Path = "~/compile/importcfg/x" },
		"a file that names the version":  func(a *pluginv1.Action) { a.Files[1].Content = []byte("-X main.version={frontseat.version}") },
		"files larger than the contract": func(a *pluginv1.Action) { a.Files[1].Content = make([]byte, FilesAtMost) },
		"a file spelled as its home is":  func(a *pluginv1.Action) { a.Files[1].Path = "./~/compile/other" },
		"a file where it leaves":         func(a *pluginv1.Action) { a.Files[1].Path = "bin/cfg" },
		"a file above what it leaves":    func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "_compile/embedcfg/out"}} },
		"a file where it exports": func(a *pluginv1.Action) {
			a.Exports = []*pluginv1.Export{{Name: "site", Contents: &pluginv1.Export_Path{Path: "_compile/"}}}
		},
	} {
		if err := check(filesAnalysis(compile)); err == nil {
			t.Errorf("%s was not refused", name)
		} else if !strings.Contains(err.Error(), "given") && !strings.Contains(err.Error(), "version") {
			t.Errorf("%s was refused, and not for its files: %v", name, err)
		}
	}
}

// A shared build is told no files: it runs its command, alone, and
// what makes it differ is said in its command. The control is the same
// shared build told none.
func TestASharedBuildIsToldNoFiles(t *testing.T) {
	t.Parallel()
	shared := func(files []*pluginv1.File) *pluginv1.AnalyzeResponse {
		return filesAnalysis(func(*pluginv1.Action) {}, func(p *pluginv1.Project) {
			p.Actions = append(p.Actions, &pluginv1.Action{
				Name: "compile/std", Command: &pluginv1.Command{Arguments: []string{"go", "build", "std"}}, Tools: []string{"go"},
				Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}}, Files: files,
				Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
			})
		})
	}
	if err := CheckAnalysis("dotnet", []string{"app"}, shared(nil)); err != nil {
		t.Fatalf("a shared build told no files was refused, so this test proves nothing: %v", err)
	}
	if err := CheckAnalysis("dotnet", []string{"app"}, shared([]*pluginv1.File{{Path: "~/flags"}})); err == nil || !strings.Contains(err.Error(), "files") {
		t.Errorf("a shared build told files was not refused for them: %v", err)
	}
}

// An evaluation's tool may fill a directory of its project for its Plan
// (Evaluate.directory): a plain directory beneath the project, never in
// its home, and neither where its result or an output is nor above or
// beneath either; with the patterns of the files of it Plan is given
// (Evaluate.files), each of files beneath it, and none without one. The
// controls are a directory beside its result file and one beside a
// result it prints, each with a pattern.
func TestAnEvaluationFillsADirectoryOfItsProjectForItsPlan(t *testing.T) {
	t.Parallel()
	analysis := func(directory string, change ...func(*pluginv1.Action)) *pluginv1.AnalyzeResponse {
		return &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{evaluationProject(func(a *pluginv1.Action) {
			a.GetEvaluate().Directory = directory
			if directory != "" {
				a.GetEvaluate().Files = []string{"**/*-d"}
			}
			for _, each := range change {
				each(a)
			}
		})}}}}
	}
	check := func(answer *pluginv1.AnalyzeResponse) error {
		return CheckAnalysis("dotnet", []string{"app"}, answer)
	}
	if err := check(analysis("_evaluated")); err != nil {
		t.Errorf("a directory beside the result's file was refused: %v", err)
	}
	if err := check(analysis("obj/cache", func(a *pluginv1.Action) {
		a.GetEvaluate().Result = &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	})); err != nil {
		t.Errorf("a directory beside a result it prints was refused: %v", err)
	}
	for name, directory := range map[string]string{
		"in its home":                     "~/cache",
		"above its project":               "../cache",
		"by its full path":                "/cache",
		"its project itself":              ".",
		"written with a slash at its end": "_evaluated/",
		"written otherwise":               "a/../_evaluated",
		"where its result is":             "obj/evaluation.json",
		"above its result":                "obj",
	} {
		if err := check(analysis(directory)); err == nil {
			t.Errorf("a directory %s (%q) was not refused", name, directory)
		}
	}
	for name, files := range map[string][]string{
		"no pattern":                 nil,
		"a pattern above it":         {"../*-d"},
		"a pattern of no language's": {"a/***"},
		"a pattern by a full path":   {"/a/*-d"},
	} {
		if err := check(analysis("_evaluated", func(a *pluginv1.Action) { a.GetEvaluate().Files = files })); err == nil {
			t.Errorf("a directory given its Plan with %s (%q) was not refused", name, files)
		}
	}
	if err := check(analysis("", func(a *pluginv1.Action) { a.GetEvaluate().Files = []string{"**/*-d"} })); err == nil {
		t.Error("patterns of a directory that is not filled were not refused")
	}
	covered := func(a *pluginv1.Action) {
		a.Outputs = []*pluginv1.Output{{Path: "obj/lib.json"}}
		a.GetEvaluate().Covers = []*pluginv1.Coverage{{Root: "lib", Output: "obj/lib.json"}}
	}
	if err := check(analysis("obj", covered)); err == nil {
		t.Error("a directory above what it leaves for a project it covers was not refused")
	}
}

func TestAFreshFetchCanReadAGeneratedManifest(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		action := &pluginv1.Action{Name: "fetch/audit", Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{Fresh: fresh}}, Files: []*pluginv1.File{{Path: "audit.csproj"}}}
		if _, err := checkFiles(action); (err == nil) != fresh {
			t.Fatalf("fresh=%t, generated manifest error: %v", fresh, err)
		}
		action.Files[0].Path = "../audit.csproj"
		if _, err := checkFiles(action); err == nil {
			t.Fatal("accepted a generated file outside the project")
		}
	}
}
