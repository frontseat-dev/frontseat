package testrun_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testrun"
)

// No more tests run beside each other than there are places, and each
// place is given back when its test has ended: of six tests given two
// places, never more than two are running, and all six run. The control
// is the same six given six places, of which more than two run at once.
func TestNoMoreTestsRunBesideEachOtherThanThereArePlaces(t *testing.T) {
	most := func(t *testing.T, places int) int32 {
		var running, most atomic.Int32
		var ran atomic.Int32
		given := testrun.AtOnce(places)
		t.Run("beside", func(t *testing.T) {
			for range 6 {
				t.Run("one", func(t *testing.T) {
					given.Beside(t)
					now := running.Add(1)
					for {
						seen := most.Load()
						if now <= seen || most.CompareAndSwap(seen, now) {
							break
						}
					}
					// Long enough for every test with a place to be
					// running at once.
					time.Sleep(100 * time.Millisecond)
					running.Add(-1)
					ran.Add(1)
				})
			}
		})
		if ran.Load() != 6 {
			t.Fatalf("%d of six tests ran", ran.Load())
		}
		return most.Load()
	}
	if got := most(t, 2); got > 2 {
		t.Errorf("%d tests ran at once with two places", got)
	}
	if got := most(t, 6); got <= 2 {
		t.Errorf("%d tests ran at once with six places, want more than two: the bound is the places', not the tests'", got)
	}
}
