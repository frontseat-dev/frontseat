package dice

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

type joined int

func (joined) Equal(a, b []int) bool { return slices.Equal(a, b) }
func (k joined) Compute(c *Computations[*blockingInput]) ([]int, error) {
	if k == 0 {
		return ComputeJoin(c, []blockingKey{2, 1, 2})
	}
	_, err := ComputeJoin(c, []joined{0, k})
	return nil, err
}

func TestNestedJoinSharesAndOrdersReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		go func() { <-in.started; <-in.started; close(in.release) }()
		got, err := ComputeMany(tx, []joined{0}, 2)
		if err != nil || !slices.Equal(got[0], []int{2, 1, 2}) || in.calls.Load() != 2 {
			t.Fatal(got, err, in.calls.Load())
		}
		u := tx.engine.Updater(in)
		ChangedTo(u, blockingKey(2), 8)
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		v, err := Compute(next, joined(0))
		if err != nil || !slices.Equal(v, []int{8, 1, 8}) {
			t.Fatal(v, err)
		}
	})
}

func TestNestedJoinRejectsParentCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		close(in.release)
		if _, err := ComputeMany(tx, []joined{1}, 4); !errors.Is(err, ErrCycle) || len(tx.engine.graph.nodes) != 0 {
			t.Fatal(err)
		}
		if _, err := ComputeMany(tx, []joined{0}, 4); err != nil {
			t.Fatal(err)
		}
	})
}

type branch int

func (branch) Equal(a, b int) bool { return a == b }
func (k branch) Compute(c *Computations[*blockingInput]) (int, error) {
	if k >= 4 {
		return Compute(c, blockingKey(k))
	}
	values, err := ComputeJoin(c, []branch{2 * k, 2*k + 1})
	if err != nil {
		return 0, err
	}
	return values[0] + values[1], nil
}

func TestNestedJoinRespectsSharedLimit(t *testing.T) {
	for _, limit := range []int{1, 2, 3, 4} {
		synctest.Test(t, func(t *testing.T) {
			tx, in := blockingTransaction(t)
			done := make(chan error, 1)
			go func() {
				values, err := ComputeMany(tx, []branch{1}, limit)
				if err == nil && !slices.Equal(values, []int{22}) {
					t.Errorf("sum = %v", values)
				}
				done <- err
			}()
			synctest.Wait()
			started := len(in.started)
			close(in.release)
			if err := <-done; err != nil || started != limit {
				t.Fatalf("limit %d started %d, error %v", limit, started, err)
			}
		})
	}
}

type failingBranch int

var errBranch = errors.New("branch failed")

func (failingBranch) Equal(a, b int) bool { return a == b }
func (k failingBranch) Compute(c *Computations[*blockingInput]) (int, error) {
	switch k {
	case 0:
		values, err := ComputeJoin(c, []failingBranch{1, 2})
		if err != nil {
			return 0, err
		}
		return values[0] + values[1], nil
	case 1:
		select {
		case <-c.Input.started:
			return 0, errBranch
		case <-c.Done():
			return 0, c.Err()
		}
	default:
		return Compute(c, blockingKey(2))
	}
}

func TestFailedJoinCancelsSiblingAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		keys := []failingBranch{0}
		if _, err := ComputeMany(tx, keys, 2); !errors.Is(err, errBranch) || len(tx.engine.graph.nodes) != 0 {
			t.Fatal(err)
		}
		close(in.release)
		u := tx.engine.Updater(in)
		ChangedTo(u, failingBranch(1), 1)
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ComputeMany(next, keys, 2); err != nil || !slices.Equal(got, []int{3}) || in.calls.Load() != 2 {
			t.Fatal(got, err, in.calls.Load())
		}
	})
}
