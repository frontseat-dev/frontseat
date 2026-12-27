package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type countedListing struct {
	execution.Executor
	asked int
	fail  bool
}

func (l *countedListing) List(context.Context, execution.Held) (map[string]execution.Held, error) {
	l.asked++
	if l.fail {
		return nil, execution.ErrNotKept
	}
	return map[string]execution.Held{"a.pb.go": {Digest: execution.Digest{Hash: "file", Size: 1}}}, nil
}
func TestAGeneratedListingIsForgottenAndExpires(t *testing.T) {
	grid := &countedListing{}
	now := time.Unix(0, 0)
	r := Remembering{Executor: grid, now: func() time.Time { return now }}
	root := execution.Held{Digest: execution.Digest{Hash: "root", Size: 1}, Directory: true}
	ask := func() {
		t.Helper()
		if _, err := r.List(t.Context(), root); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	ask()
	if grid.asked != 1 {
		t.Fatalf("not cached: %d", grid.asked)
	}
	r.Forget()
	ask()
	if grid.asked != 2 {
		t.Fatalf("forget failed: %d", grid.asked)
	}
	now = now.Add(execution.CacheLifetime)
	ask()
	if grid.asked != 3 {
		t.Fatalf("expiration failed: %d", grid.asked)
	}
	grid.fail = true
	other := root
	other.Digest.Hash = "missing"
	if _, err := r.List(t.Context(), other); !errors.Is(err, execution.ErrNotKept) {
		t.Fatal(err)
	}
	grid.fail = false
	ask()
	if grid.asked != 5 {
		t.Fatalf("missing-CAS did not clear listings: %d", grid.asked)
	}
}
