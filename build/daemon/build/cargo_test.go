package build

import (
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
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
