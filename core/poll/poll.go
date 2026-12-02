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
	for {
		done, err := try()
		if done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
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
