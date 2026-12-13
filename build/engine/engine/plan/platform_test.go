package plan_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A build that would run an action on a platform the daemon's settings
// name no workers of is refused before anything runs, by name
// (PLATFORM_NOT_SERVED), naming the action, its platform and those the
// settings name, each in its own field. The controls: the same build
// where the settings name its platform, and one whose actions say none,
// are served.
func TestABuildOfAnActionOnAPlatformTheSettingsDoNotNameIsRefusedByName(t *testing.T) {
	on := func(platform string) plan.Action {
		return plan.Action{
			Label:      model.Label{Path: "lab/backend", Plugin: "backstage", Name: "install/production-linux-amd64"},
			Repository: "lab",
			Declared:   &pluginv1.Action{Name: "install/production-linux-amd64", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Platform: platform},
		}
	}
	arm64 := map[string]map[string]string{"linux/arm64": {"ISA": "aarch64"}}
	err := plan.Served([]plan.Action{on(""), on("linux/amd64")}, arm64)
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || mistake.Reason != "PLATFORM_NOT_SERVED" {
		t.Fatalf("refused with %v, want a mistake refused PLATFORM_NOT_SERVED", err)
	}
	for _, said := range []string{"//lab/backend:backstage.install/production-linux-amd64", "linux/amd64", "names linux/arm64 alone"} {
		if !strings.Contains(err.Error(), said) {
			t.Errorf("it says %q, want it to say %q", err, said)
		}
	}
	if mistake.Rule != "settings/platform-not-served" || mistake.Help == "" {
		t.Errorf("its rule is %q and its help %q, want settings/platform-not-served and what to do", mistake.Rule, mistake.Help)
	}
	if err := plan.Served([]plan.Action{on("linux/amd64")}, nil); err == nil || !strings.Contains(err.Error(), "names none") {
		t.Errorf("settings that name no platform: %v, want it refused, saying they name none", err)
	}
	if err := plan.Served([]plan.Action{on("linux/arm64"), on("")}, arm64); err != nil {
		t.Errorf("the control: an action on a platform the settings name is refused, %v", err)
	}
	if err := plan.Served([]plan.Action{on("")}, nil); err != nil {
		t.Errorf("the control: an action that says no platform is refused, %v", err)
	}
}
