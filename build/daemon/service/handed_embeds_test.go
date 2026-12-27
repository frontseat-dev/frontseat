package service

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
)

// An unused document edit leaves the whole graph cached. Changing a file
// embedded by the dependency must still rebuild its consumer.
func TestAChangeToWhatADependencyNeitherCompilesNorEmbedsRunsNothingThatRequiresIt(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	testpins.Go(t, workspace)
	for name, content := range map[string]string{
		"lib/go.mod":             "module example.com/lib\n\ngo 1.27\n",
		"lib/lib.go":             "package lib\n\nimport _ \"embed\"\n\n//go:embed .well-known/x.json\nvar X string\n",
		"lib/.well-known/x.json": "{}\n",
		"lib/notes.txt":          "plain\n",
		"lib/settings.yaml":      "key: val\n",
		"lib/README":             "text\n",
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
	for _, file := range []string{"lib/README.md", "lib/README", "lib/notes.txt", "lib/settings.yaml"} {
		write(t, workspace, file, "edited\n")
		if again := built(); len(again) != 0 {
			t.Errorf("with only %s changed the grid was asked about %v, want no requests", file, again)
		}
	}
	write(t, workspace, "lib/.well-known/x.json", "{\"changed\": true}\n")
	if control := built(); !slices.Contains(control, "//app:go.compile") {
		t.Errorf("the control: with what lib embeds changed a run asked the grid about %v; want app's compile", control)
	}
}
