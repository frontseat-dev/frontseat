package poll

import (
	"context"
	"slices"
	"testing"
	"time"
)

// waited asks what is asked until it is done the ninth time (the
// twentieth, with a deadline), and
// returns each wait it was asked to wait between, waiting none.
func waited(t *testing.T, ctx context.Context, first, most time.Duration) []time.Duration {
	t.Helper()
	var waits []time.Duration
	asked := 0
	err := backing(ctx, first, most, func() (bool, error) {
		asked++
		_, deadline := ctx.Deadline()
		return asked == 9 && !deadline || asked == 20, nil
	}, func(wait time.Duration) <-chan time.Time {
		waits = append(waits, wait)
		now := make(chan time.Time, 1)
		now <- time.Time{}
		return now
	})
	if err != nil {
		t.Fatal(err)
	}
	return waits
}

// What is asked while it is not done is asked after a wait that doubles
// each time, from the first up to the most, and then after the most
// each time. The control is the same asked at one interval (Until's
// case of it), whose waits do not grow.
func TestWhatIsAskedAgainIsAskedLessAndLessOftenUpToTheMost(t *testing.T) {
	ms := time.Millisecond
	if got, want := waited(t, context.Background(), 100*ms, 2000*ms), []time.Duration{100 * ms, 200 * ms, 400 * ms, 800 * ms, 1600 * ms, 2000 * ms, 2000 * ms, 2000 * ms}; !slices.Equal(got, want) {
		t.Errorf("waited %v, want %v", got, want)
	}
	if got, want := waited(t, context.Background(), 100*ms, 100*ms), slices.Repeat([]time.Duration{100 * ms}, 8); !slices.Equal(got, want) {
		t.Errorf("at one interval, waited %v, want %v", got, want)
	}
}

// Where a wait would end near the caller's deadline or past it, what is
// asked is asked after the first wait again, as at one interval: what
// is done just before the deadline is found done. Here no time passes,
// so the deadline stays an hour away: the waits double until one would
// end past it, and from then on are the first. The control is the same
// asked with no deadline, whose waits keep doubling.
func TestNearADeadlineWhatIsAskedIsAskedAsOftenAsAtFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	first := 100 * time.Millisecond
	waits := waited(t, ctx, first, 10*time.Hour)
	near := slices.Index(waits[1:], first) + 1
	if near < 1 {
		t.Fatalf("waited %v with an hour left, want the first wait again once one would end past it", waits)
	}
	if 2*waits[near-1]+first < time.Hour-time.Minute {
		t.Errorf("waited %v: went back to the first wait before one would have ended near the deadline", waits)
	}
	for _, wait := range waits[near:] {
		if wait != first {
			t.Errorf("waited %v: want only the first wait once near the deadline", waits)
			break
		}
	}
	if waits := waited(t, context.Background(), first, 10*time.Hour); slices.Contains(waits[1:], first) {
		t.Errorf("with no deadline, waited %v: want each wait to double", waits)
	}
}
