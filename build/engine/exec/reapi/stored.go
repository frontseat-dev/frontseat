package reapi

import (
	"sync"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// stored is what the daemon saw the grid hold of the directories an
// action left: by the digest of the tree the grid answered a directory
// as, the digest of its root, once each directory in it was stored on
// its own (outputs). A tree seen so is not read and sent again while it
// is known: the same tool, installed for every build, is a tree of
// thousands of directories, which were read, made into messages and
// asked of the grid on every build of every daemon.
//
// This is what Bazel's RemoteExecutionCache keeps of the digests
// findMissingDigests found present, for a command (findMissingCache, at
// 94776af), and Buck2's client of what the grid holds, cleared after a
// while (FindMissingCache in remote_execution/oss/re_grpc, at 903bfd7),
// whose uploader also takes what an action left to be held for as long
// as the grid said (cas_ttl_secs, three hours by default).
//
// The grid may let any of it go. Nothing here asks whether it did: an
// action that is handed what is gone, or a directory read that finds
// it gone, says so (exec.ErrNotKept), and everything known is let go of
// then (letGo), as the run that starts over asks again for each tool. And
// it is gone by only for as long as an answer is (exec.Lasts).
type stored struct {
	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time

	mu sync.Mutex
	// lost is how many times everything known was let go of: a tree seen
	// held while something was found gone is not kept.
	lost  uint64
	trees map[digest.Digest]storedTree
}

// storedTree is a tree's root, and when it was seen held.
type storedTree struct {
	root digest.Digest
	at   time.Time
}

// clock is the time by the clock on the wall.
func (s *stored) clock() time.Time {
	if s.now != nil {
		return s.now().Round(0)
	}
	return time.Now().Round(0)
}

// storedRoot is the root of a tree seen held, and whether it is known,
// with how many times everything was let go of when it was asked: what
// is seen held after is kept only where that is still so (sawStored).
func (g *Grid) storedRoot(tree digest.Digest) (digest.Digest, bool, uint64) {
	now := g.stored.clock()
	g.stored.mu.Lock()
	defer g.stored.mu.Unlock()
	known, there := g.stored.trees[tree]
	return known.root, there && now.Sub(known.at) < exec.Lasts, g.stored.lost
}

// sawStored keeps that the grid holds every directory of a tree, of this
// root, where nothing was found gone since it was asked (storedRoot).
func (g *Grid) sawStored(tree, root digest.Digest, asked uint64) {
	now := g.stored.clock()
	g.stored.mu.Lock()
	defer g.stored.mu.Unlock()
	if g.stored.lost != asked {
		return
	}
	keep(&g.stored.trees, tree, storedTree{root: root, at: now})
}

// letGo lets go of every tree seen held: the grid let something go.
func (g *Grid) letGo() {
	g.stored.mu.Lock()
	defer g.stored.mu.Unlock()
	g.stored.lost++
	g.stored.trees = nil
}
