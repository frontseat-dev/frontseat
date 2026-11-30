package evaluate

import (
	"fmt"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// BenchmarkAnEvaluatedWorkspacePlannedWarm plans a workspace of two
// hundred projects, each planned from what its evaluation left, once,
// and then measures planning it again with nothing changed: the
// evaluation kept, each evaluation answered by the grid as it was, and
// every project planned from what it left.
func BenchmarkAnEvaluatedWorkspacePlannedWarm(b *testing.B) {
	plugins, err := evaluatingLoaded()
	if err != nil {
		b.Fatal(err)
	}
	root := b.TempDir()
	retainedWrite(b, root, "frontseat.yaml", "plugins: {evaluating: {}}\n")
	for i := range 200 {
		retainedWrite(b, root, fmt.Sprintf("p%03d/evaluating.txt", i), "build first.txt\n")
		retainedWrite(b, root, fmt.Sprintf("p%03d/first.txt", i), "first\n")
	}
	grid := &printing{said: "build first.txt\n"}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid.run, root: "/slot/build/action/root"}
	files := &source.Keeper{}
	planned := func() {
		out, err := engine.operationSelected(b.Context(), retainedTake(b, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, nil, projectPlan, nil)
		if err != nil {
			b.Fatal(err)
		}
		if len(out.plan.Needed) < 200 {
			b.Fatalf("planned %d actions, want a compile of each of 200 projects", len(out.plan.Needed))
		}
	}
	planned()
	b.ReportAllocs()
	for b.Loop() {
		planned()
	}
}
