package plan

import "context"

// Excerpter says what of each file an action is given as its excerpt
// (pattern.ContentOf) the action's tool reads, as the action's plugin
// says it (the plugin contract's Excerpt): one excerpt for each file, in
// order. What it says is of each file's path and content alone, so it
// may keep it by the content's digest and read a file, by its path
// (read), only where it has not excerpted what it holds. The reader must
// support concurrent calls for distinct paths in a batch.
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
