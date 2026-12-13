package stage

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An action that says the platform it runs on is sent with the
// properties the settings name for that platform in place of the
// workers' own, a fetch among them reaching the network there; one the
// settings name no workers of is refused by name, and never sent to the
// workers' own; and a test given services, which runs beside them on
// the workers' own, is refused a platform. The control: an action that says none is sent with the
// workers' own properties.
func TestAnActionIsSentWithThePropertiesOfThePlatformItRunsOn(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	amd64 := map[string]string{"OSFamily": "Linux", "ISA": "x86-64", "pool": "emulated"}
	provisioner := func() *tools.Provisioner {
		p := installed()
		p.Platforms = map[string]map[string]string{"linux/amd64": amd64}
		return p
	}
	build := func(platform string) plan.Action {
		return plan.Action{Declared: &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Platform: platform}}
	}
	staged, err := Of(t.Context(), snapshot, nil, build("linux/amd64"), provisioner(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(staged.Platform, amd64) {
		t.Errorf("an action on linux/amd64 is sent with %v, want %v", staged.Platform, amd64)
	}
	fetch := modulesFetch()
	fetch.Declared.Platform = "linux/amd64"
	if staged, err = Of(t.Context(), snapshot, nil, fetch, provisioner(), &fetched{}, nil); err != nil {
		t.Fatal(err)
	} else if !maps.Equal(staged.Platform, exec.Reaching(amd64)) {
		t.Errorf("a fetch on linux/amd64 is sent with %v, want %v reaching the network", staged.Platform, amd64)
	}
	if _, err := Of(t.Context(), snapshot, nil, build("linux/riscv64"), provisioner(), nil, nil); !errors.Is(err, tools.ErrPlatformNotServed) {
		t.Errorf("an action on a platform the settings name no workers of: %v; want it refused by name", err)
	}
	served := build("linux/amd64")
	served.Declared.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	served.Beside = &plan.Beside{Environment: map[string]string{"DATABASE_URL": "postgres://db"}}
	if _, err := Of(t.Context(), snapshot, nil, served, provisioner(), nil, nil); err == nil || !strings.Contains(err.Error(), "a test given services says no platform") {
		t.Errorf("a test given services on linux/amd64: %v; want it refused, as it runs beside them on the workers' own", err)
	}
	staged, err = Of(t.Context(), snapshot, nil, build(""), provisioner(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(staged.Platform, installed().Platform) {
		t.Errorf("the control: an action that says no platform is sent with %v, want the workers' own %v", staged.Platform, installed().Platform)
	}
}
