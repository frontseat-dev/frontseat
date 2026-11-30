package stage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// packing is a version control that stages a repository's .git as it is
// told (written, and a pack in a directory of its own), and counts how
// often it was asked.
type packing struct {
	pack  string
	asked *int
}

func (packing) Tracked(context.Context, string) ([]string, error) { return nil, nil }
func (packing) Ignored(context.Context, string) ([]string, error) { return nil, nil }
func (p packing) Staged(context.Context, string) (map[string][]byte, []string, string, []string, error) {
	*p.asked++
	return map[string][]byte{"HEAD": []byte("ref: refs/heads/main\n"), "config": []byte("[core]\n"), "packed-refs": []byte("1111 refs/heads/main\n"), "index": []byte("DIRC")},
		[]string{"objects", "refs"}, p.pack, []string{"pack-1.idx", "pack-1.pack"}, nil
}

// evaluatingWhole is an action given the whole of its repository, as an
// evaluation is.
func evaluatingWhole(given bool) plan.Action {
	action := plan.Action{
		ProjectRoot: "app",
		Sources:     []pattern.Group{{Patterns: []string{"**", "!.frontseat/**"}}},
		Declared: &pluginv1.Action{
			Name:    "evaluate",
			Command: &pluginv1.Command{Arguments: []string{"git", "describe"}},
			Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		},
	}
	if given {
		action.Declared.Inputs = []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}}
	}
	return action
}

// An action given the whole of its repository is staged with the .git
// its version control makes of it: what it writes, the directories git
// needs, and its pack, copied as made and never held to what the run
// read; and nothing of the repository's own .git. It is asked once for a
// run, whatever stages it. The controls are an action not given the
// whole repository, given nothing of .git, and a directory that holds no
// .git, given none.
func TestAnActionGivenTheWholeRepositoryIsGivenTheGitItsVersionControlMakes(t *testing.T) {
	pack := t.TempDir()
	testfiles.Tree(t, pack, map[string]string{"pack-1.idx": "an index", "pack-1.pack": "a pack"})
	asked := 0
	checkout := map[string]string{"app/evaluating.txt": "build first.txt\n", ".git/HEAD": "ref: refs/heads/main\n", ".git/config": "[credential]\n\thelper = store\n"}
	root := t.TempDir()
	testfiles.Tree(t, root, checkout)
	keeper := &source.Keeper{Versions: packing{pack: pack, asked: &asked}}
	snapshot, err := keeper.Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := Of(t.Context(), snapshot, evaluatingWhole(true), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reapitest.Key(t, staged)
	if _, err := Of(t.Context(), snapshot, evaluatingWhole(true), installed(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("version control was asked %d times for two actions of one run, want once", asked)
	}
	for _, at := range []string{".git/HEAD", ".git/config", ".git/packed-refs", ".git/index", ".frontseat/home/.gitconfig"} {
		if _, there := staged.Written[at]; !there {
			t.Errorf("%s is not written", at)
		}
	}
	if config := string(staged.Written[".git/config"].Content); strings.Contains(config, "credential") {
		t.Errorf("the config written is the repository's own: %q", config)
	}
	copied := staged.Copies[".git/objects/pack"]
	if copied.From != pack || !copied.Kept || !slices.Equal(copied.Files, []string{"pack-1.idx", "pack-1.pack"}) {
		t.Errorf("the pack is copied as %+v, want its files from %s, kept", copied, pack)
	}
	if !slices.Contains(staged.Directories, ".git/objects") || !slices.Contains(staged.Directories, ".git/refs") {
		t.Errorf("the directories git needs are not there: %v", staged.Directories)
	}
	for _, input := range staged.Inputs {
		if strings.HasPrefix(input, ".git") {
			t.Errorf("the repository's own %s is given", input)
		}
	}

	plain, err := Of(t.Context(), snapshot, evaluatingWhole(false), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for at := range plain.Written {
		if strings.HasPrefix(at, ".git") {
			t.Errorf("the control: an action not given the whole repository is given %s", at)
		}
	}
	if err := os.RemoveAll(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	none, err := keeper.Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
	if err != nil {
		t.Fatal(err)
	}
	unversioned, err := Of(t.Context(), none, evaluatingWhole(true), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, there := unversioned.Copies[".git/objects/pack"]; there || unversioned.Written[".git/HEAD"].Content != nil {
		t.Errorf("the control: a directory of no .git is given one")
	}
}
