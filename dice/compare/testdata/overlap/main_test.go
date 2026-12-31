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

type markerReader int

func (markerReader) Compute(c *dice.Computations[*gate]) (int, error) {
	c.Input.calls.Add(1)
	return dice.Compute(c, marker{})
}
func (markerReader) Equal(a, b int) bool { return a == b }

type blocked int

type marker struct {
	dice.InjectedKey[*gate, int]
	id int
}

func (marker) Equal(a, b int) bool { return a == b }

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
		{"older", "7 7 1\n"},
		{"newer", "7 7 1\n"},
		{"forced", "7 7 2\n"},
		{"restore", "7 7 8 3\n"},
		{"unread", "7 7 8 2\n"},
		{"adjacent", "7 7 8 2\n"},
		{"successive", "7 7 8 2\n"},
		{"inherited", "7 7 7 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if got := replay(t, tc.name); got != tc.want {
					t.Fatalf("Go replay = %q, want %q", got, tc.want)
				}
			})
			if *rust != "" {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				got, err := exec.CommandContext(ctx, *rust, tc.name).CombinedOutput()
				if err != nil || string(got) != tc.want {
					t.Fatalf("Rust replay = %q, %v, want %q", got, err, tc.want)
				}
			}
		})
	}
}

func replay(t *testing.T, scenario string) string {
	e := dice.NewEngine[*gate]()
	g := &gate{release: make(chan struct{}), stopped: make(chan struct{})}
	switch scenario {
	case "restore", "unread", "adjacent", "successive", "inherited":
		return restore(t, e, g, scenario)
	}
	const key = blocked(7)
	if scenario == "older" || scenario == "newer" || scenario == "forced" {
		close(g.release)
		first, err := e.Updater(g).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		u := e.Updater(g)
		if scenario == "forced" {
			err = dice.Changed(u, key)
		} else {
			err = dice.ChangedTo(u, marker{}, 8)
		}
		if err != nil {
			t.Fatal(err)
		}
		second, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if scenario != "forced" {
			if _, err := dice.Compute(first, marker{}); !errors.Is(err, dice.ErrMissingInjectedValue) {
				t.Fatalf("first transaction should have no marker, got %v", err)
			}
			if v, err := dice.Compute(second, marker{}); err != nil || v != 8 {
				t.Fatalf("second transaction marker = %d, %v", v, err)
			}
		}
		if scenario == "newer" {
			first, second = second, first
		}
		defer second.Close()
		value, err := dice.Compute(first, key)
		first.Close()
		if err != nil {
			t.Fatal(err)
		}
		again, err := dice.Compute(second, key)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintln(value, again, g.calls.Load())
	}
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
	if scenario == "retry" {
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

func restore(t *testing.T, e *dice.Engine[*gate], g *gate, scenario string) string {
	supply := func(key marker, value int) *dice.Transaction[*gate] {
		t.Helper()
		u := e.Updater(g)
		if err := dice.ChangedTo(u, key, value); err != nil {
			t.Fatal(err)
		}
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		return tx
	}
	read := func(tx *dice.Transaction[*gate], k markerReader) int {
		t.Helper()
		v, err := dice.Compute(tx, k)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := supply(marker{}, 7)
	if scenario == "inherited" {
		other := marker{id: 8}
		survivor := supply(other, 1)
		parent := supply(other, 2)
		original := read(first, 1)
		first.Close()
		child := supply(other, 3)
		parent.Close()
		inherited := read(child, 1)
		child.Close()
		return fmt.Sprintln(original, inherited, read(survivor, 1), g.calls.Load())
	}
	if scenario == "adjacent" || scenario == "successive" {
		middle := supply(marker{id: 8}, 8)
		if _, err := dice.Compute(first, marker{id: 8}); !errors.Is(err, dice.ErrMissingInjectedValue) {
			t.Fatalf("unexpected marker in first snapshot: %v", err)
		}
		if v, err := dice.Compute(middle, marker{id: 8}); err != nil || v != 8 {
			t.Fatalf("middle marker = %d, %v", v, err)
		}
		var next *dice.Transaction[*gate]
		if scenario == "successive" {
			next = supply(marker{id: 8}, 9)
			if v, err := dice.Compute(next, marker{id: 8}); err != nil || v != 9 {
				t.Fatalf("next marker = %d, %v", v, err)
			}
		}
		latest := supply(marker{}, 8)
		original := read(first, 1)
		first.Close()
		if next != nil {
			if v := read(middle, 1); v != 7 {
				t.Fatal(v)
			}
			middle.Close()
			middle = next
		}
		return fmt.Sprintln(original, read(middle, 1), read(latest, 1), g.calls.Load())
	}
	if scenario == "restore" {
		if v := read(first, 0); v != 7 {
			t.Fatal(v)
		}
	}
	middle := supply(marker{}, 8)
	latest := supply(marker{}, 7)
	original := read(first, 1)
	first.Close()
	restored := read(latest, 1)
	changed := read(middle, 1)
	return fmt.Sprintln(original, restored, changed, g.calls.Load())
}
