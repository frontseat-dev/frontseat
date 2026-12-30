package cache

import (
	"context"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// A group keeps keys and the cache revision that proved each binding.
// The oldest revision and expiry give a constant-time check when nothing
// has been replaced. A changed cache can still prove individual members.
type Group struct {
	stamp
	keys []member
}

type member struct {
	defined  definition
	answer   answerKey
	revision uint64
}

type stamp struct {
	owner    *Remembering
	revision uint64
	oldest   time.Time
}

// Next reserves the previous selection's size. Members, their bindings
// and the cache revision are determined anew, even for the same graph.
func (g Group) Next() Group {
	return Group{keys: make([]member, 0, len(g.keys))}
}

// Add admits only answers resident in the same cache, including
// their printed output. A rejected definition still has its ordinary key.
func (g *Group) Add(d Definition) bool {
	if !d.known || d.group.owner == nil {
		return false
	}
	if g.owner == nil {
		g.stamp = d.group
	}
	if g.owner != d.group.owner {
		return false
	}
	if d.group.oldest.Before(g.oldest) {
		g.oldest = d.group.oldest
	}
	g.revision = min(g.revision, d.group.revision)
	g.keys = append(g.keys, member{d.key, d.answer, d.group.revision})
	return true
}

// Hits holds the immutable answers for one attempt in selection order.
// The retained graph keeps only keys. Expiring the cache frees its buffers.
type Hits []*remembered

func (hits Hits) Answer(i int) execution.Result { return cachedAgain(hits[i].result) }

func (g Group) usable(ctx context.Context, r *Remembering) bool {
	return r != nil && g.owner == r && r.Reusable() && r.vouchedFor(ctx) && ctx.Err() == nil
}

// changed is called under the cache lock. A replaced answer with the
// same key and wall-clock time still has a later revision.
func (m member) changed(r *Remembering, answer *remembered, now time.Time) bool {
	if answer == nil || answer.since > m.revision || now.Sub(answer.at) >= execution.CacheLifetime {
		return true
	}
	binding, ok := r.defined[m.defined]
	return !ok || binding.key != m.answer || binding.since > m.revision || now.Sub(binding.at) >= execution.CacheLifetime
}

func (g Group) current(r *Remembering, now time.Time) bool {
	return g.revision == r.revision && now.Sub(g.oldest) < execution.CacheLifetime
}

// Changes reports group positions that cannot be replayed. A false
// result means this executor cannot use the group's evidence at all.
func (g Group) Changes(ctx context.Context, r *Remembering) ([]int, bool) {
	if !g.usable(ctx, r) {
		return nil, false
	}
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	var changed []int
	if !g.current(r, now) {
		for i, m := range g.keys {
			if m.changed(r, r.answers[m.answer], now) {
				changed = append(changed, i)
			}
		}
	}
	return changed, true
}

func (g Group) Lookup(ctx context.Context, r *Remembering) Hits {
	hits, missing := g.PinSelected(ctx, r, len(g.keys), nil)
	if len(missing) > 0 {
		return nil
	}
	return hits
}

// PinSelected pins available answers after provisioning and reports missing
// selection offsets. Discard missing slots before reading answers. A nil
// slice of hits invalidates the entire selection.
// Position maps selection offsets to group offsets and must be a
// pure index lookup because it runs under the cache lock.
func (g Group) PinSelected(ctx context.Context, r *Remembering, n int, position func(int) int) (Hits, []int) {
	if !g.usable(ctx, r) {
		return nil, nil
	}
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	current := g.current(r, now)
	var missing []int
	hits := make(Hits, n)
	for i := range hits {
		j := i
		if position != nil {
			j = position(i)
		}
		m := g.keys[j]
		answer := r.answers[m.answer]
		if answer == nil || (!current && m.changed(r, answer, now)) {
			missing = append(missing, i)
			continue
		}
		hits[i] = answer
	}
	return hits, missing
}
