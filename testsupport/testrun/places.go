package testrun

import (
	"testing"
	"time"
)

// Places bounds how many tests of one program use a shared provider at
// once: each makes what it makes there, named by its own id, and one
// gateway and one container runtime make it all.
type Places chan struct{}

// AtOnce is places for so many tests beside each other.
func AtOnce(tests int) Places { return make(Places, tests) }

// Beside runs the test beside others (t.Parallel), once one of the
// places is free, and keeps the place until the test and its cleanup,
// the ending of what it made among it, have ended. How long the test
// took is counted by Go from when it was let run beside the others, the
// wait for a place within it: the test logs that wait, so that a time
// of a minute is read as the queue's or as its own. It bounds the tests
// running at once, not what the provider holds: what is still ending
// after its delete is the provider's for a while.
func (p Places) Beside(t *testing.T) {
	t.Helper()
	t.Parallel()
	asked := time.Now()
	p <- struct{}{}
	t.Cleanup(func() { <-p })
	if waited := time.Since(asked); waited >= time.Second {
		t.Logf("waited %s for a place beside the others, which is in the time this test is said to have taken", waited.Round(time.Second))
	}
}
