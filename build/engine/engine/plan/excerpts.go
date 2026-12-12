package plan

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// Excerpter says what of each file an action is given as its excerpt
// (pattern.Excerpts) the action's tool reads, as the action's plugin
// says it (the plugin contract's Excerpt): one excerpt for each file, in
// order. What it says is of each file's path and content alone, so it
// may keep it by the content's digest and read a file, by its path
// (read), only where it has not excerpted what it holds.
type Excerpter interface {
	Excerpt(ctx context.Context, plugin string, files []Whole, read func(path string) ([]byte, error)) ([][]byte, error)
}

// ExcerptedAtMost is the size of the largest file given as its excerpt:
// one larger is given whole, as its tool reads it all the same, and its
// plugin is not asked to hold it.
const ExcerptedAtMost = 16 << 20

// Whole is a file to excerpt: its path, relative to its repository, the
// hex SHA-256 of what it holds, and its size.
type Whole struct {
	Path string
	Hash string
	Size int64
}

// Excerpted is whether any of the action's sources takes a file as its
// excerpt (pattern.AnyExcerpted).
func (a Action) Excerpted() bool { return pattern.AnyExcerpted(a.Sources) }

// Excerpts is whether the action is given a file of its own repository,
// by its path there, as its excerpt (pattern.Excerpts).
func (a Action) Excerpts(file string) bool { return pattern.Excerpts(a.Sources, file) }
