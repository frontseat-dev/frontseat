package stage

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An action is given what its inputs name beneath a directory whose
// name begins with a dot, which no listing takes: Yarn's patches, which
// its lock names, and a package's own configuration of cargo. The
// control: what nothing names there is given to no action, and what
// "**" selects of the project is given as it was.
func TestAnActionIsGivenWhatItsInputsNameBeneathADotDirectory(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{
		"package.json":                       "{}\n",
		".yarn/patches/is-number.patch":      "--- a\n+++ b\n",
		".yarn/cache/is-number.zip":          "zip\n",
		"tools/solo/src/main.rs":             "fn main() {}\n",
		"tools/solo/.cargo/config.toml":      "[build]\nrustflags = [\"-Dwarnings\"]\n",
		"tools/solo/.cargo/registry/x.crate": "crate\n",
	})
	given := building(t, snapshot)
	if inputs := given("", "package.json", ".yarn/patches/**"); !slices.Equal(inputs, []string{".yarn/patches/is-number.patch", "package.json"}) {
		t.Errorf("Yarn's install is given %q, want its manifest and its patch", inputs)
	}
	if inputs := given("tools/solo", "**", ".cargo/config.toml", "!target/**"); !slices.Equal(inputs, []string{"tools/solo/.cargo/config.toml", "tools/solo/src/main.rs"}) {
		t.Errorf("cargo's compile is given %q, want its source and its configuration", inputs)
	}
	if inputs := given("", "**"); slices.ContainsFunc(inputs, pattern.Hidden) {
		t.Errorf("the control: what nothing names beneath a dot directory is given, %q", inputs)
	}
}

// What a repository's version control holds (.git, its config among it,
// where a job's credential may be) and what is at the host's own places
// in an action's root (.frontseat) are given to no action, whatever its
// inputs name: neither is opened. The control: the patches named beside
// them are given.
func TestAnActionIsGivenNothingOfVersionControlOrTheHostsOwnPlaces(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{
		"package.json":                    "{}\n",
		".yarn/patches/is-number.patch":   "--- a\n+++ b\n",
		".git/config":                     "[http]\n\textraheader = AUTHORIZATION: basic a-token\n",
		".frontseat/home/.npmrc":          "//registry/:_authToken=a-token\n",
		"app/.git/config":                 "[core]\n",
		"app/.frontseat/external/x/y.txt": "y\n",
		"app/main.go":                     "package main\n",
	})
	given := building(t, snapshot)
	if inputs := given("", ".git/**", ".git/config", ".frontseat/**", ".yarn/patches/**", "package.json"); !slices.Equal(inputs, []string{".yarn/patches/is-number.patch", "package.json"}) {
		t.Errorf("an action whose inputs name version control and the host's places is given %q, want the patches and the manifest alone", inputs)
	}
	if inputs := given("app", ".git/**", ".frontseat/**", "**"); !slices.Equal(inputs, []string{"app/main.go"}) {
		t.Errorf("a project's action is given %q, want its source alone", inputs)
	}
	if inputs := given(".git", "**"); len(inputs) != 0 {
		t.Errorf("an action of a project in .git is given %q, want nothing", inputs)
	}
}

// building returns what an action that builds a project at a directory,
// reading the patterns given from there, is given of a snapshot.
func building(t *testing.T, snapshot *source.Snapshot) func(directory string, patterns ...string) []string {
	return func(directory string, patterns ...string) []string {
		t.Helper()
		return inputsOf(t, snapshot, plan.Action{
			ProjectRoot: directory,
			Sources:     []pattern.Group{{Directory: directory, Patterns: patterns}},
			Declared:    &pluginv1.Action{Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
		})
	}
}
