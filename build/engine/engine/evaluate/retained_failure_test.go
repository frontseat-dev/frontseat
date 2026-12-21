package evaluate

import (
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// A project whose evaluation failed is planned again once what the run
// read changed, and says why its evaluation fails now: a failure is not
// kept as the planning it stood in for, since another failure, for
// another reason, leaves as little. The control is a session that keeps
// nothing, which says the reason of each request's own evaluation.
func TestAnEvaluationThatFailedSaysWhyItFailsNowOnceWhatItReadChanged(t *testing.T) {
	for name, limits := range map[string]RetentionLimits{
		"kept":                                 {Records: 1 << 20, WireBytes: 1 << 30},
		"the control: a session keeps nothing": {},
	} {
		t.Run(name, func(t *testing.T) {
			plugins, root := evaluatingRoot(t)
			grid := &printing{why: "it reads the first stale file"}
			session := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: limits, grid: grid.run, root: "/slot/build/action/root"}
			files := &source.Keeper{}
			why := func() string {
				t.Helper()
				out, err := session.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, projectPlan, nil)
				if err != nil {
					return err.Error()
				}
				said, _ := unplannedOf(out.facts, "app")
				return said
			}
			if first := why(); !strings.Contains(first, "the first stale file") {
				t.Fatalf("the first request says %q, want why its evaluation failed", first)
			}
			retainedWrite(t, root, "app/first.txt", "changed\n")
			grid.why = "it reads the second stale file"
			if now := why(); !strings.Contains(now, "the second stale file") {
				t.Errorf("once what the run read changed, the request says %q, want why its evaluation fails now", now)
			}
		})
	}
}
