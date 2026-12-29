package tools_test

import (
	"context"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

type workerPathCheck struct {
	t   *testing.T
	mac bool
}

func (w workerPathCheck) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	setup, err := confine.ReadAction(action.Told)
	if err != nil {
		return execution.Result{}, err
	}
	for _, v := range setup.Environment {
		if v.Name == "PATH" {
			path := strings.Join(v.Parts, "")
			if strings.Contains(":"+path+":", ":/opt/homebrew/bin:") != w.mac || strings.Contains(path, "host-only") {
				w.t.Errorf("%s given %q on %v", action.Label, path, action.Platform)
			}
			return installing{}.Execute(ctx, action)
		}
	}
	w.t.Errorf("%s missing PATH", action.Label)
	return installing{}.Execute(ctx, action)
}

func TestMiseSearchPathFollowsWorkerPlatform(t *testing.T) {
	t.Setenv("PATH", "/host-only")
	for _, os := range []string{"darwin", "linux"} {
		_, p, a := pinnedGo(t, workerPathCheck{t, os == "darwin"})
		p.Platform["OSFamily"] = os
		if _, err := p.Use(t.Context(), a, "repo", []string{"go"}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
}
