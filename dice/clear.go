package dice

import "errors"

// ErrCleared reports a request on a transaction predating Clear.
var ErrCleared = errors.New("dice transaction cleared")

// Clear immediately discards computed values and dependency edges across
// the engine. It advances the version, keeping asserted inputs and explicit
// invalidation history. Staged changes still take effect at Commit.
// Existing transactions must still be closed. Their
// in-flight computations may finish on detached graphs, but their callers
// receive ErrCleared and later transactions cannot inherit those results.
func (u *TransactionUpdater[I]) Clear() {
	e := u.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	previous := e.graph
	previous.publish.Lock()
	defer previous.publish.Unlock()
	next := newGraph(previous.equal)
	next.options = previous.options
	next.revision = previous.revision + 1
	next.invalidations = previous.invalidations.fork()
	if next.invalidations != nil {
		next.invalidations.version++
	}
	for key, n := range previous.allNodes() {
		if n.asserted != nil && previous.current(key, n) {
			next.ensureNode(key)
			next.core.branches[0].assertions[key] = []coreEntry{{1, n.changed}}
			next.install(key, &n.result, nil)
			kept := next.node(key)
			kept.paged, kept.keepResident = n.paged, n.keepResident
		}
	}
	e.graph = next
	e.active = nil
	e.epoch++
	e.readers = 0
	if e.cleared != nil {
		e.cleared.Store(true)
		e.cleared = nil
	}
}

// Called with the view's read lock held. Check both on entry and on
// return so a concurrent Clear does not have to wait for key execution.
func (tx *Transaction[I]) status() error {
	if tx.snapshot == nil {
		return ErrClosed
	}
	if tx.cleared.Load() {
		return ErrCleared
	}
	return nil
}
