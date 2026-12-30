package plan

import (
	"context"
	"path"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/pins"
)

// InputSource can localize differences from a previous snapshot.
type InputSource interface {
	InputChanges(context.Context, any) (map[string][]string, bool)
	Read(context.Context, string, string) ([]byte, bool, error)
}

type Changes map[string][]string

// Since returns localized source edits only if the tool inputs are unchanged.
func Since(ctx context.Context, src InputSource, held any) (Changes, bool) {
	files, ok := src.InputChanges(ctx, held)
	if !ok {
		return nil, false
	}
	for repo, names := range files {
		// A named read outside the main listing can have appeared or
		// disappeared. Staged placeholders require stable membership.
		for _, name := range names {
			if pattern.Hidden(path.Dir(name)) {
				return nil, false
			}
		}
		if toolInputsChanged(ctx, src, repo, names) {
			return nil, false
		}
	}
	return files, true
}

// Reads includes sources from other repositories and explicit workspace files.
func (files Changes) Reads(a Action) bool {
	for repo, names := range files {
		if a.selectsFiles(repo, names, true) {
			return true
		}
		if repo == a.Repository {
			for _, file := range a.WorkspaceFiles {
				if slices.Contains(names, path.Clean(file)) {
					return true
				}
			}
		}
	}
	return false
}

func toolInputsChanged(ctx context.Context, src InputSource, repo string, names []string) bool {
	for _, file := range pins.Files {
		if slices.Contains(names, file) {
			return true
		}
	}
	if !slices.ContainsFunc(names, pins.MayBeSidecar) {
		return false
	}
	lock, found, err := src.Read(ctx, repo, pins.Files[1])
	if err != nil || !found {
		return err != nil
	}
	beside, err := pins.EverySidecar(lock)
	if err != nil {
		return true
	}
	for _, file := range beside {
		if slices.Contains(names, file) {
			return true
		}
	}
	return false
}
