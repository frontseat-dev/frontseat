package reapi

import (
	"context"
	"sync"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
)

// Each CAS client has its own instance and upload queue. Share only
// overlapping requests. Even a successful upload may be evicted later.
type uploads struct {
	mu     sync.Mutex
	active map[uploadKey]*uploadBatch
}

type uploadKey struct {
	scope  string
	digest digest.Digest
}

type uploadBatch struct {
	done chan struct{}
	ok   bool
}

type uploadFunc func(context.Context, ...*uploadinfo.Entry) ([]digest.Digest, int64, error)

func (g *Grid) upload(ctx context.Context, entries ...*uploadinfo.Entry) ([]digest.Digest, int64, error) {
	scope, err := g.access.TokenScope()
	if err != nil {
		return nil, 0, err
	}
	return g.uploads.send(ctx, scope, g.client.UploadIfMissing, entries...)
}

// Claim the whole batch under one lock, then publish our result before
// waiting for others. Overlapping batches can never wait on each other.
// The SDK still handles presence checks, batch limits and streaming.
func (u *uploads) send(ctx context.Context, scope string, send uploadFunc, entries ...*uploadinfo.Entry) ([]digest.Digest, int64, error) {
	var missing []digest.Digest
	var moved int64
	for len(entries) > 0 {
		if err := ctx.Err(); err != nil {
			return missing, moved, err
		}
		batch := &uploadBatch{done: make(chan struct{})}
		var own []*uploadinfo.Entry
		var waiting map[*uploadBatch][]*uploadinfo.Entry
		u.mu.Lock()
		if u.active == nil {
			u.active = make(map[uploadKey]*uploadBatch, len(entries))
		}
		for _, e := range entries {
			// REAPI's empty blob is implicit. Never wait for another
			// action just because both contain an empty directory.
			if e.Digest.IsEmpty() {
				continue
			}
			key := uploadKey{scope, e.Digest}
			if prior := u.active[key]; prior != nil {
				if prior != batch {
					if waiting == nil {
						waiting = make(map[*uploadBatch][]*uploadinfo.Entry)
					}
					waiting[prior] = append(waiting[prior], e)
				}
				continue
			}
			u.active[key] = batch
			own = append(own, e)
		}
		u.mu.Unlock()
		if len(own) > 0 {
			sent, n, err := send(ctx, own...)
			u.mu.Lock()
			for _, e := range own {
				delete(u.active, uploadKey{scope, e.Digest})
			}
			if len(u.active) == 0 {
				u.active = nil
			}
			batch.ok = err == nil
			close(batch.done)
			u.mu.Unlock()
			missing = append(missing, sent...)
			moved += n
			if err != nil {
				return missing, moved, err
			}
		}
		// An owner may have been canceled or lost a source file. Recheck
		// just its digests using our own context and source paths.
		entries = nil
		for prior, shared := range waiting {
			select {
			case <-ctx.Done():
				return missing, moved, ctx.Err()
			case <-prior.done:
				if !prior.ok {
					entries = append(entries, shared...)
				}
			}
		}
	}
	return missing, moved, nil
}
