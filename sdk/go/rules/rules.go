// Package rules interprets repository policy and rule filters for build clients and servers.
package rules

import buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"

type policy struct {
	kind, value string
	blocks      bool
}

var policies = map[buildv1.RulePolicy]policy{
	buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_BRONZE:  {"conformance", "bronze", false},
	buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_SILVER:  {"conformance", "silver", false},
	buildv1.RulePolicy_RULE_POLICY_CONFORMANCE_GOLD:    {"conformance", "gold", false},
	buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_ANNOUNCE: {"compliance", "announce", false},
	buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_WARN:     {"compliance", "warn", false},
	buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_FAIL:     {"compliance", "fail", true},
}

// Parse resolves a policy as written in frontseat.yaml.
func Parse(kind, value string) (buildv1.RulePolicy, bool) {
	for key, p := range policies {
		if kind == p.kind && value == p.value {
			return key, true
		}
	}
	return buildv1.RulePolicy_RULE_POLICY_UNSPECIFIED, false
}

// ValidType reports whether kind names a class of rules.
func ValidType(kind string) bool {
	for _, p := range policies {
		if kind == p.kind {
			return true
		}
	}
	return false
}

// Blocks reports whether a confirmed finding fails the check.
// Unknown policies cannot waive a failure.
func Blocks(key buildv1.RulePolicy) bool {
	p, ok := policies[key]
	return !ok || p.blocks
}

// Matches applies all specified criteria. A nil filter selects every rule.
func Matches(rule *buildv1.Rule, filter *buildv1.RuleFilter) bool {
	return rule != nil && (filter.GetId() == "" || filter.Id == rule.Id) &&
		(filter.GetCategory() == "" || filter.Category == rule.Category) &&
		(filter.GetType() == "" || filter.Type == policies[rule.Policy].kind)
}
