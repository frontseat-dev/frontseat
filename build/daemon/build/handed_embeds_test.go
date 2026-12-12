package build

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/testsupport/testpins"
)

// What a dependency holds that its packages neither compile nor embed is
// nothing to what requires it: a change to its README runs the
// dependency's own evaluations again, which read all of it, and asks the
// grid about nothing of the module that requires it. The control: a
// change to the file its package embeds, beneath a directory whose name
// begins with a dot, is asked about again of the module that requires
// it, which is given it.
func TestAChangeToWhatADependencyNeitherCompilesNorEmbedsRunsNothingThatRequiresIt(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	testpins.Go(t, workspace)
	for name, content := range map[string]string{
		"lib/go.mod":             "module example.com/lib\n\ngo 1.27\n",
		"lib/lib.go":             "package lib\n\nimport _ \"embed\"\n\n//go:embed .well-known/x.json\nvar X string\n",
		"lib/.well-known/x.json": "{}\n",
		"lib/README.md":          "nothing reads it\n",
		"app/go.mod":             "module example.com/app\n\ngo 1.27\n\nrequire example.com/lib v0.0.0\n",
		"app/main.go":            "package main\n\nimport _ \"example.com/lib\"\n\nfunc main() {}\n",
	} {
		write(t, workspace, name, content)
	}
	built := askedOfEachBuild(t, workspace)
	if first := built(); !slices.Contains(first, "//app:go.compile") {
		t.Fatalf("the first run asked the grid about %v; want app's compile among it", first)
	}
	write(t, workspace, "lib/README.md", "nothing reads it, still\n")
	again := built()
	if !slices.Contains(again, "//lib:go.evaluate/graph/linux-amd64") {
		t.Errorf("with lib's README changed a run asked the grid about %v; want lib's evaluations, which read all of it", again)
	}
	if slices.ContainsFunc(again, func(label string) bool { return strings.HasPrefix(label, "//app:") }) {
		t.Errorf("with lib's README changed a run asked the grid about %v; want nothing of app", again)
	}
	write(t, workspace, "lib/.well-known/x.json", "{\"changed\": true}\n")
	if control := built(); !slices.Contains(control, "//app:go.compile") {
		t.Errorf("the control: with what lib embeds changed a run asked the grid about %v; want app's compile", control)
	}
}
