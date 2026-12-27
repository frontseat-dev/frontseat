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
	platforms map[string]map[string]string
	formats   map[string]repb.Command_OutputDirectoryFormat
}

func (s *sent) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	s.mu.Lock()
	s.platforms[action.Label] = action.Platform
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
	grid := &sent{formats: make(map[string]repb.Command_OutputDirectoryFormat), platforms: map[string]map[string]string{}}
	p := &tools.Provisioner{Executor: grid, Platform: testgrid.Platform(), Root: execution.HeldRoot}
	action := execution.Action{Label: "//repo/module:compile", Root: root, WorkingDirectory: "repo/module", Arguments: []string{"go", "build", "./..."}, Platform: p.Platform}
	if _, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
		t.Fatal(err)
	}
	installs := 0
	for label, platform := range grid.platforms {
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
		} else if !maps.Equal(platform, execution.Recorded(p.Platform)) {
			// The control: what does not fetch is not sent there.
			t.Errorf("%s, which fetches nothing, was sent with %v, want the platform of the root, recorded", label, platform)
		}
	}
	if installs == 0 {
		t.Fatalf("no tool was installed: asked %v", grid.platforms)
	}
	if _, named := p.Platform[execution.NetworkProperty]; named {
		t.Error("the provisioner's platform, every action's, was changed")
	}
}
