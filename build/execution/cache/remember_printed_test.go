package cache_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
)

// holding is a grid that keeps what each action printed by its digest,
// says the digest with the answer where told to, and hands a file back
// by its digest, counting each it was asked to run and each it handed
// back.
type holding struct {
	prints   int
	unsaid   bool
	gone     bool
	lies     bool
	ran      map[string]int
	handed   map[execution.Digest]int
	contents map[execution.Digest][]byte
}

func (h *holding) Prepare(_ context.Context, action execution.Action) (execution.Prepared, error) {
	return byKey(h, action, fmt.Sprint(action.Label, action.Arguments)), nil
}

func (h *holding) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	if h.ran == nil {
		h.ran = map[string]int{}
	}
	h.ran[action.Label]++
	printed := bytes.Repeat([]byte(action.Label), h.prints/len(action.Label)+1)[:h.prints]
	held := h.hold(printed)
	if h.lies {
		// The digest of other bytes as long.
		held = h.hold(bytes.Repeat([]byte("?"), h.prints))
	}
	result := execution.Result{Stdout: printed}
	if !h.unsaid {
		result.StdoutHeld = held
	}
	return result, nil
}

// hold keeps content by its digest.
func (h *holding) hold(content []byte) execution.Digest {
	sum := sha256.Sum256(content)
	held := execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(content))}
	if h.contents == nil {
		h.contents = map[execution.Digest][]byte{}
	}
	h.contents[held] = content
	return held
}

func (h *holding) Materialize(_ context.Context, file execution.Held, into string) error {
	if h.handed == nil {
		h.handed = map[execution.Digest]int{}
	}
	h.handed[file.Digest]++
	content, there := h.contents[file.Digest]
	if !there || h.gone {
		return fmt.Errorf("%s: %w", file.Digest.Hash, execution.ErrNotKept)
	}
	return os.WriteFile(into, content, 0o600)
}

// An action that printed more than the daemon keeps of an answer, whose
// grid said the digest it holds that by, is answered again without the
// grid being asked to run it: what it printed is brought again by that
// digest. So an evaluation whose tool prints a module's whole graph is
// asked of no grid in a build in which nothing changed.
func TestAnAnswerThatPrintedMuchIsGivenAgainWithWhatItPrintedBroughtByItsDigest(t *testing.T) {
	grid := &holding{prints: 1 << 20}
	kept := &cache.Remembering{Executor: grid}

	first := asked(t, kept, "//cli:go.evaluate/graph/worker", "go", "list")
	again := asked(t, kept, "//cli:go.evaluate/graph/worker", "go", "list")

	if grid.ran["//cli:go.evaluate/graph/worker"] != 1 {
		t.Errorf("the grid was asked to run it %d times; want once", grid.ran["//cli:go.evaluate/graph/worker"])
	}
	if !again.Cached || !bytes.Equal(again.Stdout, first.Stdout) {
		t.Errorf("answered again with %d bytes, kept %v; want the %d it printed, kept", len(again.Stdout), again.Cached, len(first.Stdout))
	}
	if grid.handed[first.StdoutHeld] != 1 {
		t.Errorf("what it printed was brought %d times; want once, for the answer given again", grid.handed[first.StdoutHeld])
	}
	// The control: an action that changed is asked of the grid.
	asked(t, kept, "//cli:go.evaluate/graph/worker", "go", "list", "-e")
	if grid.ran["//cli:go.evaluate/graph/worker"] != 2 {
		t.Errorf("an action with other arguments was run %d times in all; want it run", grid.ran["//cli:go.evaluate/graph/worker"])
	}
}

// One whose grid said no digest for what it printed is asked each time,
// as before, and so is one whose grid said the digest of other bytes;
// and one whose grid let what it printed go is asked again, and never
// answered without it.
func TestAnAnswerThatPrintedMuchIsAskedAgainWhereWhatItPrintedCannotBeBrought(t *testing.T) {
	for name, grid := range map[string]*holding{
		"no digest said":            {prints: 1 << 20, unsaid: true},
		"the digest of other bytes": {prints: 1 << 20, lies: true},
		"what it printed let go":    {prints: 1 << 20},
		"the control, a little":     {prints: 1 << 10, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			kept := &cache.Remembering{Executor: grid}
			asked(t, kept, "//a:go.evaluate/graph/worker")
			if name == "what it printed let go" {
				grid.gone = true
			}
			again := asked(t, kept, "//a:go.evaluate/graph/worker")
			want := 2
			if name == "the control, a little" {
				want = 1
			}
			if grid.ran["//a:go.evaluate/graph/worker"] != want {
				t.Errorf("the grid was asked to run it %d times; want %d", grid.ran["//a:go.evaluate/graph/worker"], want)
			}
			if want := bytes.Repeat([]byte("//a:go.evaluate/graph/worker"), grid.prints)[:grid.prints]; !bytes.Equal(again.Stdout, want) {
				t.Errorf("answered with %d bytes other than it printed; want the %d it printed", len(again.Stdout), grid.prints)
			}
		})
	}
}

// A little file brought of the grid, as what an evaluation's tool left
// for its Plan, is brought once and then known by its digest; another is
// brought, and so is one larger than an answer keeps, each time.
func TestALittleFileBroughtOnceIsNotBroughtAgain(t *testing.T) {
	grid := &holding{}
	kept := &cache.Remembering{Executor: grid}
	little := execution.Held{Digest: grid.hold([]byte("package main // a test main"))}
	other := execution.Held{Digest: grid.hold([]byte("package main // another"))}
	large := execution.Held{Digest: grid.hold(bytes.Repeat([]byte("x"), 1<<20))}

	for range 2 {
		for _, file := range []execution.Held{little, other, large} {
			content, err := kept.Bring(context.Background(), file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(content, grid.contents[file.Digest]) {
				t.Fatalf("brought %d bytes; want the %d it holds", len(content), file.Digest.Size)
			}
		}
	}
	if grid.handed[little.Digest] != 1 || grid.handed[other.Digest] != 1 {
		t.Errorf("the little files were brought %d and %d times; want each once", grid.handed[little.Digest], grid.handed[other.Digest])
	}
	if grid.handed[large.Digest] != 2 {
		t.Errorf("the large file was brought %d times; want each time", grid.handed[large.Digest])
	}
	// What is let go is brought again.
	kept.Forget()
	if _, err := kept.Bring(context.Background(), little); err != nil {
		t.Fatal(err)
	}
	if grid.handed[little.Digest] != 2 {
		t.Errorf("a file brought after everything was let go was brought %d times in all; want twice", grid.handed[little.Digest])
	}
	if _, err := kept.Bring(context.Background(), execution.Held{Digest: execution.Digest{Hash: "gone", Size: 4}}); !errors.Is(err, execution.ErrNotKept) {
		t.Errorf("a file the grid does not hold was brought: %v", err)
	}
}
