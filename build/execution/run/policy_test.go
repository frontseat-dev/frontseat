package run

import (
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution/fix"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"os"
	"path/filepath"
	"testing"
)

func TestRulePromotionReevaluatesCachedFindings(t *testing.T) {
	for _, policy := range []buildv1.RulePolicy{buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_BRONZE, buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_SILVER, buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_GOLD, buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_ANNOUNCE, buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_WARN, buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_FAIL} {
		for _, finding := range []bool{false, true} {
			result := &buildv1.ActionResult{Provenance: buildv1.Provenance_PROVENANCE_GRID_CACHE, Outcome: buildv1.Outcome_OUTCOME_FAILED}
			applyRule(result, &buildv1.Rule{Id: "go/format", Policy: policy}, finding)
			wantPass := finding && policy != buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_FAIL
			if (result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED) != wantPass || result.GetViolation() != finding {
				t.Errorf("%v, finding=%t: %v", policy, finding, result)
			}
		}
	}
}

func TestPackageLintSharesModulePolicyID(t *testing.T) {
	for _, name := range []string{"lint", "lint/internal/utils"} {
		action := plan.Action{Label: model.Label{Plugin: "go", Name: name}, Declared: &pluginv1.Action{Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{}}}}
		if rule := action.Rule(); rule.GetId() != "go/lint" {
			t.Fatalf("%s: %v", name, rule)
		}
	}
}

func TestRuleFixLeavesUnselectedPrerequisiteUntouched(t *testing.T) {
	for _, selected := range []bool{false, true} {
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"catalog-info.yaml": "before"})
		file := filepath.Join(snapshot.Root, "catalog-info.yaml")
		before, _, _, err := snapshot.File(file)
		if err != nil {
			t.Fatal(err)
		}
		action := plan.Action{Repository: "x", Label: model.Label{Plugin: "catalog", Name: "depends-on"}, InStep: &plan.InStep{File: "catalog-info.yaml", From: before, Fixed: []byte("after")}}
		runner := Runner{Fix: true, FixOnly: map[string]bool{action.Label.String(): selected}}
		finished := make(chan buildv1.Outcome, 1)
		_, _, err = runner.run(t.Context(), told(finished), snapshot, nil, fix.Runner{}, nil, action, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(file)
		if err != nil || (string(got) == "after") != selected {
			t.Fatalf("selected %t: %q %v", selected, got, err)
		}
	}
}
