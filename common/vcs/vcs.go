// Package vcs is what a workspace asks of a version control system: to
// bring a repository, and to bring more of one. Git is one (common/vcs/git), and a
// program chooses which it has.
package vcs

import (
	"context"
	"errors"
)

// Source is a repository to bring, and what of it.
type Source struct {
	// Remote is where it is brought from, as the system writes one.
	Remote string
	// Ref is the branch or tag to stand at; empty for the remote's
	// default.
	Ref string
	// Roots are the directories to take of it; none for all of it.
	Roots []string
}

// System is a version control system.
type System interface {
	// NameOf returns the name a repository is brought under when it is
	// given none, as the system names the directory it brings one into;
	// empty where the remote names no directory.
	NameOf(remote string) string
	// Revision holds a name to being a revision written in full: the
	// system is asked for one by that name, and reads nothing else into
	// it.
	Revision(name string) error
	// Clone brings a repository into a directory that is not there yet,
	// and returns the revision it stands at. Roots make it partial: only
	// those directories are there.
	Clone(ctx context.Context, directory string, from Source) (revision string, err error)
	// Widen brings more directories of a repository that was brought in
	// part, from the remote it was brought from, whatever the repository
	// now says that is; none asks for all of it, and it is partial no
	// longer.
	Widen(ctx context.Context, directory, remote string, roots []string) error
}

// History is what a workspace asks of a repository's history, to say
// what a release of it would be. A system that keeps none is no History.
type History interface {
	// Standing says where a repository stands.
	Standing(ctx context.Context, directory string) (Standing, error)
	// Tags returns every tag of a repository, in the order of their
	// names, each with the revision it names and whether that is in the
	// history of where the repository stands.
	Tags(ctx context.Context, directory string) ([]Tag, error)
	// Changes returns the revisions in the history of where a repository
	// stands, and not in that of since, that changed a file in any of the
	// directories named, oldest first. An empty since is the whole
	// history. A directory is a name, relative to the repository, never a
	// pattern; none named is refused.
	Changes(ctx context.Context, directory, since string, directories []string) ([]Change, error)
	// TagName holds a name to one the system takes for a tag: it is the
	// system's own rule, asked of the system, and nothing is made.
	TagName(ctx context.Context, name string) error
	// Uncommitted returns the files of a repository that are not as its
	// revision has them, or that the system cannot say are: changed,
	// added, removed, there and not kept, or kept and told not to be
	// looked at; each by its path. What the system is told to ignore is
	// not among them: Ignored returns that.
	Uncommitted(ctx context.Context, directory string) ([]string, error)
	// Ignored returns what is in a repository that the system is told to
	// ignore, each by its path, a directory with a slash after it. It is
	// not of the revision, and whoever reads the repository's files reads
	// it all the same.
	Ignored(ctx context.Context, directory string) ([]string, error)
	// Tag names a revision by a tag with a message, in the repository
	// alone: nothing leaves it. The tag is the same whoever writes it,
	// byte for byte: its tagger is the fixed name the system gives what
	// frontseat writes, with no address, at the time the revision was
	// committed (TagObject). A tag of that name that is that one already
	// is left; any other, one that names another revision, has another
	// message or none, is refused, and nothing is changed: a tag is
	// never written over, nor one with no message given one.
	Tag(ctx context.Context, directory, name, revision, message string) error
	// TagObject is what Tag would write, by the system's name for it,
	// and writes nothing.
	TagObject(ctx context.Context, directory, name, revision, message string) (string, error)
	// Files returns every file of a repository at a revision, each by its
	// path and the system's identity of it there, in the order of their
	// paths.
	Files(ctx context.Context, directory, revision string) ([]File, error)
	// Extract writes a repository's files at a revision into a directory
	// that is there and empty, as a checkout of that revision has them,
	// and runs nothing the repository names. What the repository lacks of
	// a revision it holds, as a partial clone lacks files, is fetched from
	// remote alone; empty, nothing is fetched.
	Extract(ctx context.Context, directory, remote, revision, into string) error
	// Holds says whether a repository holds a revision, asking no remote.
	Holds(ctx context.Context, directory, revision string) (bool, error)
	// Fetch brings one revision of a repository, and nothing else of it,
	// from remote: ErrNoRevision where the remote says it has none.
	Fetch(ctx context.Context, directory, remote, revision string) error
	// PushTag sends a tag of a repository to the remote it was brought
	// from, and the tag alone: no branch and no other tag goes with it.
	// One the remote has at the same revision already is left; one it
	// has at another is refused, and nothing there is changed.
	PushTag(ctx context.Context, directory, remote, name string) error
	// Origin is where a repository says it was brought from: what a
	// build daemon given a checkout, and told of no remote, pushes its
	// tags to. It is what the repository says, and is held to as any address
	// a caller names is.
	Origin(ctx context.Context, directory string) (string, error)
}

// Standing is where a repository stands.
type Standing struct {
	// Branch is the branch it is on; empty where it is on none.
	Branch string
	// Revision is the revision it stands at.
	Revision string
	// DefaultBranch is the default branch of where it was brought from;
	// empty where that is not known.
	DefaultBranch string
	// Time is when the revision it stands at was committed, in seconds
	// since the epoch: a fact of the commit, the same wherever it is
	// read.
	Time int64
}

// Tag is a tag of a repository.
type Tag struct {
	// Name is its name.
	Name string
	// Revision is the revision it names.
	Revision string
	// Reachable is whether that is in the history of where the repository
	// stands.
	Reachable bool
	// Object is the system's name for the tag itself, where it has a
	// message; the revision where it has none.
	Object string
	// Message is its message, as it is written; empty where it has none.
	Message string
}

// File is a file of a repository at a revision.
type File struct {
	// Path is where it is, relative to the repository.
	Path string
	// Mode is how the system keeps it: a file, a program, a link or
	// another repository, as the system writes it.
	Mode string
	// Object is the system's identity of what it holds.
	Object string
}

// ErrNoRevision is a revision a remote says it does not have.
var ErrNoRevision = errors.New("the remote has no such revision")

// Change is a revision that changed something.
type Change struct {
	// Revision is the revision.
	Revision string
	// Message is its whole message.
	Message string
	// Time is when it was made, in seconds since the epoch.
	Time int64
}

// Index is what a checkout's version control says of the files it
// keeps: what a build reads to know whether the checkout keeps a copy
// of what is generated. A system that keeps no index is no Index.
type Index interface {
	// Tracked returns the files of a repository, beneath one of its
	// directories (empty for all of it), that its index tracks, each with
	// what the index says of it, in the order of their paths.
	Tracked(ctx context.Context, directory, beneath string) ([]Tracked, error)
	// LeftOut returns those of paths of a repository that a sparse
	// checkout's rules leave out of its working tree; none where the
	// checkout is not sparse.
	LeftOut(ctx context.Context, directory string, paths []string) ([]string, error)
	// IgnoredOf returns those of paths of a repository that its ignore
	// rules leave out of version control and that its index does not
	// track: what is no one's to keep there, by the repository's own
	// word. A file the index tracks is the repository's, whatever an
	// ignore rule says of it.
	IgnoredOf(ctx context.Context, directory string, paths []string) ([]string, error)
	// IndexFile is the file the index is kept in, whoever would know when
	// it changes looks at.
	IndexFile(ctx context.Context, directory string) (string, error)
	// SparseFile is the file a sparse checkout's rules are kept in,
	// whether or not it is there.
	SparseFile(ctx context.Context, directory string) (string, error)
}

// Tracked is a file a repository's index tracks.
type Tracked struct {
	// Path is the file, relative to the repository.
	Path string
	// Skipped says the checkout leaves it out of its working tree on
	// purpose (skip-worktree, as a sparse checkout marks it).
	Skipped bool
	// Unmerged says a merge left it in conflict: the index holds its
	// sides, and the working tree what was made of them.
	Unmerged bool
}
