package evaluate

import (
	"errors"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An evaluation that could not be run because what it needs runs on a
// platform the daemon serves no workers of fails the build with that
// refusal, by name, as the build's own actions would: the planner keeps
// the refusal it was given. The control: one that could not be run for
// want of the grid fails it with no such name.
func TestAnEvaluationRefusedItsPlatformFailsTheBuildByName(t *testing.T) {
	for name, c := range map[string]struct {
		failed error
		named  bool
	}{
		"refused its platform": {&model.Mistake{Rule: "settings/platform-not-served", Reason: "PLATFORM_NOT_SERVED", Message: "fetch runs on linux/amd64"}, true},
		"the grid not reached": {errors.New("the grid could not be reached"), false},
	} {
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse { return &pluginv1.PlanResponse{} }, dotnet("app", "App", true))
		_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): {Failed: c.failed, Unrun: true}})
		if err == nil {
			t.Fatalf("%s: the build was planned; want it failed", name)
		}
		var mistake *model.Mistake
		if got := errors.As(err, &mistake) && mistake.Reason == "PLATFORM_NOT_SERVED"; got != c.named {
			t.Errorf("%s: failed with %v; named PLATFORM_NOT_SERVED: %t, want %t", name, err, got, c.named)
		}
	}
}
