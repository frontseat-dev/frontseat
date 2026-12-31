package dice

import (
	"context"
	"sync/atomic"
)

const (
	childPending uint32 = iota
	childAwaited
	childDropped
)

type spawnedChild struct {
	done   chan struct{}
	cancel context.CancelCauseFunc
	state  atomic.Uint32
	accept func()
}

// Spawned starts one child immediately and returns its await function.
// The child borrows its parent's worker until awaited. Resuming the
// parent with another DICE operation or returning from the key drops
// an unawaited child and drains it. A later await returns context.Canceled.
// Await is safe to call repeatedly within the parent computation.
// Only the parent merges dependencies, exactly once. Child evaluation
// data stays local. An abandoned child contributes no edges or errors.
func Spawned[I, T any](c *Computations[I], compute func(*Computations[I]) (T, error)) func() (T, error) {
	c.finishChild()
	ctx, cancel := context.WithCancelCause(c.Context)
	task := &spawnedChild{done: make(chan struct{}), cancel: cancel}
	c.child = task
	w := c.reads.worker
	record := &reads[dependency[I], any]{worker: w}
	if a := c.reads.activity; a != nil {
		record.activity = &activity{options: a.options, key: a.key, guard: a.guard}
	}
	child := &Computations[I]{Context: ctx, Input: c.Input, reads: record}
	task.accept = func() {
		r := c.reads
		if r.failed == nil {
			r.failed = record.failed
		}
		offset := len(r.result.deps)
		r.result.deps = append(r.result.deps, record.result.deps...)
		for _, span := range record.result.joins {
			r.result.joins = append(r.result.joins, joinSpan{offset + span.first, offset + span.end})
		}
	}
	var value T
	// A child may exit without returning from compute. Never report
	// the zero value as a successful answer in that case.
	err := context.Canceled
	// Keep the worker identity for cycle detection. Only this child borrows
	// it until done closes. Sibling workers keep their original contexts.
	parent := w.revision
	local := *parent
	local.ctx, local.cancel = ctx, cancel
	w.graph.options.spawn(func() {
		defer close(task.done)
		defer cancel(nil)
		w.revision = &local
		defer func() { w.revision = parent }()
		defer child.endComputation()
		value, err = compute(child)
	})
	return func() (T, error) {
		if !task.state.CompareAndSwap(childPending, childAwaited) && task.state.Load() == childDropped {
			var zero T
			return zero, context.Canceled
		}
		<-task.done
		return value, err
	}
}

// The parent is leaving its scope, possibly through runtime.Goexit.
// Even a child being awaited elsewhere must release the borrowed worker.
func (c *Computations[I]) endComputation() {
	if c.child != nil {
		c.child.cancel(nil)
		c.finishChild()
	}
}

func (c *Computations[I]) finishChild() {
	task := c.child
	if task == nil {
		return
	}
	dropped := task.state.CompareAndSwap(childPending, childDropped)
	if dropped {
		task.cancel(nil)
	}
	<-task.done
	if !dropped {
		task.accept()
	}
	task.accept = nil
	c.child = nil
}
