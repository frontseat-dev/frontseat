package telemetry

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
)

// flushes are the sending a process's providers were asked to do at once
// (Flush), which outlives a Flush that stopped waiting for it, until the
// providers are let go of (Flushed).
type flushes struct {
	mu sync.Mutex
	// ended is set once Flushed has begun: nothing more is sent.
	ended bool
	// going are the sendings under way.
	going sync.WaitGroup
	// sending is what each is given: the exporters' own time limits
	// bound it, never a Flush's, and Flushed gives up what is still
	// going (abandon).
	sending context.Context
	abandon context.CancelFunc
}

// flusher is a provider that can send what it holds at once, as the
// SDK's tracer, meter and logger providers can.
type flusher interface {
	ForceFlush(context.Context) error
}

// Flush has each provider send what it holds now, the three at once, and
// returns once all of it is sent or within has passed, whichever is
// first. What is not sent by then is not given up: it is sent as it
// would have been, bounded by the exporters' own time limits, and is
// what the providers export next. A collector that is slow or not there
// holds the caller within and no longer. With no provider that can
// send, it does nothing; and nothing once Flushed has begun.
//
// What is sent is what has ended by the call: a span is sent once it
// has ended, so the caller ends the spans it wants sent first.
func (s *Signals) Flush(within time.Duration) {
	if s == nil {
		return
	}
	var all []flusher
	for _, provider := range []any{s.Traces, s.Metrics, s.Logs} {
		if f, ok := provider.(flusher); ok {
			all = append(all, f)
		}
	}
	if len(all) == 0 {
		return
	}
	f := &s.flushes
	if f.sending == nil {
		return
	}
	sent := make(chan struct{}, len(all))
	f.mu.Lock()
	if f.ended {
		f.mu.Unlock()
		return
	}
	for _, provider := range all {
		f.going.Go(func() {
			defer func() { sent <- struct{}{} }()
			// Said where the batcher says what it could not export,
			// unless Flushed gave it up.
			if err := provider.ForceFlush(f.sending); err != nil && f.sending.Err() == nil {
				otel.Handle(err)
			}
		})
	}
	f.mu.Unlock()
	ceiling := time.NewTimer(within)
	defer ceiling.Stop()
	for range all {
		select {
		case <-sent:
		case <-ceiling.C:
			return
		}
	}
}

// Flushed waits for every sending a Flush began to end, for half the
// time ctx leaves, and then gives up what is still going and waits for
// it to return; Flush sends nothing afterwards. What lets go of the
// providers calls it first, with the time it is given to let go of
// them, so that nothing of a Flush uses one that was shut down and the
// providers are left the other half to shut down in: given a context
// that has ended, the SDK's providers say they are shut down and leave
// their exporters running. The SDK's own export of a batch a Flush
// gave up holds the batch's lock, which shutting the provider down
// takes before it shuts the exporter.
func (s *Signals) Flushed(ctx context.Context) {
	if s == nil {
		return
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Now().Add(time.Until(deadline)/2))
		defer cancel()
	}
	f := &s.flushes
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	done := make(chan struct{})
	go func() {
		f.going.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	if f.abandon != nil {
		f.abandon()
	}
	<-done
}
