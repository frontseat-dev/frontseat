package stage

import (
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
)

// modulesFetch is a fetch with a command of its own: Go's download of a
// module's dependencies.
func modulesFetch() plan.Action {
	return plan.Action{Declared: &pluginv1.Action{
		Name: "fetch/modules", Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}},
		Command: &pluginv1.Command{Arguments: []string{"go", "mod", "download"}},
		Outputs: []*pluginv1.Output{{Path: "~/go/pkg/mod/"}},
	}}
}

// An action that reaches the network, a fetch with a command of its own,
// is sent to the runner sandboxes whose policy lets them reach it, by the
// platform property they advertise; an action that reaches nothing is
// sent to the others, and its platform names no such property. A test's
// own name for the property is tenant zero's (network=egress).
func TestAnActionThatReachesTheNetworkIsSentWhereItMay(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	fetch := modulesFetch()
	_, staged := fetching(t, snapshot, fetch)
	if got := staged.Platform[execution.NetworkProperty]; got != execution.Egress {
		t.Errorf("a fetch is sent with %s=%q, want %q", execution.NetworkProperty, got, execution.Egress)
	}
	// The control: an action that reaches nothing names no network.
	compile := plan.Action{Declared: &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}}
	_, staged = fetching(t, snapshot, compile)
	if got, named := staged.Platform[execution.NetworkProperty]; named {
		t.Errorf("an action that reaches nothing is sent with %s=%q", execution.NetworkProperty, got)
	}
	// A test with no services reaches nothing either: it is sent to the
	// runner sandboxes that reach nothing, where its loopback is its own.
	test := plan.Action{Declared: &pluginv1.Action{Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}, Command: &pluginv1.Command{Arguments: []string{"true"}}}}
	_, staged = fetching(t, snapshot, test)
	for _, property := range []string{execution.NetworkProperty, execution.RunnerProperty} {
		if got, named := staged.Platform[property]; named {
			t.Errorf("a test with no services is sent with %s=%q", property, got)
		}
	}
	// What the provisioner holds is not written over: its platform is
	// every action's.
	if _, named := installed().Platform[execution.NetworkProperty]; named {
		t.Error("the workers' platform was changed by staging a fetch")
	}
}

// A shared build reaches no network, as any step of a build does: it is
// sent to the runner sandboxes that reach nothing, though it belongs to no project as a shared fetch does. The
// control is a shared fetch with a command of its own, which is sent
// where the network is reached, and which reads no source either.
func TestASharedBuildReachesNoNetwork(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"go.mod": "module lab\n", "main.go": "package main\n"})
	command := &pluginv1.Command{Arguments: []string{"go", "build", "std"}}
	outputs := []*pluginv1.Output{{Path: "~/.cache/go-build/"}}
	std := plan.Action{Repository: "", Declared: &pluginv1.Action{Name: "compile/std", Command: command, Outputs: outputs, Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}}}
	_, staged := fetching(t, snapshot, std)
	if got, named := staged.Platform[execution.NetworkProperty]; named {
		t.Errorf("a shared build is sent with %s=%q", execution.NetworkProperty, got)
	}
	if len(staged.Inputs) != 0 {
		t.Errorf("a shared build is given %v of its repository, and reads no source", staged.Inputs)
	}
	std.Sources = []pattern.Group{{Patterns: []string{"go.mod"}}}
	if got := inputsOf(t, snapshot, std); len(got) != 1 || got[0] != "go.mod" {
		t.Fatalf("staged %v", got)
	}
	fetch := plan.Action{Declared: &pluginv1.Action{Name: "fetch/m", Command: command, Outputs: outputs, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}}
	_, staged = fetching(t, snapshot, fetch)
	if got := staged.Platform[execution.NetworkProperty]; got != execution.Egress || !networked(staged) {
		t.Errorf("the control, a shared fetch, is sent with %s=%q, reaching the network %v", execution.NetworkProperty, got, networked(staged))
	}
	if len(staged.Inputs) != 0 {
		t.Errorf("a shared fetch is given %v of its repository", staged.Inputs)
	}
}
