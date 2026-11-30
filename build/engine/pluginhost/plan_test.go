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

// A plugin plans a project from what its evaluation left, given whole in
// its request (sdk/plugin/examples/evaluating.rs): what the evaluation
// wrote, of many lines, is read whole, and the Plan is held to the
// contract. The plugin reads nothing of it through the host.
func TestAPluginPlansFromWhatItsEvaluationLeftInItsRequest(t *testing.T) {
	plugin := conformance.SDKExample(t, "evaluating")
	lines := 1 << 16
	left := []byte("lines\n" + string(bytes.Repeat([]byte("a line of what MSBuild said\n"), lines)))
	sum := sha256.Sum256(left)
	request := &pluginv1.PlanRequest{
		Context:     &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT},
		Root:        "app",
		Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: hex.EncodeToString(sum[:]), Size: uint64(len(left)), Content: left}},
	}
	answer := &pluginv1.PlanResponse{}
	reads, err := plugin.Call(t.Context(), files{}, "Plan", request, answer)
	if err != nil {
		t.Fatalf("planned: %v", err)
	}
	if len(reads) != 0 {
		t.Errorf("the plugin read %v through the host: what the evaluation left is in its request", reads)
	}
	if len(answer.GetActions()) != 1 || !slices.Contains(answer.GetActions()[0].GetCommand().GetArguments(), fmt.Sprint(lines+1)) {
		t.Fatalf("the Plan is %v, want a compile told the %d lines it read", answer.GetActions(), lines+1)
	}
	analyzed := &pluginv1.Project{Root: "app", Kind: "evaluating-project", Name: "app", Manifest: "app/evaluating.txt"}
	if _, err := pluginhost.CheckPlan("evaluating", nil, analyzed, answer); err != nil {
		t.Errorf("the Plan is not held to the contract: %v", err)
	}
	// A plugin that declares no evaluation serves no Plan, for its own
	// reason.
	if _, err := conformance.SDKExample(t, "make").Call(t.Context(), files{}, "Plan", request, &pluginv1.PlanResponse{}); !errors.Is(err, pluginhost.ErrUnsupported) {
		t.Errorf("a plugin with no evaluation asked to plan: %v, want it unserved", err)
	}
}
