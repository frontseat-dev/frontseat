package stage

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
)

// trusted is the global config of git in an action's home, which says
// the repository staged is the action's own (safe.directory).
var trusted = path.Join(tools.Home, ".gitconfig")

// gitOf stages the .git an action given the whole of its repository
// (pluginv1.WholeRepository) is given, as the repository's version
// control makes it (source.Staged): HEAD, the refs of HEAD's branch and
// the tags, a config of the repository's format alone and an index of
// HEAD's tree, written; and one pack of what HEAD and the tags reach,
// made once of them and copied as it was made. Its own config, hooks,
// logs, index, stashes, other branches and objects nothing reaches are
// never given: credentials and what runs stay outside. A repository that
// holds no .git, as a directory that is no checkout, is given none. What
// the source lists beneath .git is no input beside it: the .git staged
// is the one given.
func gitOf(ctx context.Context, snapshot *source.Snapshot, action plan.Action, inputs []string, written map[string]exec.Written, copies map[string]exec.Copy) ([]string, []string, error) {
	staged, err := snapshot.Staged(ctx, action.Repository)
	if errors.Is(err, source.ErrUnversioned) {
		return inputs, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	at := path.Join(own, ".git")
	inputs = slices.DeleteFunc(inputs, func(input string) bool { return input == at || strings.HasPrefix(input, at+"/") })
	for name, content := range staged.Written {
		written[path.Join(at, name)] = exec.Written{Content: content}
	}
	// The action's root is not of the user the action runs as, as git
	// holds a repository to its user: its git is told the repository is
	// its own where git reads that alone, its global config, in the
	// action's home.
	if _, said := written[trusted]; !said {
		written[trusted] = exec.Written{Content: []byte("[safe]\n\tdirectory = *\n")}
	}
	var directories []string
	for _, name := range staged.Directories {
		directories = append(directories, path.Join(at, name))
	}
	if len(staged.PackFiles) > 0 {
		copies[path.Join(at, "objects", "pack")] = exec.Copy{From: staged.Pack, Files: staged.PackFiles, Kept: true}
	}
	return inputs, directories, nil
}
