package stage

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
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
	given := func(directory string, patterns ...string) []string {
		t.Helper()
		action := plan.Action{
			ProjectRoot: directory,
			Sources:     []pattern.Group{{Directory: directory, Patterns: patterns}},
			Declared:    &pluginv1.Action{Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
		}
		return inputsOf(t, snapshot, action)
	}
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
