package stage

import (
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A file a plugin wrote for an action (Input.file) is in the action's
// root, in its project, with its content, and is never put where a file
// the action reads of its source is, nor where what another action left
// it is, or beneath that: one would replace the other without a word.
// The control: the same file beside them.
func TestAFileAPluginWroteIsInItsActionsRootAndInPlaceOfNothingItReads(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"tool/go.mod": "module a.com/x\n"})
	left := map[string]exec.Held{"tool/made": {Digest: exec.Digest{Hash: strings.Repeat("ab", 32), Size: 1}, Directory: true}}
	for at, refusal := range map[string]string{
		"_testmain.go": "",
		"gen/main.go":  "",
		"go.mod":       "a file it is given",
		"made":         "what another action left",
		"made/x.go":    "what another action left",
	} {
		action := plan.Action{
			ProjectRoot: "tool",
			Sources:     []pattern.Group{{Patterns: []string{"tool/go.mod"}}},
			Declared: &pluginv1.Action{
				Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
				Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_File{File: &pluginv1.File{Path: at, Content: []byte("package main\n")}}}},
			},
		}
		staged, err := Of(t.Context(), snapshot, action, installed(), nil, left)
		switch {
		case refusal == "" && err != nil:
			t.Errorf("%s: a file beside what the action reads was refused: %v", at, err)
		case refusal == "":
			if written, there := staged.Written["tool/"+at]; !there || string(written.Content) != "package main\n" {
				t.Errorf("%s: the action's root holds %q there (%t), want what the plugin wrote", at, written.Content, there)
			}
		case err == nil || !strings.Contains(err.Error(), refusal):
			t.Errorf("%s: want it refused as %q, got %v", at, refusal, err)
		}
	}
}
