package run

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	"github.com/frontseat-dev/frontseat/internal/testing/testtelemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

type firstLine struct{}

func (firstLine) Excerpt(_ context.Context, _ string, files []plan.Whole, read func(string) ([]byte, error)) ([][]byte, error) {
	out := make([][]byte, len(files))
	for i, f := range files {
		b, err := read(f.Path)
		if err != nil {
			return nil, err
		}
		out[i], _, _ = bytes.Cut(b, []byte("\n"))
	}
	return out, nil
}

func TestStagingRechecksOnlyTheInputAnActionReceives(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	grid := new(recoveringGrid)
	actions := []plan.Action{}
	for _, name := range []string{"excerpt", "full", "lint", "provider"} {
		group := pattern.Group{Patterns: []string{"input", "second", "other"}}
		if name != "full" {
			group.Takings = []pattern.Taking{{Within: pattern.Selection{{"**"}}, Excerpted: []string{"input", "second"}}}
		}
		declared := &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{name}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}
		if name == "lint" {
			declared.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{}}
		}
		actions = append(actions, plan.Action{Label: model.Label{Plugin: "x", Name: name}, Sources: []pattern.Group{group}, Declared: declared})
	}
	// The same three inputs handed to a different destination must
	// participate in the same comparisons as the action's own sources.
	actions[3].Sources = nil
	actions[3].Handed = []plan.Handed{{Into: "deps", Patterns: []string{"input", "second", "other"}, Excerpted: []string{"input", "second"}}}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, actions), Excerpts: firstLine{}}
	keeper := new(source.Keeper)
	second := "header\noriginal"
	take := func(body, other string, mode os.FileMode) *source.Snapshot {
		t.Helper()
		for name, value := range map[string]string{"input": body, "second": second, "other": other} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(filepath.Join(root, "input"), mode); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		return sourcetest.Existing(t, keeper, root)
	}
	s := take("imports\nold", "plain", 0600)
	if err := r.Run(t.Context(), s, actions, told(make(chan buildv1.Outcome, len(actions)))); err != nil {
		t.Fatal(err)
	}
	output := func(hash string) []schedule.Handed {
		return []schedule.Handed{{Left: map[string]execution.Held{"same": {Digest: execution.Digest{Hash: hash}}}}}
	}
	reads := schedule.NewOutputReads(output("a"))
	check := func(body, other string, mode os.FileMode, changed bool) {
		t.Helper()
		_, a, err := r.prepare(t.Context(), take(body, other, mode), actions)
		if err != nil {
			t.Fatal(err)
		}
		defer a.comparisons.Close()
		tx := a.comparisons.Transaction()
		if tx == nil || !schedule.MatchOutputs(t.Context(), reads, output("a"), a.comparisons.Transaction) ||
			schedule.MatchOutputs(t.Context(), reads, output("b"), a.comparisons.Transaction) ||
			!schedule.MatchOutputs(t.Context(), schedule.NewOutputReads(output("b")), output("b"), a.comparisons.Transaction) ||
			a.comparisons.Transaction() != tx {
			t.Fatal("consumers of the same output path disagreed with their staged values")
		}
		if a.previous == nil || a.changed[0] != changed || !a.changed[1] || a.changed[2] != changed || a.changed[3] != changed {
			t.Fatalf("changed %v, want excerpt, lint and provider=%v and full=true", a.changed, changed)
		}
	}
	check("imports\nnew", "plain", 0600, false)
	check("other imports\nnew", "plain", 0600, true)
	check("imports\nnew", "plain", 0700, true)
	check("imports\nnew", "different", 0600, true)
	check("imports\nagain", "plain", 0600, false)
	second = "header\nedited"
	check("imports\nnew", "plain", 0600, false)
	second = "changed header\nedited"
	check("imports\nnew", "plain", 0600, true)
	second = "header\nedited"
	provider, spans := testtelemetry.Recorder(t)
	ctx, parent := provider.Tracer("test").Start(t.Context(), "execute")
	defer parent.End()
	for _, body := range []string{"imports\nanother", "imports\nlast", "modified\nlast"} {
		from := len(spans.Ended())
		if err := r.Run(ctx, take(body, "plain", 0600), actions, told(make(chan buildv1.Outcome, len(actions)))); err != nil {
			t.Fatal(err)
		}
		replayed := 0
		for _, span := range spans.Ended()[from:] {
			for _, attr := range span.Attributes() {
				if attr.Key == "frontseat.action.replayed" && attr.Value.AsBool() {
					replayed++
				}
			}
		}
		want := 2
		if body == "modified\nlast" {
			want = 0
		}
		if replayed != want {
			t.Fatalf("body %q replayed %d actions, want %d", body, replayed, want)
		}
	}
}

type depfileGrid struct {
	recoveringGrid
	observation *execution.Observation
	reads       int
}

const nativeReport = "obj/main: src/main shared/data\n"

func (g *depfileGrid) Prepare(ctx context.Context, a execution.Action) (execution.Prepared, error) {
	if a.Label != "//:x.compile" {
		return g.recoveringGrid.Prepare(ctx, a)
	}
	return execution.Prepared{Key: a.Label, Execute: func(context.Context) (execution.Result, error) {
		done := execution.Result{Observation: g.observation}
		for _, out := range a.Outputs {
			if out == "obj/main.d" {
				done.Outputs = map[string]execution.Held{out: {Digest: execution.Digest{Hash: "1234", Size: int64(len(nativeReport))}}}
			}
		}
		return done, nil
	}}, nil
}
func (g *depfileGrid) Materialize(_ context.Context, _ execution.Held, into string) error {
	g.reads++
	return os.WriteFile(into, []byte(nativeReport), 0600)
}

func TestSuccessfulBuildKeepsCompilerInputsAcrossReplay(t *testing.T) {
	for _, worker := range []bool{false, true} {
		t.Run(fmt.Sprintf("worker=%t", worker), func(t *testing.T) { testConfirmedInputs(t, worker, true) })
	}
}
func TestWorkerInputsSurviveReplayWithoutDepfiles(t *testing.T) { testConfirmedInputs(t, true, false) }
func testConfirmedInputs(t *testing.T, worker, compiler bool) {
	root := t.TempDir()
	testpins.Go(t, root)
	grid := new(depfileGrid)
	if worker {
		grid.observation = &execution.Observation{Files: map[string]execution.Entry{"src/main": {}, "shared/other": {}, "outside": {}}}
	}
	actions := []plan.Action{{Label: model.Label{Plugin: "x", Name: "compile"}, Sources: []pattern.Group{{Patterns: []string{"src/**", "shared/**"}}}, Declared: &pluginv1.Action{
		Name: "compile", Command: &pluginv1.Command{Arguments: []string{"compile"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		Depfiles: []*pluginv1.Depfile{{File: "obj/main.d", Target: "obj/main"}},
	}}}
	wantReads := 1
	if !compiler {
		actions[0].Declared.Depfiles = nil
		wantReads = 0
	}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, actions)}
	keeper := new(source.Keeper)
	for _, name := range []string{"src/main", "shared/data", "shared/other"} {
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte("input"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(30 * time.Millisecond)
	for range 2 {
		if err := r.Run(t.Context(), sourcetest.Existing(t, keeper, root), actions, told(make(chan buildv1.Outcome, 1))); err != nil {
			t.Fatal(err)
		}
		kept := r.Staging.last.Load().keys[0].confirmed
		if !kept["src/main"] || kept["shared/data"] != compiler || kept["shared/other"] != worker || kept["outside"] {
			t.Fatalf("kept %v", kept)
		}
		if grid.reads != wantReads {
			t.Fatalf("read depfile %d times", grid.reads)
		}
	}
}

func TestOnlyStagedPrerequisitesOfTheRequestedTargetAreConfirmed(t *testing.T) {
	for _, tc := range []struct {
		target      string
		size        int64
		reads, kept int
	}{
		{"obj/main", int64(len(nativeReport)), 1, 1},
		{"obj/other", int64(len(nativeReport)), 1, 0},
		{"obj/main", execution.DepfileLimit + 1, 0, 0},
		{"obj/main", 0, 0, 0},
	} {
		grid := new(depfileGrid)
		r := Runner{Answers: &cache.Remembering{Executor: grid}}
		a := plan.Action{Declared: &pluginv1.Action{Depfiles: []*pluginv1.Depfile{{File: "obj/main.d", Target: tc.target}}}}
		done := execution.Result{Outputs: map[string]execution.Held{}}
		if tc.size > 0 {
			done.Outputs["obj/main.d"] = execution.Held{Digest: execution.Digest{Hash: "1234", Size: tc.size}}
		}
		got, _ := r.confirmedInputs(t.Context(), a, done, []string{"src/main", "other"})
		if grid.reads != tc.reads || len(got) != tc.kept || got["shared/data"] || got["other"] {
			t.Fatalf("%v: reads=%d inputs=%v", tc, grid.reads, got)
		}
	}
}

func TestMetadataLookupsRemainDependencies(t *testing.T) {
	done := execution.Result{Observation: &execution.Observation{Metadata: map[string]execution.Entry{"lookup": {}}}}
	kept, n := (Runner{}).confirmedInputs(t.Context(), plan.Action{}, done, []string{"lookup", "other"})
	if n != 0 || len(kept) != 1 || !kept["lookup"] {
		t.Fatalf("confirmed %v, compiler count %d", kept, n)
	}
}
