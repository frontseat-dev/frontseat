package run

import (
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// refused ends an action its plugin refuses (plan.Action.IsRefused),
// which the daemon does itself, running nothing: it failed, as the same
// source fails it again, saying why as its plugin said it, with the
// diagnostic its plugin gave.
func (runner Runner) refused(events Events, action plan.Action) buildv1.Outcome {
	started := time.Now()
	refusal := action.Declared.GetRefusal()
	result := &buildv1.ActionResult{
		Label:      action.Label.String(),
		Entity:     events.owner(action),
		Name:       action.Name(),
		Provenance: buildv1.Provenance_PROVENANCE_DAEMON,
		StartTime:  timestamppb.New(started),
		Outcome:    buildv1.Outcome_OUTCOME_FAILED,
		Message:    refusal.GetMessage(),
	}
	for _, detail := range refusal.GetDetails() {
		diagnostic := &typev1.Diagnostic{}
		if detail.MessageIs(diagnostic) && detail.UnmarshalTo(diagnostic) == nil {
			result.Diagnostics = append(result.Diagnostics, diagnostic)
		}
	}
	result.Duration = durationpb.New(time.Since(started))
	events.Finished(result)
	return result.GetOutcome()
}
