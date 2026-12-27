package rules

import (
	"strings"
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/enum"
)

func TestConfiguredPoliciesMatchTheirFilterAndEnforcement(t *testing.T) {
	for number := range buildv1.RulePolicy_name {
		policy := buildv1.RulePolicy(number)
		if number == 0 {
			continue
		}
		kind, value, _ := strings.Cut(enum.Word(policy), " ")
		got, ok := Parse(kind, value)
		if !ok || got != policy || !ValidType(kind) || Blocks(policy) != (value == "fail") {
			t.Errorf("policy %v: %v %v", policy, got, ok)
		}
		rule := &buildv1.Rule{Id: "go/lint", Category: "lint", Policy: policy}
		if !Matches(rule, nil) || !Matches(rule, &buildv1.RuleFilter{Type: kind, Category: "lint", Id: "go/lint"}) {
			t.Errorf("did not match %v", rule)
		}
		for _, f := range []*buildv1.RuleFilter{{Type: "invalid"}, {Category: "format"}, {Id: "go/format"}} {
			if Matches(rule, f) {
				t.Errorf("matched %v with %v", rule, f)
			}
		}
	}
	if _, ok := Parse("compliance", "gold"); ok || !Blocks(buildv1.RulePolicy(999)) || Matches(nil, nil) {
		t.Fatal("invalid rule accepted")
	}
}
