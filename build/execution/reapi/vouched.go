package reapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/access"
)

// mark is what tells the grid a daemon learnt of apart from another: a
// file of the daemon's own making, which no one else sends, held in the
// grid's storage. A grid made anew, or emptied, does not hold it; the
// grid it was sent to holds it for as long as it is asked about, since
// Buildbarn's storage keeps what it is asked whether it holds as it keeps
// what is new (FindMissing refreshes a blob into its newest block,
// bb-storage pkg/blobstore/local/flat_blob_access.go, at ae61334).
//
// This is Pants's check that a cache hit's outputs are still in the store
// (CacheContentBehavior::Validate, process_execution/src/lib.rs, at
// 511d4a7), asked of one file for every answer a daemon kept: what it
// misses, a grid that let some files go and kept others, is found by the
// action handed what is gone (execution.ErrNotKept), as before.
type mark struct {
	mu   sync.Mutex
	held *digest.Digest
}

var _ execution.Vouching = (*Grid)(nil)

// Vouch implements execution.Vouching: the grid is the one it was where it
// still holds the mark sent to it when it was last asked. Where it does
// not, what the daemon saw it hold is let go of, and a new mark is sent.
func (g *Grid) Vouch(ctx context.Context) (same bool, err error) {
	ctx = access.Watch(ctx)
	defer func() { err = g.said(ctx, err) }()
	g.mark.mu.Lock()
	defer g.mark.mu.Unlock()
	if g.mark.held != nil {
		missing, err := g.client.MissingBlobs(ctx, []digest.Digest{*g.mark.held})
		if err != nil {
			return false, fmt.Errorf("reapi: asking the grid whether it is the one the daemon learnt of: %w", err)
		}
		if len(missing) == 0 {
			return true, nil
		}
		g.mark.held = nil
		g.letGo()
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return false, err
	}
	sent, err := g.client.WriteBlob(ctx, []byte("frontseat: a daemon's mark of the grid it learns of, "+hex.EncodeToString(nonce)+"\n"))
	if err != nil {
		return false, fmt.Errorf("reapi: marking the grid the daemon learns of: %w", err)
	}
	g.mark.held = &sent
	return false, nil
}
