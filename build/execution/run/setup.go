package run

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
)

func (ing running) SetupKey(a plan.Action) string {
	// These paths may never run a command, or decide their environment only
	// after examining test inputs, applying fixes or resolving downloads.
	d := a.Declared
	if ing.runner.Fix || a.InStep != nil || a.IsRefused() || a.IsProgram() || d.GetTest().GetIdleWithoutInputs() || len(d.GetCommand().GetArguments()) == 0 || len(d.GetSharedFetch().GetDownloads()) != 0 {
		return ""
	}
	if keys := ing.runner.keys; keys != nil && len(keys.failed) > 0 {
		i, _ := keys.next.graph.Position(a.Label)
		if keys.failed[i] != nil {
			return ""
		}
	}
	return tools.EnvironmentRequestKey(a.Repository, d.GetPlatform(), d.GetTools(), d.GetCommand().GetEnvironment())
}

func (ing running) Prepare(ctx context.Context, a plan.Action) error {
	_, err := stage.EnvironmentID(ctx, ing.source, a, ing.tools)
	return err
}

func (ing running) SetupFailed(ctx context.Context, a plan.Action, err error) {
	ing.execute(ctx, a, nil, err)
}
