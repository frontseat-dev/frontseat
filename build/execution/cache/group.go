package cache

import (
	"context"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// Group validates a set of immutable answers in a single lookup. Adding
// unrelated new entries is harmless. Replacement, eviction or expiry
// invalidates the evidence for the entire group.
type Group struct {
	stamp
	keys []answerKey
}

type stamp struct {
	owner    *Remembering
	revision uint64
	oldest   time.Time
}

// Add admits only answers resident in the same cache revision, including
// their printed output. A rejected definition still has its ordinary key.
func (g *Group) Add(d Definition) bool {
	if !d.known || d.group.owner == nil {
		return false
	}
	if g.owner == nil {
		g.stamp = d.group
	}
	if g.owner != d.group.owner || g.revision != d.group.revision {
		return false
	}
	if d.group.oldest.Before(g.oldest) {
		g.oldest = d.group.oldest
	}
	g.keys = append(g.keys, d.answer)
	return true
}

// Hits holds the immutable answers for one attempt in admission order.
// The retained graph keeps only keys. Expiring the cache frees its buffers.
type Hits []*remembered

func (hits Hits) Answer(i int) execution.Result { return cachedAgain(hits[i].result) }

// Current rules out a stale group before any tools are provisioned.
// Lookup checks again after provisioning, which can itself evict answers.
func (g Group) Current(ctx context.Context, r *Remembering) bool {
	return g.lookup(ctx, r, false) != nil
}

// Lookup pins the matching answers under the cache lock for this attempt.
func (g Group) Lookup(ctx context.Context, r *Remembering) Hits {
	return g.lookup(ctx, r, true)
}

func (g Group) lookup(ctx context.Context, r *Remembering, read bool) Hits {
	if g.owner != r || r == nil || !r.Reusable() || !r.vouchedFor(ctx) || ctx.Err() != nil {
		return nil
	}
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if g.revision != r.revision || now.Sub(g.oldest) >= execution.CacheLifetime {
		return nil
	}
	if !read {
		return Hits{}
	}
	hits := make(Hits, len(g.keys))
	for i, key := range g.keys {
		hits[i] = r.answers[key]
		if hits[i] == nil {
			return nil
		}
	}
	return hits
}
