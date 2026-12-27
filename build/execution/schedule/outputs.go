package schedule

import (
	"context"
	"fmt"
	"sync"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

// OutputReads belongs to one successful consumer. Its selected edges are
// immutable, including their order and placement. Replaying that success
// shares the graph. A new success starts with a new set of reads.
type OutputReads struct {
	edges  []Handed
	mu     sync.Mutex
	engine *dice.Engine[outputRevision]
}

// NewOutputReads retains the immutable output selections of one consumer.
func NewOutputReads(edges []Handed) *OutputReads {
	if len(edges) == 0 {
		return nil
	}
	return &OutputReads{edges: edges}
}

type outputRevision []Handed

// Edge positions identify producers within this consumer's checked reads.
// Two bindings may put the same producer at different destinations.
type outputPath struct {
	edge int
	path string
}

type outputValue struct {
	held    execution.Held
	present bool
}

func (k outputPath) Compute(*dice.Computations[outputRevision]) (outputValue, error) {
	return outputValue{}, fmt.Errorf("missing output observation for edge %d path %q", k.edge, k.path)
}
func (outputPath) Equal(a, b outputValue) bool { return a == b }

type consumedOutputs int

func (edge consumedOutputs) Compute(c *dice.Computations[outputRevision]) (bool, error) {
	for path, want := range c.Input[edge].Left {
		v, err := dice.Compute(c, outputPath{int(edge), path})
		if err != nil || !v.present || v.held != want {
			return false, err
		}
	}
	return true, nil
}
func (consumedOutputs) Equal(a, b bool) bool { return a == b }

// Matches checks the current selection against the retained success.
// Only the scheduler can attest that a producer replayed that success.
func (r *OutputReads) Matches(ctx context.Context, current []Handed) bool {
	if ctx.Err() != nil {
		return false
	}
	if r == nil {
		return len(current) == 0
	}
	if len(current) != len(r.edges) {
		return false
	}
	first := len(current)
	for i, old := range r.edges {
		now := current[i]
		if old.From != now.From || old.Placed != now.Placed || len(old.Left) != len(now.Left) {
			return false
		}
		if !now.Replayed && first == len(current) {
			first = i
		}
	}
	if first == len(current) {
		return true
	}
	// Only in-memory lookups run under this lock. Overlapping attempts may
	// compare against the same success with different producer results.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engine == nil {
		r.engine = dice.NewEngine[outputRevision]()
	}
	u := r.engine.Updater(r.edges)
	for i := first; i < len(current); i++ {
		if current[i].Replayed {
			continue
		}
		// Selection already resolved these values. Supply absence as well
		// so a rename with the same file count invalidates its consumer.
		for path := range r.edges[i].Left {
			v, present := current[i].Left[path]
			dice.ChangedTo(u, outputPath{i, path}, outputValue{v, present})
		}
	}
	tx, err := u.Commit(ctx)
	if err != nil {
		return false
	}
	defer tx.Close()
	for i := first; i < len(current); i++ {
		if !current[i].Replayed {
			if same, err := dice.Compute(tx, consumedOutputs(i)); err != nil || !same {
				return false
			}
		}
	}
	return true
}
