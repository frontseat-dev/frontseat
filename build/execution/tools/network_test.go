package tools_test

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
)

// sent keeps the platform each action was sent with, by its label, and
// answers as installing does.
type sent struct {
	mu        sync.Mutex
	actions   map[string]execution.Action
	recording bool
	formats   map[string]repb.Command_OutputDirectoryFormat
}

func (s *sent) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	s.mu.Lock()
	s.actions[action.Label] = action
	if s.formats != nil {
		s.formats[action.Label] = action.Command().GetOutputDirectoryFormat()
	}
	s.mu.Unlock()
	return installing{}.Execute(ctx, action)
}

// The install of a tool fetches it, so it is sent to the runner sandboxes
// that reach the network, where no root is fixed and nothing is
// recorded; what asks mise for the tool's environment reaches nothing
// and is sent where every such action runs, at the grid's root,
// recorded (execution.Recorded). Neither changes the provisioner's platform,
// which is every action's.
func TestTheInstallOfAToolIsSentWhereTheNetworkIsReached(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, filepath.Join(root, "repo"))
	grid := &sent{formats: make(map[string]repb.Command_OutputDirectoryFormat), actions: map[string]execution.Action{}}
	p := &tools.Provisioner{Executor: grid, Platform: testgrid.Platform(), Root: execution.HeldRoot}
	action := execution.Action{Label: "//repo/module:compile", Root: root, WorkingDirectory: "repo/module", Arguments: []string{"go", "build", "./..."}, Platform: p.Platform}
	if _, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
		t.Fatal(err)
	}
	installs := 0
	for label, sentAction := range grid.actions {
		platform := sentAction.Platform
		if strings.HasPrefix(label, "mise install ") {
			installs++
			if grid.formats[label] != repb.Command_TREE_AND_DIRECTORY {
				t.Errorf("%s requested %s", label, grid.formats[label])
			}
			if !maps.Equal(platform, execution.Reaching(p.Platform)) {
				t.Errorf("%s was sent with %v, want the platform that reaches the network alone", label, platform)
			}
		} else if grid.formats[label] != repb.Command_TREE_ONLY {
			t.Errorf("%s requested %s", label, grid.formats[label])
		} else if !maps.Equal(platform, execution.Recorded(p.Platform, p.Root)) {
			// The control: what does not fetch is not sent there.
			t.Errorf("%s, which fetches nothing, was sent with %v, want the platform of the root, recorded", label, platform)
		}
	}
	if installs == 0 {
		t.Fatalf("no tool was installed: asked %v", grid.actions)
	}
	if _, named := p.Platform[execution.NetworkProperty]; named {
		t.Error("the provisioner's platform, every action's, was changed")
	}
}

func (s *sent) RecordsLocally() bool { return s.recording }

func TestLocalEnvironmentUsesLazyInputsWithExactLookup(t *testing.T) {
	for _, recording := range []bool{false, true} {
		local := &sent{recording: recording, actions: map[string]execution.Action{}}
		_, p, action := pinnedGo(t, local)
		if _, err := p.Use(t.Context(), action, "repo", []string{"go"}, false, nil); err != nil {
			t.Fatal(err)
		}
		want := p.Platform
		if recording {
			want = p.Recorded()
		}
		env, ok := local.actions["mise env go"]
		if exact, weak := execution.Lookups(env); !ok || !exact || weak || !maps.Equal(env.Platform, want) {
			t.Fatalf("recording=%v platform=%v want %v exact=%v weak=%v", recording, env.Platform, want, exact, weak)
		}
		for label, install := range local.actions {
			if strings.HasPrefix(label, "mise install ") && !maps.Equal(install.Platform, execution.Reaching(p.Platform)) {
				t.Fatalf("%s used %v", label, install.Platform)
			}
		}
	}
}
