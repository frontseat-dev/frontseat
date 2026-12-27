package reapi

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/access"
)

var (
	_ execution.Listing = (*Grid)(nil)
	_ execution.Finding = (*Grid)(nil)
)

// List implements execution.Listing without downloading any file bytes. Only
// validated CAS directory metadata becomes paths in a consumer input root.
func (g *Grid) List(ctx context.Context, directory execution.Held) (map[string]execution.Held, error) {
	if !directory.Directory {
		return nil, fmt.Errorf("generated output is not a directory")
	}
	ctx = access.Watch(ctx)
	files, err := list(ctx, g.directoryStore(), digest.Digest{Hash: directory.Digest.Hash, Size: directory.Digest.Size})
	return files, g.said(ctx, executionError(err))
}

// Find implements execution.Finding, reading only the directories on the way
// to each path, each once.
func (g *Grid) Find(ctx context.Context, directory execution.Held, paths []string) (map[string]execution.Held, error) {
	if !directory.Directory {
		return nil, fmt.Errorf("what was found in is not a directory")
	}
	ctx = access.Watch(ctx)
	found, err := find(ctx, g.directoryStore(), digest.Digest{Hash: directory.Digest.Hash, Size: directory.Digest.Size}, paths)
	return found, g.said(ctx, executionError(err))
}

// find is, of each path beneath root, the file there, reached through
// directories alone: a path that holds nothing, a directory or a link,
// or that passes through a link or a file, is not among what it returns.
func find(ctx context.Context, store directoriesOf, root digest.Digest, paths []string) (map[string]execution.Held, error) {
	read := map[digest.Digest]*repb.Directory{}
	directoryAt := func(at digest.Digest) (*repb.Directory, error) {
		if held, there := read[at]; there {
			return held, nil
		}
		held, err := readNamed(ctx, store, at)
		if err != nil {
			return nil, err
		}
		read[at] = held
		return held, nil
	}
	out := make(map[string]execution.Held, len(paths))
	for _, each := range paths {
		names := strings.Split(each, "/")
		at, through := root, true
		for _, name := range names[:len(names)-1] {
			directory, err := directoryAt(at)
			if err != nil {
				return nil, err
			}
			child := slices.IndexFunc(directory.GetDirectories(), func(d *repb.DirectoryNode) bool { return d.GetName() == name })
			if child < 0 {
				through = false
				break
			}
			if at, err = digest.NewFromProto(directory.GetDirectories()[child].GetDigest()); err != nil {
				return nil, err
			}
		}
		if !through {
			continue
		}
		directory, err := directoryAt(at)
		if err != nil {
			return nil, err
		}
		last := names[len(names)-1]
		for _, file := range directory.GetFiles() {
			if file.GetName() != last {
				continue
			}
			held, err := heldOf(file)
			if err != nil {
				return nil, err
			}
			out[each] = held
		}
	}
	return out, nil
}

// readNamed is the directory the grid holds at a digest, each name in it
// one a directory of a tree may hold (named).
func readNamed(ctx context.Context, store directoriesOf, at digest.Digest) (*repb.Directory, error) {
	directory, err := store.read(ctx, at)
	if err != nil {
		return nil, err
	}
	if err := named(directory); err != nil {
		return nil, err
	}
	return directory, nil
}

// heldOf is what the grid holds of a file a directory names.
func heldOf(file *repb.FileNode) (execution.Held, error) {
	blob, err := digest.NewFromProto(file.GetDigest())
	if err != nil {
		return execution.Held{}, err
	}
	return execution.Held{Digest: execution.Digest{Hash: blob.Hash, Size: blob.Size}, Executable: file.GetIsExecutable()}, nil
}

// A bounded traversal prevents an untrusted directory DAG from expanding to
// unbounded paths. Repeated content at different paths remains distinct.
// What is generated holds no link: one is refused.
func list(ctx context.Context, store directoriesOf, root digest.Digest) (map[string]execution.Held, error) {
	walked, err := walk(ctx, store, root, 100000, "generated output", false)
	if err != nil {
		return nil, err
	}
	return walked.files, nil
}

// tree walks a tree the grid holds as list does, and returns its files,
// its links, each by its path to what it leads to, and its directories.
// A link is one within the tree: relative, and leading nowhere above
// the tree's root. A tool's tree has such links; what else a grid holds
// is listed without them.
func tree(ctx context.Context, store directoriesOf, root digest.Digest) (files map[string]execution.Held, links map[string]string, dirs []string, err error) {
	walked, err := walk(ctx, store, root, 200000, "the tree", true)
	if err != nil {
		return nil, nil, nil, err
	}
	return walked.files, walked.links, walked.dirs, nil
}

// walked is what a walk found: files and links by their paths, and the
// directories below the root.
type walked struct {
	files map[string]execution.Held
	links map[string]string
	dirs  []string
}

// walk reads a tree the grid holds, depth first, to at most 128
// directories deep and limit directories, files and links in all. A
// link is taken where links says so, and only one that stays within the
// tree; elsewhere a link is refused. What names the tree in an error.
func walk(ctx context.Context, store directoriesOf, root digest.Digest, limit int, what string, links bool) (walked, error) {
	out := walked{files: map[string]execution.Held{}, links: map[string]string{}}
	nodes := 0
	exceeded := func() error { return fmt.Errorf("%s exceeds the directory traversal limit", what) }
	var visit func(digest.Digest, string, int) error
	visit = func(at digest.Digest, prefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		nodes++
		if depth > 128 || nodes+len(out.files)+len(out.links) > limit {
			return exceeded()
		}
		directory, err := readNamed(ctx, store, at)
		if err != nil {
			return err
		}
		if prefix != "" {
			out.dirs = append(out.dirs, prefix)
		}
		if !links && len(directory.GetSymlinks()) != 0 {
			return fmt.Errorf("%s contains a symbolic link at %s", what, prefix)
		}
		for _, file := range directory.GetFiles() {
			if nodes+len(out.files)+len(out.links) >= limit {
				return exceeded()
			}
			held, err := heldOf(file)
			if err != nil {
				return err
			}
			out.files[path.Join(prefix, file.GetName())] = held
		}
		for _, link := range directory.GetSymlinks() {
			to := link.GetTarget()
			within := path.Join(prefix, path.Dir(link.GetName()), to)
			if to == "" || path.IsAbs(to) || !filepath.IsLocal(filepath.FromSlash(within)) {
				return fmt.Errorf("%s holds a link at %s that leads out of it, to %s", what, path.Join(prefix, link.GetName()), to)
			}
			out.links[path.Join(prefix, link.GetName())] = to
		}
		for _, child := range directory.GetDirectories() {
			below, err := digest.NewFromProto(child.GetDigest())
			if err != nil {
				return err
			}
			if err := visit(below, path.Join(prefix, child.GetName()), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(root, "", 0); err != nil {
		return walked{}, err
	}
	return out, nil
}
