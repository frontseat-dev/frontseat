package pluginhost_test

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// A file a plugin wrote for an action (Input.file) is a file beneath its
// project, written one way and nothing of the project's .frontseat
// directory, given once, no directory of another, and all of them a
// mebibyte together at most; an input set holds none. The controls: a
// file of the project, files in a directory of their own, and files
// exactly as large as allowed.
func TestAFileAPluginWroteForAnActionIsHeldToItsProject(t *testing.T) {
	roots := []string{"services"}
	given := func(files ...*pluginv1.Input) *pluginv1.AnalyzeResponse {
		a := sound()
		compile := a.GetAnalyses()[0].GetProjects()[0].GetActions()[1]
		compile.Inputs = append(compile.Inputs, files...)
		return a
	}
	file := pluginhost.FileInput
	for name, files := range map[string][]*pluginv1.Input{
		"a file out of its project":    {file("../main_test.go", nil)},
		"a file by its full path":      {file("/main_test.go", nil)},
		"a file with no name":          {file("", nil)},
		"the project itself":           {file(".", nil)},
		"a path written another way":   {file("./main_test.go", nil)},
		"a file of its home":           {file("~/main_test.go", nil)},
		"a file of what the host owns": {file(".frontseat/home/x", nil)},
		"one file twice":               {file("a.go", nil), file("a.go", []byte("x"))},
		"a file that is a directory":   {file("a.go", nil), file("a.go/b", nil)},
		"files larger than allowed":    {file("a.go", make([]byte, pluginhost.FilesAtMost)), file("b.go", []byte("x"))},
		"a file that says nothing":     {{Kind: &pluginv1.Input_File{}}},
	} {
		if err := pluginhost.CheckAnalysis("go", roots, given(files...)); err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
	for name, files := range map[string][]*pluginv1.Input{
		"a file of the project":          {file("_testmain.go", []byte("package main\n"))},
		"files in a directory":           {file("gen/a.go", nil), file("gen/b.go", nil)},
		"files exactly as large allowed": {file("a.go", make([]byte, pluginhost.FilesAtMost-1)), file("b.go", []byte("x"))},
	} {
		if err := pluginhost.CheckAnalysis("go", roots, given(files...)); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	a := sound()
	sets := a.GetAnalyses()[0].GetProjects()[0].GetInputSets()
	sets[0].Inputs = append(sets[0].Inputs, file("a.go", nil))
	if err := pluginhost.CheckAnalysis("go", roots, a); err == nil {
		t.Error("an input set that holds a file the plugin wrote was not refused")
	}
}
