package reapi

import (
	"context"
	"sync"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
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
// it gone, says so (execution.ErrNotKept), and everything known is let go of
// then (letGo), as the run that starts over asks again for each tool. And
// it is gone by only for as long as an answer is (execution.CacheLifetime).
type stored struct {
	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time

	mu      sync.Mutex
	pending map[digest.Digest]chan struct{}
	lostAt  time.Time
	trees   map[digest.Digest]storedTree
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

// The first caller imports the tree inline. Waiters can leave independently.
// Only successful imports are shared. A cancellation or an unreadable token
// belongs to the caller that started the import. Waiters retry in their own context.
func (g *Grid) importTree(ctx context.Context, tree digest.Digest, worker *repb.Digest, store func(context.Context, digest.Digest) (digest.Digest, error)) (digest.Digest, error) {
	s := &g.stored
	for {
		if err := ctx.Err(); err != nil {
			return digest.Digest{}, err
		}
		s.mu.Lock()
		if root, ok := s.lookup(tree, worker); ok {
			s.mu.Unlock()
			return root, nil
		}
		if other := s.pending[tree]; other != nil {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return digest.Digest{}, ctx.Err()
			case <-other:
				continue
			}
		}
		if s.pending == nil {
			s.pending = make(map[digest.Digest]chan struct{})
		}
		mine := make(chan struct{})
		s.pending[tree] = mine
		s.mu.Unlock()

		root, err := store(ctx, tree)
		s.mu.Lock()
		// A loss wakes waiters immediately. A later import of the same
		// tree owns a different entry and must not be overwritten.
		if s.pending[tree] == mine {
			delete(s.pending, tree)
			if err == nil {
				keep(&s.trees, tree, storedTree{root: root, at: s.clock()})
			}
			close(mine)
		}
		s.mu.Unlock()
		return root, err
	}
}

// lookup runs under mu. After eviction restore from the tree for the
// lifetime of a cached answer even when the worker supplied a root.
func (s *stored) lookup(tree digest.Digest, worker *repb.Digest) (digest.Digest, bool) {
	now := s.clock()
	if known, ok := s.trees[tree]; ok && now.Sub(known.at) < execution.CacheLifetime {
		return known.root, true
	}
	if worker != nil && (s.lostAt.IsZero() || now.Sub(s.lostAt) >= execution.CacheLifetime) {
		return digestOf(worker)
	}
	return digest.Digest{}, false
}

// letGo lets go of every tree seen held: the grid let something go.
func (g *Grid) letGo() {
	g.stored.mu.Lock()
	defer g.stored.mu.Unlock()
	for _, pending := range g.stored.pending {
		close(pending)
	}
	g.stored.pending = nil
	g.stored.lostAt = g.stored.clock()
	g.stored.trees = nil
}
