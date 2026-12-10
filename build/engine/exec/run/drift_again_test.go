package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// generating is a grid that runs nothing but a generator, which leaves
// a directory of one file it brings as produced, and, where it lets go
// once, answers the first action that uses what was generated as one
// handed what it let go of.
type generating struct {
	toolstest.Configured
	once bool
	mu   sync.Mutex
	let  bool
}

func (g *generating) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	switch {
	case strings.Contains(action.Label, "generate"):
		return exec.Result{Outputs: map[string]exec.Held{"out": {Directory: true, Digest: exec.Digest{Hash: strings.Repeat("1", 64), Size: 1}}}}, nil
	case strings.Contains(action.Label, "use"):
		g.mu.Lock()
		first := g.once && !g.let
		g.let = g.let || first
		g.mu.Unlock()
		if first {
			return exec.Result{}, fmt.Errorf("%s: %w", action.Label, exec.ErrNotKept)
		}
	}
	return g.Configured.Execute(ctx, action)
}

func (g *generating) List(context.Context, exec.Held) (map[string]exec.Held, error) {
	sum := sha256.Sum256([]byte("produced\n"))
	return map[string]exec.Held{"a.pb.go": {Digest: exec.Digest{Hash: hex.EncodeToString(sum[:]), Size: 9}}}, nil
}

func (g *generating) Materialize(_ context.Context, _ exec.Held, into string) error {
	if err := os.MkdirAll(into, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(into, "a.pb.go"), []byte("produced\n"), 0o644)
}

// The copies of what a generator produced that a run asked to fix wrote
// are still said written once the run starts over, as it does where the
// grid let something go after they were written: the copy is in step
// then, and its action passes saying what it wrote. The control is a run
// that does not start over.
func TestCopiesARunWroteAreSaidWrittenWhenTheRunStartsOver(t *testing.T) {
	for _, restarts := range []bool{false, true} {
		snapshot := sourcetest.Taken(t, map[string]string{"api/gen/a.pb.go": "committed\n"})
		producer := model.Label{Path: "api", Plugin: "buf", Name: "generate"}
		generate := plan.Action{
			Label: producer, ProjectRoot: "api",
			Declared:         &pluginv1.Action{Name: "generate", Outputs: []*pluginv1.Output{{Path: "out"}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
			GeneratedSources: []plan.GeneratedSource{{ProjectRoot: "api", Directory: "api/gen", Output: "out/", Producer: producer, Patterns: []string{"*.pb.go"}}},
		}
		use := plan.Action{
			Label: model.Label{Path: "api", Plugin: "custom", Name: "use"}, ProjectRoot: "api", Needs: []model.Label{producer},
			Declared: &pluginv1.Action{Name: "use", Command: &pluginv1.Command{Arguments: []string{"true"}}},
		}
		grid := &generating{once: restarts}
		runner := Runner{Executor: grid, Answers: &exec.Remembering{Executor: grid}, Fix: true, Kept: t.TempDir()}
		results := make(chan *buildv1.ActionResult, 8)
		events := told(nil)
		events.Finished = func(result *buildv1.ActionResult) { results <- result }
		if err := runner.Run(t.Context(), snapshot, []plan.Action{generate, use}, events); err != nil {
			t.Fatal(err)
		}
		close(results)
		var last *buildv1.ActionResult
		for each := range results {
			if each.GetLabel() == producer.String() {
				last = each
			}
		}
		if got, err := os.ReadFile(filepath.Join(snapshot.Root, "api", "gen", "a.pb.go")); err != nil || string(got) != "produced\n" {
			t.Fatalf("starting over %v: the copy says %q, %v; want what was produced", restarts, got, err)
		}
		if last.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED || !strings.HasPrefix(last.GetMessage(), "wrote ") || len(last.GetRewrites()) != 1 {
			t.Errorf("starting over %v: the generator ended %v, %q, with %d rewrites; want passed, saying what it wrote", restarts, last.GetOutcome(), last.GetMessage(), len(last.GetRewrites()))
		}
	}
}
