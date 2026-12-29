package reapi

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestHostReadsBatchOnlyRequestsWaitingBeforeTheRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads hostReads
		var count atomic.Int32
		var wg sync.WaitGroup
		first := make(chan struct{})
		missing := errors.New("missing")
		read := func(path string) (string, error) {
			if path != "tool" {
				return "independent", nil
			}
			switch count.Add(1) {
			case 1:
				<-first
				return "old", nil
			case 2:
				return "replacement", nil
			case 3:
				return "", missing
			default:
				return "restored", nil
			}
		}
		ask := func(want string) {
			wg.Go(func() {
				if got, err := reads.hash("tool", read); err != nil || got != want {
					t.Errorf("got %q, %v, want %q", got, err, want)
				}
			})
		}
		ask("old")
		synctest.Wait()
		for range 32 {
			ask("replacement")
		}
		synctest.Wait()
		if got, err := reads.hash("other", read); got != "independent" || err != nil {
			t.Fatal(got, err)
		}
		close(first)
		wg.Wait()
		if count.Load() != 2 {
			t.Fatalf("read %d times", count.Load())
		}
		if _, err := reads.hash("tool", read); !errors.Is(err, missing) {
			t.Fatal(err)
		}
		if got, err := reads.hash("tool", read); got != "restored" || err != nil {
			t.Fatal(got, err)
		}
	})
}
