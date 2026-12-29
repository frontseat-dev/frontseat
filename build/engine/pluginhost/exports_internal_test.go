package pluginhost

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// exporting is a project whose compile exports site/dist/ and what its
// report names within out/, and provides both, beside a deploy that
// reads the first: sound, as checkProject holds a project.
func exporting() *pluginv1.Project {
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	return &pluginv1.Project{
		Root: "app", Name: "app", Kind: "app", Manifest: "app/app.txt",
		Provides: []*pluginv1.Provision{{
			Coordinate: &pluginv1.Coordinate{Ecosystem: "e", Name: "app"},
			Exports:    []*pluginv1.ExportRef{{Action: "compile", Export: "site"}, {Action: "compile", Export: "bundle"}},
		}},
		Actions: []*pluginv1.Action{{
			Name: "compile", Command: &pluginv1.Command{Arguments: []string{"make"}},
			Inputs:  []*pluginv1.Input{SourceInput("src/**")},
			Outputs: []*pluginv1.Output{{Path: "out/"}, {Path: "make.log"}},
			Exports: []*pluginv1.Export{
				{Name: "site", Contents: &pluginv1.Export_Path{Path: "site/dist/"}},
				{Name: "bundle", Contents: &pluginv1.Export_Reported{Reported: &pluginv1.ReportedExport{Report: stdout, Within: "out/"}}},
			},
			Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		}, {
			Name: "deploy", Command: &pluginv1.Command{Arguments: []string{"deploy"}},
			Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Export{Export: &pluginv1.ExportRef{Action: "compile", Export: "site"}}}},
			Kind:   &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		}},
	}
}

// What a project's actions export, and what it and they name of an
// export, is held to the contract, each refused by name: an export of a
// kind that exports nothing, a name that is no name or is said twice, a
// path that is no plain path beneath the project or is an output too, a
// report that is no plain file, a directory a report is within that is
// no directory the action is sure to leave or holds another place the
// action leaves, an export that says neither a path nor a report, a read
// or a provision of an export no finite action exports, and an
// evaluation given an export. The control is the sound project.
func TestWhatAProjectExportsIsHeldToTheContract(t *testing.T) {
	t.Parallel()
	if err := checkProject("p", "", exporting(), map[string]bool{}); err != nil {
		t.Fatalf("the control: a sound project that exports was refused: %v", err)
	}
	compile := func(p *pluginv1.Project) *pluginv1.Action { return p.GetActions()[0] }
	site := func(p *pluginv1.Project) *pluginv1.Export { return compile(p).GetExports()[0] }
	bundle := func(p *pluginv1.Project) *pluginv1.ReportedExport { return compile(p).GetExports()[1].GetReported() }
	for name, c := range map[string]struct {
		change func(*pluginv1.Project)
		says   string
	}{
		"an export of a test":      {func(p *pluginv1.Project) { compile(p).Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}} }, "only a build and a package export"},
		"a name that is no name":   {func(p *pluginv1.Project) { site(p).Name = "Site" }, "is not lower-case words"},
		"a name said twice":        {func(p *pluginv1.Project) { compile(p).GetExports()[1].Name = "site" }, "which its project exports already"},
		"a path in its home":       {func(p *pluginv1.Project) { site(p).Contents = &pluginv1.Export_Path{Path: "~/dist/"} }, "not a plain path beneath the project"},
		"a path above it":          {func(p *pluginv1.Project) { site(p).Contents = &pluginv1.Export_Path{Path: "../dist/"} }, "not a plain path beneath the project"},
		"a path that is an output": {func(p *pluginv1.Project) { site(p).Contents = &pluginv1.Export_Path{Path: "make.log"} }, "which is one of its outputs"},
		"a report that is no plain file": {func(p *pluginv1.Project) {
			bundle(p).Report = &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "../r.txt"}}
		}, "not a plain file beneath the project"},
		"a report that is an output": {func(p *pluginv1.Project) {
			bundle(p).Report = &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "make.log"}}
		}, "which is one of its outputs"},
		"a report that says nothing": {func(p *pluginv1.Project) { bundle(p).Report = &pluginv1.ResultSource{} }, "says neither a file nor its standard output"},
		"within no output":           {func(p *pluginv1.Project) { bundle(p).Within = "elsewhere/" }, "no directory it is sure to leave"},
		"within an optional output":  {func(p *pluginv1.Project) { compile(p).GetOutputs()[0].Optional = true }, "no directory it is sure to leave"},
		"within a file":              {func(p *pluginv1.Project) { bundle(p).Within = "make.log" }, "no directory it is sure to leave"},
		"within what holds another place it leaves": {func(p *pluginv1.Project) {
			compile(p).Outputs = append(compile(p).Outputs, &pluginv1.Output{Path: "out/extra.txt"})
		}, "the directory is the export's alone"},
		"within what holds a path it exports": {func(p *pluginv1.Project) { site(p).Contents = &pluginv1.Export_Path{Path: "out/site/"} }, "the directory is the export's alone"},
		"neither a path nor a report":         {func(p *pluginv1.Project) { site(p).Contents = nil }, "says neither a path nor what a report names"},
		"a read of an export none exports": {func(p *pluginv1.Project) {
			p.GetActions()[1].GetInputs()[0].GetExport().Export = "other"
		}, "which no finite action of its project exports"},
		"a read of an export of an action that is none": {func(p *pluginv1.Project) {
			p.GetActions()[1].GetInputs()[0].GetExport().Action = "nothing"
		}, "which no finite action of its project exports"},
		"a provision of an export none exports": {func(p *pluginv1.Project) { p.GetProvides()[0].GetExports()[0].Export = "other" }, "it provides the export other of compile"},
		"an evaluation given an export": {func(p *pluginv1.Project) {
			p.Actions = append(p.Actions, &pluginv1.Action{
				Name: "evaluate", Command: &pluginv1.Command{Arguments: []string{"tool"}},
				Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, proto.CloneOf(p.GetActions()[1].GetInputs()[0])},
				Kind:   &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "e.txt"}}}},
			})
		}, "reads what compile exports: an evaluation is given the repository and what a fetch left"},
	} {
		project := exporting()
		c.change(project)
		if err := checkProject("p", "", project, map[string]bool{}); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it refused saying %q", name, err, c.says)
		}
	}
}

// Where an export sits is one place however it or what names it is
// spelled: an export of dist/ is the export at dist, and a reported
// export within out/ is reported at out. The controls: a place beside
// it and beneath it, which no export sits at, and an export of a path,
// which is not reported.
func TestAnExportIsFoundAtItsPlaceHoweverItIsSpelled(t *testing.T) {
	t.Parallel()
	action := &pluginv1.Action{Exports: []*pluginv1.Export{
		{Name: "site", Contents: &pluginv1.Export_Path{Path: "dist/"}},
		{Name: "bundle", Contents: &pluginv1.Export_Reported{Reported: &pluginv1.ReportedExport{Within: "out/"}}},
	}}
	for place, want := range map[string]string{"dist": "site", "dist/": "site", "./dist": "site", "out": "bundle", "out/": "bundle", "dist/x": "", "distant": "", "": ""} {
		if got := ExportAt(action, place).GetName(); got != want {
			t.Errorf("the export at %q is %q, want %q", place, got, want)
		}
	}
	if !Reported(action, "out") || !Reported(action, "out/") || Reported(action, "dist") {
		t.Error("a reported export is not said reported at its place however it is spelled, or an export of a path is")
	}
}

func TestDepfilesArePrivateBuildReports(t *testing.T) {
	for _, tc := range []struct {
		file, target string
		valid        bool
	}{
		{"obj/main.d", "obj/main", true}, {"../bad", "obj/main", false}, {"obj/main.d", "../bad", false}, {"make.log", "obj/main", false}, {"obj/main.d", "obj/main.d", false}, {"out/report.d", "obj/main", false},
	} {
		project := exporting()
		a := project.Actions[0]
		a.Depfiles = []*pluginv1.Depfile{{File: tc.file, Target: tc.target}}
		err := checkProject("p", "", project, map[string]bool{})
		if (err == nil) != tc.valid {
			t.Errorf("%v: %v", tc, err)
		}
		if tc.valid && !slices.Contains(ResultFiles(a), tc.file) {
			t.Error("not collected")
		}
	}
}

func TestNativeReportsAreBounded(t *testing.T) {
	p := exporting()
	a := p.Actions[0]
	for i := range 65 {
		a.Depfiles = append(a.Depfiles, &pluginv1.Depfile{File: fmt.Sprintf("obj/%d.d", i), Target: fmt.Sprintf("obj/%d", i)})
	}
	if err := checkProject("p", "", p, map[string]bool{}); err == nil {
		t.Fatal("accepted more than 64 reports")
	}
	a.Depfiles = a.Depfiles[:64]
	if err := checkProject("p", "", p, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
}

func TestResourceEstimatesRequireCPUAndMemory(t *testing.T) {
	for _, tc := range []struct {
		cpu    uint32
		memory uint64
		valid  bool
	}{
		{2, 1 << 30, true}, {0, 1 << 30, false}, {1, 0, false}, {1, 1 << 63, false},
	} {
		p := exporting()
		p.Actions[0].Resources = &pluginv1.ActionResources{Cpu: tc.cpu, MemoryBytes: tc.memory}
		if err := checkProject("p", "", p, map[string]bool{}); (err == nil) != tc.valid {
			t.Errorf("%v: %v", tc, err)
		}
	}
}
