package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/frontseat-dev/frontseat/dice"
)

var rust = flag.String("rust", "", "compiled Buck2 overlap driver")

type gate struct {
	calls   atomic.Int32
	release chan struct{}
	stopped chan struct{}
}

type blocked int

func (k blocked) Compute(c *dice.Computations[*gate]) (int, error) {
	if c.Input.calls.Add(1) == 1 {
		select {
		case <-c.Input.release:
		case <-c.Done():
			close(c.Input.stopped)
			return 0, c.Err()
		}
	}
	return int(k), nil
}
func (blocked) Equal(a, b int) bool { return a == b }

func TestOverlap(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"survivor", "7 7 1\n"},
		{"retry", "7 7 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if got := replay(t, tc.name == "retry"); got != tc.want {
					t.Fatalf("Go result, cached result, calls = %q, want %q", got, tc.want)
				}
			})
			if *rust != "" {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				got, err := exec.CommandContext(ctx, *rust, tc.name).CombinedOutput()
				if err != nil || string(got) != tc.want {
					t.Fatalf("Rust result, cached result, calls = %q, %v, want %q", got, err, tc.want)
				}
			}
		})
	}
}

func replay(t *testing.T, retry bool) string {
	e := dice.NewEngine[*gate]()
	g := &gate{release: make(chan struct{}), stopped: make(chan struct{})}
	const key = blocked(7)
	type result struct {
		value int
		err   error
	}
	start := func(ctx context.Context) (*dice.Transaction[*gate], <-chan result) {
		tx, err := e.Updater(g).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan result, 1)
		go func() {
			v, err := dice.ComputeContext(ctx, tx, key)
			done <- result{v, err}
		}()
		synctest.Wait()
		if len(done) != 0 || g.calls.Load() != 1 {
			t.Fatal("readers did not block on one computation")
		}
		return tx, done
	}
	first, a := start(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	second, b := start(ctx)
	defer second.Close()
	first.Close()
	if !errors.Is((<-a).err, context.Canceled) {
		t.Fatal("first reader did not cancel")
	}
	var answer result
	if retry {
		// Cancel the last reader while its transaction stays alive. A
		// retry in a fresh transaction could hide a polluted snapshot.
		cancel()
		if !errors.Is((<-b).err, context.Canceled) {
			t.Fatal("second reader did not cancel")
		}
		<-g.stopped
		answer.value, answer.err = dice.Compute(second, key)
	} else {
		close(g.release)
		answer = <-b
	}
	if answer.err != nil {
		t.Fatal(answer.err)
	}
	cached, err := dice.Compute(second, key)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintln(answer.value, cached, g.calls.Load())
}
