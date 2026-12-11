package evaluate

import (
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestRetainedUnchangedAnswerIsSharedAcrossReassembly(t *testing.T) {
	root := retainedFixture(t, 2)
	p, files := newRetainedEngine(), &source.Keeper{}
	profile := typev1.Profile_PROFILE_DEVELOPMENT
	answer := func() *answer {
		for _, q := range p.trace.queries {
			if q.method != "Analyze" {
				continue
			}
			req := &pluginv1.AnalyzeRequest{}
			if err := proto.Unmarshal(q.request.bytes(), req); err != nil {
				t.Fatal(err)
			}
			if len(req.Roots) == 1 && req.Roots[0] == "m0000" {
				return q.value
			}
		}
		t.Fatal("control query not captured")
		return nil
	}
	retainedOracle(t, p, files, root, profile, nil)
	before := answer()
	// What m0001 requires is what its Analyze answers.
	retainedWrite(t, root, "m0001/go.mod", "module example.com/m0001\n\ngo 1.27\n")
	retainedOracle(t, p, files, root, profile, nil)
	if p.evaluations != 2 {
		t.Fatal("control did not reconstruct the evaluation")
	}
	if answer() != before {
		t.Fatal("unchanged query response was copied during reassembly")
	}
}

// An equal answer keeps the evaluation and the plan; what changes the
// plan alone is planned again, and analyzed not at all. A comment in a
// go.mod keeps what Analyze answers, and what the module's Plan, which
// reads its go.mod too, answers: each is asked again, and the plan is
// kept. A Go file is read by no Analyze: one whose change leaves what
// the go command says the same is neither analyzed nor planned again,
// and one that changes it is planned again.
func TestRetainedEqualValuesKeepEvaluationAndChangedValuesRebuild(t *testing.T) {
	root, p, files := warmRetained(t, 20)
	profile := typev1.Profile_PROFILE_DEVELOPMENT
	retainedWrite(t, root, "m0000/go.mod", "module example.com/m0000\n\ngo 1.27\n// comment\n")
	retainedOracle(t, p, files, root, profile, nil)
	if p.evaluations != 1 || p.plans != 1 || p.reasked != 1 {
		t.Fatalf("equal reply: evaluations=%d plans=%d reasked=%d", p.evaluations, p.plans, p.reasked)
	}
	retainedWrite(t, root, "m0001/main.go", "package main\nfunc main() { println(3) }\n")
	retainedOracle(t, p, files, root, profile, nil)
	if p.evaluations != 1 || p.plans != 1 || p.reasked != 1 {
		t.Fatalf("a Go file the go command lists the same: evaluations=%d plans=%d reasked=%d", p.evaluations, p.plans, p.reasked)
	}
	retainedWrite(t, root, "m0001/main.go", "package library\nfunc Exported() {}\n")
	retainedOracle(t, p, files, root, profile, nil)
	if p.evaluations != 1 || p.plans != 2 {
		t.Fatalf("a Go file the go command lists otherwise: evaluations=%d plans=%d", p.evaluations, p.plans)
	}
}
