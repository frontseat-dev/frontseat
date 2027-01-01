package tools_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
)

// sentEach keeps every action it was asked to run, and answers as
// installing does.
type sentEach struct {
	mu   sync.Mutex
	sent []execution.Action
}

func (s *sentEach) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	s.mu.Lock()
	s.sent = append(s.sent, action)
	s.mu.Unlock()
	return installing{}.Execute(ctx, action)
}

// An action that says the platform it runs on is given its tools by the
// provisioner of that platform: what installs them is sent with the
// properties the settings name for it, reaching the network, and what
// asks mise for their environment with the same, at the root, recorded;
// what the daemon keeps of the grid's answers is kept apart, so the same
// tool of the same pins is installed again for it, and once for each
// run's platform however often it is asked. Refused by name: a platform
// the settings name no workers of, and one not yet made, of a provisioner
// that was joined. The control: the workers' own
// provisioner sends what it installs with their own properties.
func TestAnActionsToolsAreInstalledForThePlatformItRunsOn(t *testing.T) {
	grid := &sentEach{}
	_, p, action := pinnedGo(t, grid)
	amd64 := map[string]string{"OSFamily": "linux", "ISA": "x86-64", "pool": "emulated"}
	p.Platforms = map[string]map[string]string{"linux/amd64": amd64}
	p.Answers, p.Root = &cache.Remembering{Executor: grid}, execution.HeldRoot
	if _, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
		t.Fatal(err)
	}
	on, err := p.On("linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := p.On("linux/amd64"); err != nil || again != on {
		t.Errorf("asked again, the provisioner of linux/amd64 is %p, %v; want the one made for the run, %p", again, err, on)
	}
	if !maps.Equal(on.Platform, amd64) {
		t.Errorf("the provisioner of linux/amd64 sends %v, want what the settings name for it, %v", on.Platform, amd64)
	}
	action.Platform = on.Platform
	for range 2 {
		if _, err := on.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	installs := map[string]int{}
	for _, each := range grid.sent {
		label, platform := each.Label, each.Platform
		switch {
		case strings.HasPrefix(label, "mise install ") && platform["pool"] == "emulated":
			installs["linux/amd64"]++
			if !maps.Equal(platform, execution.Reaching(amd64)) {
				t.Errorf("%s was sent with %v, want linux/amd64's, reaching the network", label, platform)
			}
		case platform["pool"] == "emulated":
			installs["asked on linux/amd64"]++
			if !maps.Equal(platform, execution.Recorded(amd64, p.Root)) {
				t.Errorf("%s was sent with %v, want linux/amd64's, at the root, recorded", label, platform)
			}
		case strings.HasPrefix(label, "mise install "):
			installs["own"]++
			if !maps.Equal(platform, execution.Reaching(p.Platform)) {
				t.Errorf("the control: %s was sent with %v, want the workers' own, reaching the network", label, platform)
			}
		}
	}
	if installs["linux/amd64"] != 1 || installs["own"] != 1 || installs["asked on linux/amd64"] != 1 {
		t.Errorf("sent = %v, want Go installed once for the workers and once for linux/amd64, and its environment asked once on linux/amd64", installs)
	}
	p.Platforms["linux/arm64"] = map[string]string{"OSFamily": "linux", "ISA": "aarch64"}
	p.Join()
	if again, err := p.On("linux/amd64"); err != nil || again != on {
		t.Errorf("the provisioner of linux/amd64, asked again once joined: %p, %v; want the one made, which was joined with it", again, err)
	}
	if _, err := p.On("linux/arm64"); !errors.Is(err, tools.ErrEnded) {
		t.Errorf("a provisioner of a platform asked of one joined: %v; want none made, as it would be joined by no one", err)
	}
	if _, err := p.On("linux/riscv64"); !errors.Is(err, tools.ErrPlatformNotServed) || !strings.Contains(err.Error(), "linux/riscv64") {
		t.Errorf("a platform the settings do not name: %v; want it refused by name", err)
	}
}

func TestDefaultAndNamedWorkersShareOnlyIdenticalToolInstalls(t *testing.T) {
	for _, pool := range []string{"default", "other"} {
		t.Run(pool, func(t *testing.T) {
			grid := &sentEach{}
			root, p, _ := pinnedGo(t, grid)
			p.Platform = map[string]string{"OSFamily": "linux", "ISA": "aarch64", "pool": "default"}
			named := maps.Clone(p.Platform)
			named["pool"] = pool
			p.Platforms = map[string]map[string]string{"linux/arm64": named}
			on, err := p.On("linux/arm64")
			if err != nil {
				t.Fatal(err)
			}
			installedGo(t, p, root)
			installedGo(t, on, root)
			p.Platforms["linux/amd64"] = named
			other, err := p.On("linux/amd64")
			if err != nil || other == on || other == p {
				t.Fatalf("different lock target shared a provisioner or failed: %v", err)
			}
			p.Join()
			if again, err := p.On("linux/arm64"); err != nil || again != on {
				t.Fatalf("previously used platform lost after Join: %v", err)
			}
			want := 1
			if pool != "default" {
				want = 2
			}
			if got := len(grid.sent); got != want {
				t.Fatalf("sent %d install requests, want %d", got, want)
			}
		})
	}
}
