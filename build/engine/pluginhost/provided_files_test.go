package pluginhost_test

import (
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// handing is a project that hands over the files named with what it
// provides, beside what an input set of it selects.
func handing(files ...string) *pluginv1.Project {
	return &pluginv1.Project{
		Root: "app", Kind: "evaluating-project", Name: "app", Manifest: "app/evaluating.txt",
		InputSets: []*pluginv1.InputSet{{Name: "module", Inputs: []*pluginv1.Input{pluginhost.SourceInput("**")}}},
		Provides:  []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "evaluating", Name: "app"}, Sources: "module", Files: files}},
	}
}

// A Plan that replaces what its project provides may hand files of it by
// name, written plainly, beneath a directory whose name begins with a
// dot too, and a name is a name, whatever characters it holds; each that
// is no plain path of the project is refused by name: one that leads up
// or is written two ways, the project itself, and what is closed. The
// control is a plain file.
func TestAPlanHandsFilesOfItsProjectWrittenPlainlyAndNoOther(t *testing.T) {
	t.Parallel()
	replacing := func(files ...string) error {
		project := handing(files...)
		_, err := pluginhost.CheckPlan("evaluating", handing(), planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Replace{Replace: &pluginv1.ProjectInterface{Provides: project.GetProvides()}}}))
		return err
	}
	for _, plain := range []string{".well-known/x.json", "static/.h/s.txt", "a[1]{b}.txt", "*.json", "!x"} {
		if err := replacing(plain); err != nil {
			t.Errorf("the control: %q was refused: %v", plain, err)
		}
	}
	for _, refused := range []string{"../x.json", "a/../x.json", "./x.json", "a//x.json", ".", "", "/x.json", ".git/config", "a/.frontseat/x", "x/"} {
		err := replacing(refused)
		if err == nil || !strings.Contains(err.Error(), "which is not a plain path of a file of the project") {
			t.Errorf("%q: %v, want it refused by name", refused, err)
		}
	}
}

// Analyze knows no file a project hands by name: its tool has not been
// asked. A provision of Analyze's that names one is refused by name; the
// control is the same project naming none.
func TestAnAnalysisThatHandsFilesByNameIsRefused(t *testing.T) {
	t.Parallel()
	analyzed := func(project *pluginv1.Project) error {
		return pluginhost.CheckAnalysis("evaluating", []string{"app"}, &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{project}}}})
	}
	if err := analyzed(handing()); err != nil {
		t.Fatalf("the control: %v", err)
	}
	err := analyzed(handing(".well-known/x.json"))
	if err == nil || !strings.Contains(err.Error(), "Analyze says files it hands over with app, which only a Plan says, as it keeps or replaces what it provides") {
		t.Errorf("%v, want it refused by name", err)
	}
}

// A pattern of every file (source_all) selects as it is written; what it
// would leave out is written as a source pattern after it, and one
// written to exclude is refused by name. The control is the same
// pattern written to select.
func TestAPatternOfEveryFileExcludesNothing(t *testing.T) {
	t.Parallel()
	analyzed := func(all string) error {
		project := handing()
		project.InputSets[0].Inputs = []*pluginv1.Input{{Kind: &pluginv1.Input_SourceAll{SourceAll: all}}, pluginhost.SourceInput("!vendor/**")}
		return pluginhost.CheckAnalysis("evaluating", []string{"app"}, &pluginv1.AnalyzeResponse{Analyses: []*pluginv1.Analysis{{Root: "app", Projects: []*pluginv1.Project{project}}}})
	}
	if err := analyzed("**"); err != nil {
		t.Fatalf("the control: %v", err)
	}
	err := analyzed("!.cache/**")
	if err == nil || !strings.Contains(err.Error(), "among the patterns of every file, which take nothing out") {
		t.Errorf("%v, want it refused by name", err)
	}
	for _, wrong := range []string{"../x/**", "/all:**", "a//b"} {
		if err := analyzed(wrong); err == nil || !strings.Contains(err.Error(), "which is not a pattern of files beneath the project") {
			t.Errorf("%q: %v, want it refused as no pattern", wrong, err)
		}
	}
}

// keeping is a Plan that keeps what Analyze said of its project, and
// hands these files with what of it provides the coordinate names.
func keeping(name string, files ...string) *pluginv1.PlanResponse {
	return planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{Files: []*pluginv1.HandedFiles{{Coordinate: &pluginv1.Coordinate{Ecosystem: "evaluating", Name: name}, Files: files}}}}})
}

// A Plan that keeps what Analyze said of its project may hand more of
// its files beside what it provides, so that nothing Analyze said is
// said again: the provision of the coordinate it names hands them, held
// as a replacing Plan's are, and Analyze's provision is as it was. The
// controls are a Keep that hands nothing, whose provision hands no file,
// and a file that is no plain path, refused as a replacing Plan's is.
func TestAPlanThatKeepsItsInterfaceHandsFilesBesideWhatItProvides(t *testing.T) {
	t.Parallel()
	analyzed := handing()
	kept, err := pluginhost.CheckPlan("evaluating", analyzed, keeping("app", ".well-known/x.json"))
	if err != nil {
		t.Fatal(err)
	}
	if files := kept.GetProvides()[0].GetFiles(); len(files) != 1 || files[0] != ".well-known/x.json" || kept.GetProvides()[0].GetSources() != "module" {
		t.Errorf("the kept provision hands %v of %q; want .well-known/x.json beside the module", files, kept.GetProvides()[0].GetSources())
	}
	if len(analyzed.GetProvides()[0].GetFiles()) != 0 {
		t.Errorf("Analyze's provision now hands %v; want it as Analyze said it", analyzed.GetProvides()[0].GetFiles())
	}
	plain, err := pluginhost.CheckPlan("evaluating", handing(), planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}}))
	if err != nil || len(plain.GetProvides()[0].GetFiles()) != 0 {
		t.Errorf("the control: a Keep that hands nothing: %v, files %v", err, plain.GetProvides()[0].GetFiles())
	}
	if _, err := pluginhost.CheckPlan("evaluating", handing(), keeping("app", "../x.json")); err == nil || !strings.Contains(err.Error(), "which is not a plain path of a file of the project") {
		t.Errorf("the control: a kept file that leads up: %v, want it refused by name", err)
	}
}

// A Plan that keeps what Analyze said hands files only with what the
// project provides: a coordinate it does not provide is refused by name.
// The control is the coordinate it does provide.
func TestAKeepThatHandsFilesWithWhatTheProjectDoesNotProvideIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := pluginhost.CheckPlan("evaluating", handing(), keeping("app", "x.json")); err != nil {
		t.Fatalf("the control: %v", err)
	}
	_, err := pluginhost.CheckPlan("evaluating", handing(), keeping("other", "x.json"))
	if err == nil || !strings.Contains(err.Error(), "it keeps what Analyze said and hands files over with evaluating:other, which the project does not provide") {
		t.Errorf("%v, want it refused by name", err)
	}
}
