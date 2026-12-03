package reapi_test

import (
	"bytes"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/grpc/codes"

	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
)

// What an action printed beyond what it may be given (StdoutAtMost) is
// not brought from the grid: the result says how much it printed, and
// holds none of it. The controls: what it printed within that, brought
// whole, and an action that says nothing of it, whose output is brought
// whatever its size.
func TestWhatAnActionPrintedBeyondWhatItMayBeGivenIsNotBrought(t *testing.T) {
	for name, c := range map[string]struct {
		atMost  int64
		brought bool
	}{
		"beyond what it may be given":              {9, false},
		"the control: within what it may be given": {10, true},
		"the control: nothing said of it":          {0, true},
	} {
		grid := &reapitest.Keeping{}
		dial := served(t, grid)
		kept := executed(t, dial("frontseat/b"), anAction(t))
		printed := bytes.Repeat([]byte("x"), 10)
		at := grid.Holds(printed)
		grid.Keep("frontseat/b", kept.Action.Hash, &repb.ActionResult{StdoutDigest: at})
		if !c.brought {
			grid.FailReading(at, codes.Internal)
		}
		action := anAction(t)
		action.StdoutAtMost = c.atMost
		got, err := dial("frontseat/b").Execute(t.Context(), action)
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case c.brought && (!bytes.Equal(got.Stdout, printed) || got.StdoutNotBrought != 0):
			t.Errorf("%s: brought %q, not brought %d; want what it printed", name, got.Stdout, got.StdoutNotBrought)
		case !c.brought && (got.Stdout != nil || got.StdoutNotBrought != 10):
			t.Errorf("%s: brought %q, not brought %d; want 10 bytes not brought", name, got.Stdout, got.StdoutNotBrought)
		}
	}
}
