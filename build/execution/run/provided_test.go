package run

import (
	"crypto/sha256"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"reflect"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
)

func TestProvidedArtifactsTransferOnlyTheSelectedDigestAndKeepExplicitReads(t *testing.T) {
	producer := model.Label{Path: "producer/root", Plugin: "prepare", Name: "install"}
	artifact := plan.Read{From: producer, Repository: "producer", ProjectRoot: "root", Output: "modules/"}
	modules := execution.Held{Directory: true, Digest: execution.Digest{Hash: "immutable-tree", Size: 1}}
	program := execution.Held{Executable: true, Digest: execution.Digest{Hash: "executable", Size: 2}}
	handed := []schedule.Handed{{From: producer, Left: map[string]execution.Held{"first/root/modules": modules, "first/root/program": program, ".frontseat/home/private": {Digest: execution.Digest{Hash: "not-exported"}}}}}
	tree := source.Tree{Paths: map[string]string{"producer": "first", "consumer": "second"}}
	for _, explicit := range []bool{false, true} {
		action := plan.Action{Label: model.Label{Path: "consumer/app", Plugin: "run", Name: "test"}, Repository: "consumer", ProjectRoot: "app", Handed: []plan.Handed{{Into: ".deps", Artifacts: []plan.Read{artifact}}}}
		want := map[string]execution.Held{"second/app/.deps/modules": modules}
		if explicit {
			action.Reads = []plan.Read{{From: producer, Repository: "producer", ProjectRoot: "root", Output: "program"}}
			action.Needs = []model.Label{producer}
			want["first/root/program"] = program
		}
		actions := []plan.Action{{Label: producer, Declared: &pluginv1.Action{Name: "install"}}, action}
		if err := plan.BindProvided(actions); err != nil {
			t.Fatal(err)
		}
		if len(actions[1].Needs) != 1 || actions[1].Needs[0] != producer {
			t.Fatal("provider was not scheduled once")
		}
		got, err := (Runner{}).generated(t.Context(), tree, actions[1], handed)
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]execution.Held{}
		for _, each := range got {
			for at, held := range each.Left {
				if _, duplicate := all[at]; duplicate {
					t.Fatalf("duplicate %s", at)
				}
				all[at] = held
			}
		}
		if !reflect.DeepEqual(all, want) {
			t.Fatalf("explicit=%t: got %v, want %v", explicit, all, want)
		}
		if _, err := (Runner{}).generated(t.Context(), tree, actions[1], nil); err == nil {
			t.Fatal("missing required output accepted")
		}
		actions[1].Handed[0].Artifacts[0].Optional = true
		absent, err := (Runner{}).generated(t.Context(), tree, actions[1], nil)
		if err != nil || len(absent) != 0 {
			t.Fatalf("optional absence changed: %v, %v", absent, err)
		}
	}
}

func TestOnlyConsumedOutputsChangeTheExactActionKey(t *testing.T) {
	served := &reapitest.Keeping{}
	grid, err := reapi.Dial(t.Context(), reapi.Config{Address: served.Serve(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer grid.Close()
	tree := source.Tree{}
	producer := plan.Action{Label: model.Label{Plugin: "example", Name: "compile"}, Declared: &pluginv1.Action{Outputs: []*pluginv1.Output{{Path: "program"}, {Path: "report"}}}}
	consumer := plan.Action{Reads: []plan.Read{{From: producer.Label, Output: "program"}}}
	file := func(value string) execution.Held {
		return execution.Held{Digest: execution.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(value))), Size: int64(len(value))}}
	}
	root := t.TempDir()
	key := func(program, report, scratch string) string {
		t.Helper()
		left, missing, err := stage.Left(tree, producer, map[string]execution.Held{"program": file(program), "report": file(report), "scratch": file(scratch)})
		if err != nil || missing != "" || len(left) != 2 {
			t.Fatalf("declared outputs: %v %s %v", left, missing, err)
		}
		handed := selected(tree, consumer, []schedule.Handed{{From: producer.Label, Left: left}})
		if len(handed) != 1 || len(handed[0].Left) != 1 || handed[0].Left["program"] != file(program) {
			t.Fatalf("selected outputs: %v", handed)
		}
		prepared, err := grid.Prepare(t.Context(), execution.Action{Label: "//:example.test", Root: root, Arguments: []string{"./program"}, Held: handed[0].Left})
		if err != nil || prepared.Key == "" {
			t.Fatalf("preparing action: %v", err)
		}
		return prepared.Key
	}
	original := key("v1", "ok", "scratch")
	if key("v1", "updated", "scratch") != original || key("v1", "ok", "temp") != original {
		t.Fatal("unused output changed the exact action key")
	}
	if key("v2", "ok", "scratch") == original {
		t.Fatal("changed program reused the exact key")
	}
}
