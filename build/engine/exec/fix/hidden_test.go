package fix_test

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec/fix"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A fix creates a file beneath a directory whose name begins with a dot
// where its check's inputs open that directory, as a run lists what is
// there (pattern.Opened): a patch in .yarn/patches. The controls: a file
// it writes in a directory nothing opens, in one beneath what is opened,
// and in a repository's version control however its name is spelled, is
// no creation.
func TestAFixCreatesWhereItsCheckOpensADotDirectory(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"package.json": "{}\n", ".yarn/patches/a.patch": "a\n"})
	action := plan.Action{Label: model.Label{Plugin: "yarn", Name: "format"},
		Sources: []pattern.Group{{Patterns: []string{"**", ".yarn/patches/**", ".git/**", ".GIT/**"}}},
		Declared: &pluginv1.Action{Name: "format", Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{
			Arguments: []string{"sh", "-c", "mkdir -p .yarn/patches/.kept .cache .GIT/hooks .git && printf f > .GIT/hooks/post-checkout && printf b > .yarn/patches/b.patch && printf c > .cache/c && printf d > .yarn/patches/.kept/d && printf e > .git/e"},
		}, Rewrites: []string{"**"}}}},
	}
	changes, err := (fix.Runner{Tools: &tools.Provisioner{}, Kept: t.TempDir()}).Run(t.Context(), snapshot, action)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != ".yarn/patches/b.patch" || changes[0].Kind != source.Create || string(changes[0].Content) != "b" {
		t.Errorf("the fix changed %+v, want .yarn/patches/b.patch created alone", changes)
	}
}
