package stage

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// gitOf stages the .git an action given the whole of its repository
// (pluginv1.WholeRepository) is given, as source.GitOf lays it out of the
// repository's own: HEAD, packed-refs, shallow and a config of [core]
// and [extensions] alone, written; the refs and the object store copied.
// Its own config, hooks, logs, index and what names other worktrees are
// never given: credentials and what runs stay outside. What the
// repository holds is read as the run holds it (snapshot); the common
// directory of a worktree, which lies outside every repository, is read
// as it is when the action is sent. A repository with no .git, as a
// directory that is no checkout, is given none. What the source lists
// beneath .git is no input beside it: the .git staged is the one given.
func gitOf(snapshot *source.Snapshot, action plan.Action, inputs []string, written map[string]exec.Written, copies map[string]exec.Copy) ([]string, error) {
	top := snapshot.Directory(action.Repository)
	dotgit := filepath.Join(top, ".git")
	if _, err := os.Lstat(dotgit); err != nil {
		return inputs, nil
	}
	within := func(at string) bool {
		rel, err := filepath.Rel(top, at)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	read := func(at string) ([]byte, bool) {
		at = filepath.FromSlash(at)
		if info, err := os.Lstat(at); err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
		if within(at) {
			content, err := snapshot.Content(at)
			return content, err == nil
		}
		content, err := os.ReadFile(at)
		return content, err == nil
	}
	list := func(directory string) []string {
		var out []string
		_ = filepath.WalkDir(filepath.FromSlash(directory), func(at string, entry fs.DirEntry, err error) error {
			if err == nil && entry.Type().IsRegular() {
				out = append(out, filepath.ToSlash(at))
			}
			return nil
		})
		return out
	}
	laid, err := source.GitOf(filepath.ToSlash(dotgit), read, list)
	if err != nil {
		return nil, err
	}
	at := path.Join(own, ".git")
	inputs = slices.DeleteFunc(inputs, func(input string) bool { return input == at || strings.HasPrefix(input, at+"/") })
	for name, content := range laid.Written {
		written[path.Join(at, name)] = exec.Written{Content: content}
	}
	for name, directory := range laid.Copied {
		from := filepath.FromSlash(directory.From)
		copies[path.Join(at, name)] = exec.Copy{From: from, Files: directory.Files, AsItIs: !within(from)}
	}
	return inputs, nil
}
