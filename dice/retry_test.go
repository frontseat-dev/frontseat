package dice

import (
	"errors"
	"testing"
)

// A failed transport request can succeed on retry in the same transaction.
// Calls within a single chain are ordered by the dependency reads.
type retryStep int
type retryCalls [3]int

func (retryStep) Equal(a, b int) bool { return a == b }
func (k retryStep) Compute(c *Computations[*retryCalls]) (int, error) {
	c.Input[k]++
	if k == 0 {
		return 7, nil
	}
	v, err := Compute(c, k-1)
	if err != nil {
		return 0, err
	}
	if k == 1 && c.Input[k] == 1 {
		return 0, errRejected
	}
	return v + 1, nil
}

func TestRequestRetryRetainsOnlyPublishedDependencies(t *testing.T) {
	for _, batch := range []bool{false, true} {
		calls := new(retryCalls)
		tx, err := NewEngine[*retryCalls]().Updater(calls).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		queryRoot := func() (int, error) {
			if batch {
				return Compute(tx, retryStep(2))
			}
			return ComputeContext(t.Context(), tx, retryStep(2))
		}
		if _, err := queryRoot(); !errors.Is(err, errRejected) {
			t.Fatalf("batch %v: first request returned %v", batch, err)
		}
		want := retryCalls{1, 2, 2}
		if batch {
			want[0] = 2
		} // An atomic batch discards its whole failed computation.
		for range 2 {
			got, err := queryRoot()
			if err != nil || got != 9 || *calls != want {
				t.Fatalf("batch %v: got %d, %v, calls %v, want 9 and %v", batch, got, err, *calls, want)
			}
		}
	}
}
