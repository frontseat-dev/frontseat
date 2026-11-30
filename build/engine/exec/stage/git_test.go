package stage

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// gitDirectory is a repository's .git as a checkout holds it: what a
// tool reads of it, and what holds a credential or runs.
var gitDirectory = map[string]string{
	"HEAD":                "ref: refs/heads/main\n",
	"refs/heads/main":     "1111111111111111111111111111111111111111\n",
	"refs/tags/v1.0.0":    "2222222222222222222222222222222222222222\n",
	"packed-refs":         "3333333333333333333333333333333333333333 refs/tags/v0.9.0\n",
	"objects/11/111111":   "a commit\n",
	"config":              "[core]\n\trepositoryformatversion = 0\n[credential]\n\thelper = store\n[remote \"origin\"]\n\turl = https://token@forge/r\n",
	"hooks/post-checkout": "#!/bin/sh\necho ran\n",
	"logs/HEAD":           "0000 1111 someone\n",
	"index":               "DIRC",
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

// stagedGit is what of a .git an action was staged with: each file, by
// its path beneath the root, and whether each copied directory is sent
// as it is.
func stagedGit(t *testing.T, staged exec.Action) (map[string]string, map[string]bool) {
	t.Helper()
	files := map[string]string{}
	for at, each := range staged.Written {
		if strings.HasPrefix(at, ".git/") {
			files[at] = string(each.Content)
		}
	}
	asItIs := map[string]bool{}
	for at, copied := range staged.Copies {
		if !strings.HasPrefix(at, ".git/") {
			continue
		}
		asItIs[at] = copied.AsItIs
		for _, file := range copied.Files {
			content, err := os.ReadFile(filepath.Join(copied.From, file))
			if err != nil {
				t.Fatal(err)
			}
			files[at+"/"+filepath.ToSlash(file)] = string(content)
		}
	}
	for _, input := range staged.Inputs {
		if strings.HasPrefix(input, ".git") {
			files[input] = "an input"
		}
	}
	return files, asItIs
}

// heldGit holds what a .git was staged with to what a tool reads of a
// checkout's, and to nothing that holds a credential or runs.
func heldGit(t *testing.T, name string, files map[string]string, head string) {
	t.Helper()
	for at, want := range map[string]string{".git/HEAD": head, ".git/refs/heads/main": gitDirectory["refs/heads/main"], ".git/refs/tags/v1.0.0": gitDirectory["refs/tags/v1.0.0"], ".git/packed-refs": gitDirectory["packed-refs"], ".git/objects/11/111111": gitDirectory["objects/11/111111"]} {
		if files[at] != want {
			t.Errorf("%s: %s is %q, want %q", name, at, files[at], want)
		}
	}
	if config := files[".git/config"]; !strings.Contains(config, "[core]") || strings.Contains(config, "credential") || strings.Contains(config, "token") || strings.Contains(config, "remote") {
		t.Errorf("%s: the config given is %q, want [core] alone", name, config)
	}
	for at := range files {
		if strings.HasPrefix(at, ".git/hooks") || strings.HasPrefix(at, ".git/logs") || at == ".git/index" || strings.HasPrefix(at, ".git/worktrees") {
			t.Errorf("%s: %s is given", name, at)
		}
	}
}

// An action given the whole of its repository is staged with the
// repository's .git as a tool reads a plain checkout's: its HEAD, its
// refs, packed-refs and objects, and a config of [core] alone; never its
// own config, which holds a credential, its hooks, which run, its logs
// or its index. A worktree's, whose .git is a file naming a directory
// elsewhere, is given as one .git, its own HEAD and its common
// directory's refs and objects, which lie outside every repository and
// are sent as they are. The control is an action not given the whole
// repository, which is given nothing of .git.
func TestAnActionGivenTheWholeRepositoryIsGivenItsGitAndNoCredential(t *testing.T) {
	checkout := map[string]string{"app/evaluating.txt": "build first.txt\n", "app/first.txt": "first\n"}
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": checkout}, func(root string) {
		testfiles.Tree(t, filepath.Join(root, ".git"), gitDirectory)
	})
	staged, err := Of(t.Context(), snapshot, evaluatingWhole(true), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Its root is made of what was read, as the grid is sent it.
	reapitest.Key(t, staged)
	files, asItIs := stagedGit(t, staged)
	heldGit(t, "a checkout", files, gitDirectory["HEAD"])
	for at, sent := range asItIs {
		if sent {
			t.Errorf("a checkout: %s is sent as it is, want it held to what the run read", at)
		}
	}

	// A worktree: its .git a file, its git directory and the common one
	// beside the repository, outside it.
	elsewhere := t.TempDir()
	common := filepath.Join(elsewhere, "main.git")
	testfiles.Tree(t, common, gitDirectory)
	testfiles.Tree(t, filepath.Join(common, "worktrees", "app"), map[string]string{"HEAD": "ref: refs/tags/v1.0.0\n", "commondir": "../..\n", "gitdir": "/w/app/.git\n"})
	worktree := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": checkout}, func(root string) {
		testfiles.Tree(t, root, map[string]string{".git": "gitdir: " + filepath.Join(common, "worktrees", "app") + "\n"})
	})
	staged, err = Of(t.Context(), worktree, evaluatingWhole(true), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reapitest.Key(t, staged)
	files, asItIs = stagedGit(t, staged)
	heldGit(t, "a worktree", files, "ref: refs/tags/v1.0.0\n")
	if !asItIs[".git/objects"] || !asItIs[".git/refs"] {
		t.Errorf("a worktree: its common directory's refs and objects are sent as they are: %v, want both", asItIs)
	}

	// The control: an action not given the whole repository.
	plain, err := Of(t.Context(), snapshot, evaluatingWhole(false), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if files, _ := stagedGit(t, plain); len(files) > 0 {
		t.Errorf("the control: an action not given the whole repository is given %v of .git", slices.Sorted(func(yield func(string) bool) {
			for at := range files {
				if !yield(at) {
					return
				}
			}
		}))
	}
}
