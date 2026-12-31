package dice

import (
	"context"
	"sync"
	"sync/atomic"
)

// IsIdle reports whether all closing transactions have drained their work.
// As in Buck2, open transactions may be running computations while idle.
func (e *Engine[I]) IsIdle() bool {
	e.idleMu.Lock()
	defer e.idleMu.Unlock()
	return len(e.closing) == 0
}

// WaitForIdle waits for the cancellations pending when the call snapshots
// the engine. Later closes do not extend this wait. Cancelling ctx releases
// only this caller. Open transactions still need to be closed by their owner.
func (e *Engine[I]) WaitForIdle(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.idleMu.Lock()
	pending := make([]chan struct{}, 0, len(e.closing))
	for tx, done := range e.closing {
		if done == nil {
			done = make(chan struct{})
			e.closing[tx] = done
		}
		pending = append(pending, done)
	}
	e.idleMu.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// A cancelled request can leave workers behind after releasing its read
// lock. Count them so an uncontended Close can skip registration.
type requestDrain struct {
	workers    sync.WaitGroup
	pending    atomic.Int32
	registered bool // written under idleMu and life.RLock, read under life.Lock
}

// Registration precedes cancellation so a worker observing cancellation
// cannot run cleanup before it becomes visible to WaitForIdle.
func (tx *Transaction[I]) lockForClose() {
	if tx.life.TryLock() {
		if tx.drain.pending.Load() != 0 {
			tx.registerClose()
		}
		tx.cancel()
		return
	}
	tx.life.RLock()
	if tx.engine != nil {
		tx.registerClose()
	}
	tx.cancel()
	tx.life.RUnlock()
	tx.life.Lock()
}

// Called under the transaction's lifetime lock. Concurrent Close calls
// share one entry, and only a waiter allocates its notification channel.
func (tx *Transaction[I]) registerClose() {
	e := tx.engine
	e.idleMu.Lock()
	defer e.idleMu.Unlock()
	if e.closing == nil {
		e.closing = make(map[*Transaction[I]]chan struct{})
	}
	if _, exists := e.closing[tx]; !exists {
		e.closing[tx] = nil
		tx.drain.registered = true
	}
}

// Finish the cancellation before waiting for graph maintenance. The
// transaction's lifetime lock excludes any further registrations.
func (tx *Transaction[I]) unregisterClose() {
	e := tx.engine
	e.idleMu.Lock()
	if done := e.closing[tx]; done != nil {
		close(done)
	}
	delete(e.closing, tx)
	e.idleMu.Unlock()
}
