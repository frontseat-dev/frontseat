package reapi_test

import (
	"bytes"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/grpc/codes"

	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi"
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
		grid, dial, _, printed, at := keptPrinting(t)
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

// The digest the grid holds what an action printed by is said with the
// answer (StdoutHeld), so that the daemon can keep an answer that
// printed much by it; the control, an answer whose output came inline
// with no digest, says none.
func TestTheDigestTheGridHoldsWhatAnActionPrintedByIsSaid(t *testing.T) {
	grid, dial, kept, printed, at := keptPrinting(t)
	got, err := dial("frontseat/b").Execute(t.Context(), anAction(t))
	if err != nil {
		t.Fatal(err)
	}
	if got.StdoutHeld.Hash != at.GetHash() || got.StdoutHeld.Size != at.GetSizeBytes() || !bytes.Equal(got.Stdout, printed) {
		t.Errorf("said %+v, with %q; want %v, with what it printed", got.StdoutHeld, got.Stdout, at)
	}
	grid.Keep("frontseat/b", kept, &repb.ActionResult{StdoutRaw: printed})
	if got, err = dial("frontseat/b").Execute(t.Context(), anAction(t)); err != nil {
		t.Fatal(err)
	}
	if got.StdoutHeld.Hash != "" || !bytes.Equal(got.Stdout, printed) {
		t.Errorf("an output given inline said %+v; want no digest", got.StdoutHeld)
	}
}

// keptPrinting is a grid that kept an action's answer, which printed ten
// bytes it holds by their digest: the grid, a dial of it, the action's
// hash, what it printed and its digest.
func keptPrinting(t *testing.T) (*reapitest.Keeping, func(string, ...string) *reapi.Grid, string, []byte, *repb.Digest) {
	grid := &reapitest.Keeping{}
	dial := served(t, grid)
	kept := executed(t, dial("frontseat/b"), anAction(t))
	printed := bytes.Repeat([]byte("x"), 10)
	at := grid.Holds(printed)
	grid.Keep("frontseat/b", kept.Action.Hash, &repb.ActionResult{StdoutDigest: at})
	return grid, dial, kept.Action.Hash, printed, at
}
