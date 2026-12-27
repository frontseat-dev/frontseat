package service

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// A package of no workspace that depends on another by path is planned
// from what cargo reads: with no [workspace], cargo reads nothing of the
// package depended on to say what the first is, so the plugin asks cargo
// of that one too, and the build, which holds every requirement to a
// manifest an evaluation read, is built.
func TestAPackageDependedOnByPathFromNoWorkspaceIsBuiltAsCargoReadsIt(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	testfiles.Tree(t, workspace, map[string]string{
		"hello/Cargo.toml":  "[package]\nname = \"hello\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\ngreet = { path = \"../greet\" }\n",
		"hello/Cargo.lock":  "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\n\n[[package]]\nname = \"hello\"\nversion = \"0.1.0\"\ndependencies = [\n \"greet\",\n]\n",
		"hello/src/main.rs": "fn main() {}\n",
		"greet/Cargo.toml":  "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"greet/Cargo.lock":  "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\n",
		"greet/src/lib.rs":  "",
		"frontseat.yaml":    "plugins:\n  cargo: {}\n",
	})
	// Rust pinned as this repository pins it, as every action of a
	// package runs it.
	testpins.Own(t, workspace)
	_, build := built(t, workspace, configuration{}, cargoLoaded)
	if build.GetState() != buildv1.Build_STATE_SUCCEEDED || build.GetCounts().GetPassed() == 0 {
		t.Fatalf("the build of the packages ended %v, %d passed: %s", build.GetState(), build.GetCounts().GetPassed(), build.GetFailure())
	}
}

func TestCargoMetadataUsesTargetNamesAndManifestContents(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const manifest = "[package]\nname='hello'\nversion='0.1.0'\nedition='2021'\n"
	testfiles.Tree(t, root, map[string]string{
		"hello/Cargo.toml":  manifest,
		"hello/Cargo.lock":  "version = 4\n[[package]]\nname='hello'\nversion='0.1.0'\n",
		"hello/src/main.rs": "fn main() {}\n",
		"notes.unknown":     "one",
		"frontseat.yaml":    "plugins:\n  cargo: {}\n",
	})
	testpins.Own(t, root)
	loaded, err := cargoLoaded()
	if err != nil {
		t.Fatal(err)
	}
	ran := &ran{}
	c := serveWith(t, configuration{Workspace: root, Mounted: true, Executor: asking{edited: &sync.Once{}, ran: ran}}, loaded)
	check := func(file, content string, metadata bool) {
		t.Helper()
		if file != "" {
			write(t, root, file, content)
		}
		succeeded(t, c, create(t, c.builds))
		labels := ran.since()
		if slices.ContainsFunc(labels, func(label string) bool { return strings.Contains(label, "cargo.evaluate") }) != metadata {
			t.Errorf("after %q got %v, want metadata=%t", file, labels, metadata)
		}
		if file == "hello/src/main.rs" && !slices.Contains(labels, "//hello:cargo.compile") {
			t.Errorf("source change missed compile: %v", labels)
		}
	}
	check("", "", true)
	check("notes.unknown", "two", false)
	check("hello/src/main.rs", "fn main() {println!(\"hello\")}\n", false)
	check("hello/src/bin/other.rs", "fn main() {}\n", true)
	check("hello/Cargo.toml", manifest+"description='changed'\n", true)
}
