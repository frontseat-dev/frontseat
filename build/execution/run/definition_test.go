package run

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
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
	for _, name := range []string{"excerpt", "full", "lint"} {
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
		return takeRunSnapshot(t, keeper, root)
	}
	s := take("imports\nold", "plain", 0600)
	if err := r.Run(t.Context(), s, actions, told(make(chan buildv1.Outcome, len(actions)))); err != nil {
		t.Fatal(err)
	}
	check := func(body, other string, mode os.FileMode, changed bool) {
		t.Helper()
		_, a, err := r.prepare(t.Context(), take(body, other, mode), actions)
		if err != nil {
			t.Fatal(err)
		}
		if a.previous == nil || a.changed[0] != changed || !a.changed[1] || a.changed[2] != changed {
			t.Fatalf("changed %v, want excerpt and lint=%v and full=true", a.changed, changed)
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
		want := 1
		if body == "modified\nlast" {
			want = 0
		}
		if replayed != want {
			t.Fatalf("body %q replayed %d actions, want %d", body, replayed, want)
		}
	}
}

func takeRunSnapshot(t *testing.T, keeper *source.Keeper, root string) *source.Snapshot {
	t.Helper()
	s, err := keeper.Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
