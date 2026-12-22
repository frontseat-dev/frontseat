package record

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Located is an entity and where it lives in a workspace.
type Located struct {
	// Ref names the entity.
	Ref entity.Ref
	// Repository is the workspace's name for the repository it is in.
	Repository string
	// Root is its directory in that repository; empty for the root.
	Root string
}

// Path is the entity's directory in the workspace: its repository's name
// and its directory there.
func (l Located) Path() string { return path.Join(l.Repository, l.Root) }

// Locations is the source of each entity a workspace has resolved.
type Locations map[entity.Ref]Located

// Add accepts the same answer twice. A different answer must not leave
// an entity pointing to an earlier checkout while new sources are added.
func (seen Locations) Add(l Located, repositories map[string][]string) (bool, error) {
	roots, held := repositories[l.Repository]
	if !held {
		return false, fmt.Errorf("%w: %s points to repository %q, which the workspace does not hold", ErrUnfit, l.Ref, l.Repository)
	}
	at := l.Path()
	if len(roots) > 0 && !slices.ContainsFunc(roots, func(root string) bool {
		dir := path.Join(l.Repository, root)
		return at == dir || strings.HasPrefix(at, dir+"/")
	}) {
		return false, fmt.Errorf("%w: %s at %q is outside the directories checked out", ErrUnfit, l.Ref, l.Path())
	}
	if previous, ok := seen[l.Ref]; ok {
		if previous.Path() != at {
			return false, fmt.Errorf("%w: %s points to both %q and %q", ErrUnfit, l.Ref, previous.Path(), l.Path())
		}
		return false, nil
	}
	seen[l.Ref] = l
	return true, nil
}
