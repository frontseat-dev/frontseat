package pluginhost_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// planned is a repository with what evaluations left beside it.
type planned struct {
	files
	left map[string][]byte
}

func (p planned) Evaluation(sha256 string) ([]byte, bool) {
	content, found := p.left[sha256]
	return content, found
}

// A plugin plans a project from what its evaluation left, read through
// the host in runs (sdk/plugin/examples/evaluating.rs): what it printed,
// larger than one run, is read whole, and the Plan is held to the
// contract. A plugin asked to plan where it was given nothing to read
// fails the call, saying the host could not serve what it read. The
// control is the same Plan given what its request names.
func TestAPluginPlansFromWhatItsEvaluationLeftReadThroughTheHost(t *testing.T) {
	plugin := conformance.SDKExample(t, "evaluating")
	lines := 1 << 20
	printed := []byte("lines\n" + string(bytes.Repeat([]byte("a line of what MSBuild said\n"), lines)))
	sum := sha256.Sum256(printed)
	digest := hex.EncodeToString(sum[:])
	request := &pluginv1.PlanRequest{
		Context:     &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT},
		Root:        "app",
		Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: digest, Size: uint64(len(printed))}},
	}
	answer := &pluginv1.PlanResponse{}
	if _, err := plugin.Call(t.Context(), planned{files: files{}, left: map[string][]byte{digest: printed}}, "Plan", request, answer); err != nil {
		t.Fatalf("the control: %v", err)
	}
	if len(printed) <= pluginhost.EvaluationReadAtMost {
		t.Fatalf("what was printed is %d bytes, one run: it is to be read in runs", len(printed))
	}
	if len(answer.GetActions()) != 1 || !slices.Contains(answer.GetActions()[0].GetCommand().GetArguments(), fmt.Sprint(lines+1)) {
		t.Fatalf("the Plan is %v, want a compile told the %d lines it read", answer.GetActions(), lines+1)
	}
	analyzed := &pluginv1.Project{Root: "app", Kind: "evaluating-project", Name: "app", Manifest: "app/evaluating.txt"}
	if _, err := pluginhost.CheckPlan("evaluating", nil, analyzed, answer); err != nil {
		t.Errorf("the Plan is not held to the contract: %v", err)
	}
	_, err := plugin.Call(t.Context(), files{}, "Plan", request, &pluginv1.PlanResponse{})
	if err == nil || errors.Is(err, pluginhost.ErrUnsupported) {
		t.Errorf("planned with nothing to read: %v, want the call failed", err)
	}
	// A plugin that declares no evaluation serves no Plan, for its own
	// reason.
	if _, err := conformance.SDKExample(t, "make").Call(t.Context(), files{}, "Plan", request, &pluginv1.PlanResponse{}); !errors.Is(err, pluginhost.ErrUnsupported) {
		t.Errorf("a plugin with no evaluation asked to plan: %v, want it unserved", err)
	}
}
