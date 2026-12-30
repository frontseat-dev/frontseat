package service

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/frontseat-dev/frontseat/build/engine/source"
)

// copyRevisions captures inputs before planning. Both analysis and execution
// read the isolated trees, even if a developer changes the original checkout.
func (bs *builds) copyRevisions(ctx context.Context, tree source.Tree, root string, planned map[string]string) (source.Tree, map[string]string, error) {
	pinned := source.Tree{Root: root, Paths: tree.Paths}
	commits := make(map[string]string, len(tree.Paths))
	for _, name := range tree.Repositories() {
		dest := filepath.Join(root, tree.Paths[name])
		if name == "" {
			dest = filepath.Join(root, "source")
			pinned.Root = dest
		}
		at, err := bs.workspace.CopyRevision(ctx, name, dest, planned[name])
		if err != nil {
			return source.Tree{}, nil, fmt.Errorf("record checkout for %s: %w", name, err)
		}
		commits[name] = at
	}
	return pinned, commits, nil
}
