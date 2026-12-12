// Package poll asks again, at an interval, until what is asked is done:
// the one loop of asking, waiting and asking again, for what can only be
// asked after (a sandbox, a workspace, a socket, a grid, the stack's
// container). What to ask, when to give up and what to say then are
// each caller's.
package poll

import (
	"context"
	"time"
)

// Until calls try now and then again after each interval, until it
// says it is done or fails, and returns its error. Where ctx ends while
// it waits, it returns ctx's error (ctx.Err()), and calls try no more.
func Until(ctx context.Context, every time.Duration, try func() (done bool, err error)) error {
	return Backing(ctx, every, every, try)
}

// Backing asks as Until does, waiting first after the first time it
// asks and twice as long after each time after it, up to most: what a
// provider is slow to come to, or never comes to, is asked of it less
// and less often, so that many waiting at once, or one waiting for
// ever, do not become a load of their own on the provider. Where a wait
// and an asking as long as the last would end within first of ctx's
// deadline, or past it, it asks after
// first again, as Until does, so that what comes to be done just before
// the deadline is most often still found done: the next asking may take
// longer than the last, which nothing foresees.
func Backing(ctx context.Context, first, most time.Duration, try func() (done bool, err error)) error {
	return backing(ctx, first, most, try, func(wait time.Duration) <-chan time.Time { return time.After(wait) })
}

// backing is Backing, waiting on what after gives for each wait.
func backing(ctx context.Context, first, most time.Duration, try func() (done bool, err error), after func(time.Duration) <-chan time.Time) error {
	wait := first
	for {
		asked := time.Now()
		done, err := try()
		if done || err != nil {
			return err
		}
		// Asking again takes about as long as asking took.
		next := wait
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait+first+time.Since(asked) {
			next = first
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-after(next):
		}
		wait = min(2*wait, most)
	}
}

// Tries asks holds once, then again after each interval, up to tries
// more times, and says whether it held. It returns ctx's error where ctx
// ends while it waits.
func Tries(ctx context.Context, tries int, every time.Duration, holds func() bool) (bool, error) {
	held, tried := false, 0
	err := Until(ctx, every, func() (bool, error) {
		if held = holds(); held || tried >= tries {
			return true, nil
		}
		tried++
		return false, nil
	})
	return held, err
}
