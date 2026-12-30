package run

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
)

// forNeeds prevents runtime-only artifacts from being handed to the consuming
// test, and one provider's files from being handed to another provider.
func forNeeds(handed []schedule.Handed, needs []model.Label) []schedule.Handed {
	var out []schedule.Handed
	for _, each := range handed {
		if slices.Contains(needs, each.From) {
			out = append(out, each)
		}
	}
	return out
}

func (runner Runner) serviceInputs(ctx context.Context, snapshot *source.Snapshot, tools *tools.Provisioner, action plan.Action, handed []schedule.Handed, staged execution.Action) (execution.Action, error) {
	if action.Beside == nil {
		return staged, nil
	}
	var description runnerv1.RunnerSandbox
	if err := proto.Unmarshal(action.Beside.Sandbox, &description); err != nil {
		return execution.Action{}, err
	}
	programs := map[string]execution.Action{}
	var image string
	if worker, ok := runner.Executor.(interface{ ServiceImage(bool) string }); ok {
		image = worker.ServiceImage(stage.NativeWorker(&description, staged.Platform))
	}
	if description.Application != nil && image == "" {
		return execution.Action{}, fmt.Errorf("test.application needs a worker with native application support")
	}
	for _, service := range stage.RuntimeEntries(&description) {
		program, found := action.Beside.Programs[service.GetName()]
		if !found {
			continue
		}
		inputs, err := runner.generated(ctx, snapshot.Tree, program, forNeeds(handed, program.Needs))
		if err != nil {
			return execution.Action{}, err
		}
		left, clash, err := runner.together(ctx, inputs)
		if err != nil {
			return execution.Action{}, err
		}
		if clash != "" {
			return execution.Action{}, fmt.Errorf("%s runtime inputs: %s", program.Label, clash)
		}
		prepared, err := stage.Program(ctx, snapshot, runner.Excerpts, program, tools, runner.Downloads, left, service.GetService().GetEnvironment())
		if err != nil {
			return execution.Action{}, err
		}
		if service != description.Application && image != "" {
			prepared.Platform["container-image"] = image
		}
		programs[service.GetName()] = prepared
	}
	return stage.Runtimes(staged, &description, programs)
}
