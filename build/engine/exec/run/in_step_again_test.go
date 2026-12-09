package run

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// A catalog file a run asked to fix wrote is in step when the run starts
// over, as it does where the grid let something go: the same action,
// ended again over the file it wrote, passes and writes nothing. The
// control is the file written otherwise since, which is not written
// over.
func TestACatalogFileARunWroteIsInStepWhenTheRunStartsOver(t *testing.T) {
	for _, otherwise := range []bool{false, true} {
		was, fixed := "dependsOn: []\n", "dependsOn: [component:b]\n"
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"catalog-info.yaml": was})
		file := filepath.Join(snapshot.Root, "catalog-info.yaml")
		if _, _, _, err := snapshot.File(file); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(was))
		action := plan.Action{Label: model.Label{Path: "", Plugin: "frontseat", Name: "in-step"}, Repository: "x", InStep: &plan.InStep{File: "catalog-info.yaml", From: hex.EncodeToString(sum[:]), Fixed: []byte(fixed)}}
		runner := Runner{Fix: true}
		finished := make(chan buildv1.Outcome, 2)
		if outcome := runner.inStep(told(finished), snapshot, action); outcome != buildv1.Outcome_OUTCOME_PASSED {
			t.Fatalf("written the first time, it ended %v", outcome)
		}
		if otherwise {
			now, _, _, err := snapshot.File(file)
			if err == nil {
				err = snapshot.Apply("x", source.Change{Path: "catalog-info.yaml", Kind: source.Replace, From: now, Content: []byte("dependsOn: [component:c]\n")})
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		outcome := runner.inStep(told(finished), snapshot, action)
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !otherwise && (outcome != buildv1.Outcome_OUTCOME_PASSED || string(got) != fixed):
			t.Errorf("ended again over what it wrote: %v, the file says %q; want passed, the file as it wrote it", outcome, got)
		case otherwise && (outcome != buildv1.Outcome_OUTCOME_ERRORED || string(got) == fixed):
			t.Errorf("the control, written otherwise since: %v, the file says %q; want it errored and not written over", outcome, got)
		}
	}
}
