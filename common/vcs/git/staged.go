package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	rungit "github.com/frontseat-dev/frontseat/common/git"
	"github.com/frontseat-dev/frontseat/common/vcs"
)

// packed is how what HEAD and the tags reach is packed, said in full so
// that the pack is the same bytes wherever the same objects are packed,
// whatever the repository's own settings or its packs say: one thread,
// every object compressed and every delta searched anew, at fixed
// settings, and the objects of the repository's alternates (a reference
// clone's) packed with its own.
var packed = []string{
	"-c", "pack.compression=6", "-c", "core.compression=6", "-c", "pack.useSparse=false",
	"-c", "pack.island=", "-c", "pack.writeBitmapHashCache=false",
	"pack-objects", "--revs", "--threads=1", "--no-reuse-delta", "--no-reuse-object",
	"--window=10", "--depth=50", "--delta-base-offset", "--missing=error",
}

// indexed is how an index is made of HEAD's tree, said in full so that
// it is the same bytes wherever the tree is: its version, and no split,
// sparse or hash-skipping form.
var indexed = []string{
	"-c", "index.version=2", "-c", "index.skipHash=false", "-c", "index.sparse=false",
	"-c", "core.splitIndex=false", "-c", "feature.manyFiles=false", "-c", "core.untrackedCache=false",
}

// Staged is the repository's version control as an action given the
// whole of it is given it (vcs.Staged). It is made beneath cache, in a
// directory named by what it is made of (HEAD, the refs given, shallow
// and the repository's format), and taken from there when it is asked of
// again. Git reaches nothing outside the repository and its alternates:
// an object HEAD or a tag reaches that neither holds, as a partial
// clone's that was never fetched, fails it, naming it.
func (System) Staged(ctx context.Context, directory, cache string) (vcs.Staged, error) {
	if err := repository(directory); err != nil {
		return vcs.Staged{}, err
	}
	g := in(ctx, directory)
	failed := func(what string, err error) (vcs.Staged, error) {
		return vcs.Staged{}, fmt.Errorf("%s, of %s: %w", what, directory, err)
	}
	head, branch, revision, err := headOf(ctx, g)
	if err != nil {
		return failed("where HEAD stands", err)
	}
	refs, tips, err := refsOf(ctx, g, branch, revision)
	if err != nil {
		return failed("its tags", err)
	}
	config, err := formatOf(ctx, g)
	if err != nil {
		return failed("its format", err)
	}
	shallow, err := shallowOf(ctx, g, directory)
	if err != nil {
		return failed("where its history is cut", err)
	}
	written := map[string][]byte{"HEAD": head, "config": config, "packed-refs": refs}
	if shallow != nil {
		written["shallow"] = shallow
	}
	key := sha256.New()
	for _, name := range []string{"HEAD", "config", "packed-refs", "shallow"} {
		fmt.Fprintf(key, "%s\x00%d\x00", name, len(written[name]))
		key.Write(written[name])
	}
	at := filepath.Join(cache, hex.EncodeToString(key.Sum(nil)))
	if made, err := madeAt(at); err == nil {
		made.Written = written
		made.Written["index"], err = os.ReadFile(filepath.Join(at, "index"))
		if err != nil {
			return failed("its index, as it was made", err)
		}
		return made, nil
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return vcs.Staged{}, err
	}
	building, err := os.MkdirTemp(cache, ".making-")
	if err != nil {
		return vcs.Staged{}, err
	}
	// The directory is this call's own, made just above.
	defer os.RemoveAll(building)
	if revision != "" {
		if _, err := g.Run(ctx, append(append([]string{}, indexed...), "read-tree", "--index-output="+filepath.Join(building, "index"), revision)...); err != nil {
			return failed("an index of HEAD's tree", err)
		}
		if _, err := g.RunGiven(ctx, strings.Join(tips, "\n")+"\n", append(append([]string{}, packed...), filepath.Join(building, "pack"))...); err != nil {
			return failed("the objects HEAD and its tags reach, which the repository does not all hold", err)
		}
	} else if _, err := g.Run(ctx, append(append([]string{}, indexed...), "read-tree", "--empty", "--index-output="+filepath.Join(building, "index"))...); err != nil {
		return failed("an index of no files", err)
	}
	if err := os.WriteFile(filepath.Join(building, "made"), nil, 0o600); err != nil {
		return vcs.Staged{}, err
	}
	// Made once: one made beside this, of the same, is the same, and
	// whichever is there first is taken.
	if err := os.Rename(building, at); err != nil {
		if _, there := madeAt(at); there != nil {
			return vcs.Staged{}, err
		}
	}
	made, err := madeAt(at)
	if err != nil {
		return vcs.Staged{}, err
	}
	made.Written = written
	if made.Written["index"], err = os.ReadFile(filepath.Join(at, "index")); err != nil {
		return vcs.Staged{}, err
	}
	return made, nil
}

// madeAt is what a directory of the cache holds, once it was made whole.
func madeAt(at string) (vcs.Staged, error) {
	if _, err := os.Stat(filepath.Join(at, "made")); err != nil {
		return vcs.Staged{}, err
	}
	entries, err := os.ReadDir(at)
	if err != nil {
		return vcs.Staged{}, err
	}
	made := vcs.Staged{Pack: at, Directories: []string{"objects", "refs"}}
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, "pack-") && (strings.HasSuffix(name, ".pack") || strings.HasSuffix(name, ".idx")) {
			made.PackFiles = append(made.PackFiles, name)
		}
	}
	sort.Strings(made.PackFiles)
	return made, nil
}

// headOf is HEAD as the action's git reads it: the branch it names, or
// the revision it stands at; and the revision, "" where the branch has
// no commit yet.
func headOf(ctx context.Context, g rungit.Git) (head []byte, branch, revision string, err error) {
	if named, err := g.Run(ctx, "symbolic-ref", "-q", "HEAD"); err == nil {
		branch = strings.TrimSpace(named)
	}
	// Where HEAD's ref is, whether or not the repository holds its
	// commit: one it lacks is said when it is packed.
	if at, err := g.Run(ctx, "rev-parse", "-q", "--verify", "HEAD"); err == nil {
		revision = strings.TrimSpace(at)
	}
	switch {
	case branch != "":
		return []byte("ref: " + branch + "\n"), branch, revision, nil
	case revision != "":
		return []byte(revision + "\n"), "", revision, nil
	}
	return nil, "", "", errors.New("HEAD names neither a branch nor a commit")
}

// refsOf is the refs the action's git is given, as packed-refs: HEAD's
// branch, where it has a commit, and every tag, each peeled where it is
// an annotated tag; and what each names, which the pack holds all that
// reaches.
func refsOf(ctx context.Context, g rungit.Git, branch, revision string) ([]byte, []string, error) {
	listed, err := g.Run(ctx, "for-each-ref", "--format=%(objectname) %(refname) %(*objectname)", "refs/tags/")
	if err != nil {
		return nil, nil, err
	}
	type ref struct{ name, object, peeled string }
	var refs []ref
	if branch != "" && revision != "" {
		refs = append(refs, ref{name: branch, object: revision})
	}
	for _, line := range strings.Split(strings.TrimSpace(listed), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		each := ref{object: fields[0], name: fields[1]}
		if len(fields) > 2 {
			each.peeled = fields[2]
		}
		refs = append(refs, each)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].name < refs[j].name })
	var b strings.Builder
	b.WriteString("# pack-refs with: peeled fully-peeled sorted \n")
	var tips []string
	if revision != "" {
		tips = append(tips, revision)
	}
	for _, each := range refs {
		fmt.Fprintf(&b, "%s %s\n", each.object, each.name)
		if each.peeled != "" {
			fmt.Fprintf(&b, "^%s\n", each.peeled)
		}
		tips = append(tips, each.object)
	}
	return []byte(b.String()), tips, nil
}

// formatOf is the config the action's git is given: the repository's
// format and the object format it names, and nothing else of its own.
func formatOf(ctx context.Context, g rungit.Git) ([]byte, error) {
	version := "0"
	if said, err := g.Run(ctx, "config", "--get", "core.repositoryformatversion"); err == nil {
		version = strings.TrimSpace(said)
	}
	format := ""
	if said, err := g.Run(ctx, "config", "--get", "extensions.objectformat"); err == nil {
		format = strings.TrimSpace(said)
	}
	plain := func(value string) bool { return value != "" && !strings.ContainsAny(value, "\"\\\n;# ") }
	if !plain(version) || format != "" && !plain(format) {
		return nil, errors.New("its format is not said in one word")
	}
	config := fmt.Sprintf("[core]\n\trepositoryformatversion = %s\n\tbare = false\n", version)
	if format != "" {
		config += fmt.Sprintf("[extensions]\n\tobjectformat = %s\n", format)
	}
	return []byte(config), nil
}

// shallowOf is the list of commits at which the repository's history is
// cut, where it is shallow; nil where it is not.
func shallowOf(ctx context.Context, g rungit.Git, directory string) ([]byte, error) {
	at, err := g.Run(ctx, "rev-parse", "--git-path", "shallow")
	if err != nil {
		return nil, err
	}
	file := strings.TrimSpace(at)
	if !filepath.IsAbs(file) {
		file = filepath.Join(directory, file)
	}
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return content, err
}
