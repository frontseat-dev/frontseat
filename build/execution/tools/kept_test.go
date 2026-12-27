package tools_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
)

// lettingGo is a grid that installs a tool anew each time it is asked,
// as a tree of its own, and, once told, refuses an ask of mise handed a
// tree it installed before (execution.ErrNotKept), as Buildbarn refuses an
// input it no longer holds.
type lettingGo struct {
	mu       sync.Mutex
	installs int
	gone     int
}

func (l *lettingGo) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if toolstest.Installs(action) {
		l.installs++
		left := map[string]execution.Held{}
		for _, output := range action.Outputs {
			left[output] = execution.Held{Digest: execution.Digest{Hash: fmt.Sprintf("%064d", l.installs), Size: 1}, Directory: true}
		}
		return execution.Result{Outputs: left}, nil
	}
	for _, held := range action.Held {
		for i := 1; i <= l.gone; i++ {
			if held.Digest.Hash == fmt.Sprintf("%064d", i) {
				return execution.Result{}, fmt.Errorf("%s: %w", held.Digest.Hash, execution.ErrNotKept)
			}
		}
	}
	return toolstest.Environment(action), nil
}

// A provisioner that finds, in what it asks the grid itself, that the
// grid let go of a tool it was handed lets go of what the daemon kept,
// whether or not its run asks again: the next run asks where the tool
// is, and is not handed the tree known gone. The control is the same
// grid holding the tool, which the next run is handed as it was kept.
func TestAToolTheProvisionerFoundGoneIsNotKeptForTheNextRun(t *testing.T) {
	for name, lets := range map[string]bool{"let go": true, "the control: held": false} {
		t.Run(name, func(t *testing.T) {
			grid := &lettingGo{}
			root, first, action := pinnedGo(t, grid)
			answers := &cache.Remembering{Executor: grid}
			first.Answers = answers
			installedGo(t, first, root)
			if lets {
				grid.mu.Lock()
				grid.gone = grid.installs
				grid.mu.Unlock()
			}
			_, err := first.Use(context.Background(), action, "repo", []string{"go"}, false, nil)
			if lets != errors.Is(err, execution.ErrNotKept) {
				t.Fatalf("the action was given its tools with %v; want the grid to have let go: %t", err, lets)
			}

			next := &tools.Provisioner{Executor: grid, Answers: answers, Platform: first.Platform}
			tree, _, err := next.Installed(context.Background(), root, nil, "repo", "go")
			want := 1
			if lets {
				want = 2
			}
			if err != nil || tree.Hash != fmt.Sprintf("%064d", want) {
				t.Errorf("the next run was handed Go at %v, %v; want the tree installed %d", tree.Hash, err, want)
			}
		})
	}
}
