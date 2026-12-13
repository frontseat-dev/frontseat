package evaluate

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// compileOf is the compile a plugin declares of the package at web,
// running arguments and leaving outputs, each "path" or "path?" where it
// is optional.
func compileOf(plugin string, arguments []string, input string, outputs ...string) plan.Action {
	declared := &pluginv1.Action{
		Name:    "compile",
		Command: &pluginv1.Command{Arguments: arguments},
		Inputs:  []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: input}}},
		Tools:   []string{plugin + "-tool"},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	}
	for _, output := range outputs {
		optional := output[len(output)-1] == '?'
		if optional {
			output = output[:len(output)-1]
		}
		declared.Outputs = append(declared.Outputs, &pluginv1.Output{Path: output, Optional: optional})
	}
	return plan.Action{
		Label:       model.Label{Path: "repo/web", Plugin: plugin, Name: "compile"},
		Repository:  "repo",
		ProjectRoot: "web",
		Declared:    declared,
	}
}

// The compiles plugins each declare of one project running one command,
// `npm run build`, are one action: the first plugin's by name, answering
// to the other's label too, reading and running with what either does
// and leaving what either leaves, a place beneath another kept by that
// one and required where either is, and still a place of its own; what
// was handed of the other is the one's. Refused by name, naming both:
// the same command with another environment or directory, versioned, run on a platform or
// exported by one alone, a file each arranges otherwise, and a place one
// leaves as a file and the other as a directory. The controls: two other
// commands stay two actions, and so do one command of two projects, and
// a test beside a build.
func TestOneCommandThatPluginsDeclareOfAProjectIsOneAction(t *testing.T) {
	build := []string{"npm", "run", "build", "--"}
	vite := compileOf("vite", build, "src/**", "dist/?")
	tsc := compileOf("typescript", build, "tsconfig.json", "dist/types/", "dist/?")
	reader := compileOf("typescript", []string{"tsc"}, "x", "lib/")
	reader.Label.Path, reader.ProjectRoot = "repo/app", "app"
	reader.Handed = []plan.Handed{{Repository: "repo", Root: "web", Artifacts: []plan.Read{{From: tsc.Label, Output: "dist"}}}}
	// What was resolved of each before the merge, as before a Plan.
	reader.Reads = []plan.Read{{From: vite.Label}, {From: tsc.Label}}
	reader.Needs = []model.Label{vite.Label, tsc.Label}
	out := Evaluation{Actions: []plan.Action{vite, tsc, reader}}
	if err := merged(&out); err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(out.Actions) != 2 {
		t.Fatalf("actions = %v, want the compile and its reader", labels(out.Actions))
	}
	one := out.Actions[0]
	if one.Label != tsc.Label || !slices.Equal(one.Also, []model.Label{vite.Label}) {
		t.Errorf("the compile is %s, also %v: want typescript's, answering to vite's", one.Label, one.Also)
	}
	if got := one.Declared.GetOutputs(); len(got) != 2 || got[0].GetPath() != "dist/types/" || got[0].GetOptional() || got[1].GetPath() != "dist/" || got[1].GetOptional() {
		t.Errorf("it leaves %v, want dist/types/ and dist/, required as dist/types/ is beneath it", got)
	}
	if len(one.Declared.GetInputs()) != 2 || !slices.Equal(one.Declared.GetTools(), []string{"typescript-tool", "vite-tool"}) {
		t.Errorf("it reads %v with %v, want what either reads, with either's tools", one.Declared.GetInputs(), one.Declared.GetTools())
	}
	if reads, needs := out.Actions[1].Reads, out.Actions[1].Needs; len(reads) != 1 || reads[0].From != one.Label || !slices.Equal(needs, []model.Label{one.Label}) {
		t.Errorf("the reader reads %v and needs %v, want the one, once", reads, needs)
	}
	if from := out.Actions[1].Handed[0].Artifacts[0].From; from != one.Label {
		t.Errorf("what was handed of the other is %s's, want the one's", from)
	}
	if vite.Declared.GetOutputs()[0].GetPath() != "dist/" || len(tsc.Declared.GetOutputs()) != 2 {
		t.Errorf("what the plugins declared was changed")
	}

	otherwise := compileOf("vite", build, "src/**", "dist/")
	otherwise.Declared.Command.Environment = map[string]string{"NODE_ENV": "production"}
	beneath := compileOf("vite", build, "src/**", "dist/")
	beneath.Declared.Command.Directory = "app"
	versioned := compileOf("vite", build, "src/**", "dist/")
	versioned.Declared.Versioned = true
	elsewhereRun := compileOf("vite", build, "src/**", "dist/")
	elsewhereRun.Declared.Platform = "linux/amd64"
	exporting := compileOf("vite", build, "src/**", "dist/")
	exporting.Declared.Exports = []*pluginv1.Export{{Name: "site", Contents: &pluginv1.Export_Path{Path: "site/"}}}
	arranged := compileOf("vite", build, "src/**", "dist/")
	arranged.Arranged = []plan.Arranged{{Path: "web/.npmrc", Content: []byte("a")}}
	arrangedOtherwise := compileOf("typescript", build, "x", "dist/")
	arrangedOtherwise.Arranged = []plan.Arranged{{Path: "web/.npmrc", Content: []byte("b")}}
	told := compileOf("vite", build, "src/**", "dist/")
	told.Declared.Files = []*pluginv1.File{{Path: "~/cfg", Content: []byte("a")}}
	toldOtherwise := compileOf("typescript", build, "x", "dist/")
	toldOtherwise.Declared.Files = []*pluginv1.File{{Path: "~/./cfg", Content: []byte("b")}}
	toldBeneath := compileOf("typescript", build, "x", "dist/")
	toldBeneath.Declared.Files = []*pluginv1.File{{Path: "~/cfg/more", Content: []byte("b")}}
	// One told a file where the other, told none, leaves: whichever
	// plugin comes first by name.
	toldWithin := compileOf("typescript", build, "x", "dist/")
	toldWithin.Declared.Files = []*pluginv1.File{{Path: "out/old.cfg"}}
	leavingIt := compileOf("vite", build, "src/**", "dist/", "out/")
	leavingFirst := compileOf("typescript", build, "x", "dist/", "out/")
	toldWithinLast := compileOf("vite", build, "src/**", "dist/")
	toldWithinLast.Declared.Files = []*pluginv1.File{{Path: "out/old.cfg"}}
	toldAlike := compileOf("typescript", build, "x", "dist/")
	toldAlike.Declared.Files = []*pluginv1.File{{Path: "~/cfg", Content: []byte("a")}, {Path: "more", Content: []byte("c")}}
	test := compileOf("vite", build, "src/**", "dist/")
	test.Declared.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	file := compileOf("vite", build, "src/**", "dist")
	elsewhere := compileOf("typescript", build, "x", "dist/")
	elsewhere.Label.Path, elsewhere.ProjectRoot = "repo/app", "app"
	for name, c := range map[string]struct {
		actions []plan.Action
		says    string
	}{
		"another environment":                {[]plan.Action{otherwise, compileOf("typescript", build, "x", "dist/")}, "//repo/web:typescript.compile and //repo/web:vite.compile run the same command, \"npm run build --\", with another environment"},
		"a file where a directory is":        {[]plan.Action{file, compileOf("typescript", build, "x", "dist/")}, "dist left as a file by one and as a directory by the other"},
		"another directory":                  {[]plan.Action{beneath, compileOf("typescript", build, "x", "dist/")}, "with another directory"},
		"one versioned":                      {[]plan.Action{versioned, compileOf("typescript", build, "x", "dist/")}, "with one versioned and the other not"},
		"another platform":                   {[]plan.Action{elsewhereRun, compileOf("typescript", build, "x", "dist/")}, "with another platform to run on"},
		"one exporting":                      {[]plan.Action{exporting, compileOf("typescript", build, "x", "dist/")}, "with other exports"},
		"a file arranged otherwise":          {[]plan.Action{arranged, arrangedOtherwise}, "with web/.npmrc arranged otherwise for each"},
		"a file told otherwise":              {[]plan.Action{told, toldOtherwise}, "with ~/cfg given otherwise to each"},
		"a file told beneath another":        {[]plan.Action{told, toldBeneath}, "beneath it as though it were a directory"},
		"a file told where the other leaves": {[]plan.Action{toldWithin, leavingIt}, "what it is told is no part of what it leaves"},
		"a file told where the first leaves": {[]plan.Action{leavingFirst, toldWithinLast}, "what it is told is no part of what it leaves"},
		"the control: a test beside":         {[]plan.Action{test, compileOf("typescript", build, "x", "dist/")}, ""},
		"the control: other commands":        {[]plan.Action{compileOf("vite", []string{"vite", "build"}, "x", "dist/"), compileOf("typescript", []string{"tsc", "-b"}, "x", "dist/")}, ""},
		"the control: other projects":        {[]plan.Action{compileOf("vite", build, "x", "dist/"), elsewhere}, ""},
	} {
		out := Evaluation{Actions: c.actions}
		err := merged(&out)
		if answeredAs(t, name, err, c.says) && c.says == "" && len(out.Actions) != len(c.actions) {
			t.Errorf("%s: actions = %v, want each its own", name, labels(out.Actions))
		}
	}
	// The control for files: told alike where both are told one, the
	// one is told what either is, each once.
	out = Evaluation{Actions: []plan.Action{told, toldAlike}}
	if err := merged(&out); err != nil || len(out.Actions) != 1 {
		t.Fatalf("builds told one file alike were not made one: %v %v", err, labels(out.Actions))
	}
	if files := out.Actions[0].Declared.GetFiles(); len(files) != 2 || files[0].GetPath() != "~/cfg" || files[1].GetPath() != "more" {
		t.Errorf("the one is told %v, want what either is, each once", files)
	}
	if len(told.Declared.GetFiles()) != 1 {
		t.Errorf("what the plugin declared was changed: %v", told.Declared.GetFiles())
	}
}

// A place beneath another that one plugin's build leaves, which a
// catalog's action reads by itself (":dist/types"), is still read once
// the build is one with another plugin's that leaves the place above it:
// from the one, by itself. The control: the place above is read so too.
func TestAPlaceBeneathAnotherOfABuildPluginsShareIsReadByItself(t *testing.T) {
	build := []string{"npm", "run", "build", "--"}
	tsc := compileOf("typescript", build, "tsconfig.json", "dist/types/")
	vite := compileOf("vite", build, "src/**", "dist/")
	reader := func(rest string) plan.Action {
		action := compileOf("custom", []string{"node"}, "x")
		action.Label.Name = "typed"
		action.References = []plan.Reference{{Reference: model.Reference{Path: "repo/web", Rest: rest, Written: ":" + rest}, Repository: "repo", File: "web/catalog-info.yaml"}}
		return action
	}
	for _, rest := range []string{"dist/types", "dist"} {
		out := Evaluation{Actions: []plan.Action{tsc, vite, reader(rest)}}
		if err := merged(&out); err != nil {
			t.Fatalf("refused: %v", err)
		}
		if err := plan.Resolve(out.Actions); err != nil {
			t.Fatalf("%s: %v", rest, err)
		}
		reads := out.Actions[1].Reads
		if len(reads) != 1 || reads[0].From != tsc.Label || reads[0].Output != rest {
			t.Errorf("%s is read as %+v, want the one's %s", rest, reads, rest)
		}
	}
}
