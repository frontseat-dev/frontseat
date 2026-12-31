package stage

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/image"
)

// RuntimeEntries lists dependencies first and the application under test last.
func RuntimeEntries(d *runnerv1.RunnerSandbox) []*runnerv1.RunnerService {
	if d.Application == nil {
		return d.Services
	}
	return append(slices.Clone(d.Services), d.Application)
}

// Runtimes places each separately prepared root below the reserved runtime
// directory. Each retains ordinary REAPI input composition and collision
// checks; the complete closure is included in the action's key.
func Runtimes(action execution.Action, description *runnerv1.RunnerSandbox, programs map[string]execution.Action) (execution.Action, error) {
	if NativeWorker(description, action.Platform) {
		platform := make(map[string]string, len(action.Platform)+1)
		maps.Copy(platform, action.Platform)
		platform[execution.RunnerProperty] = execution.RunnerNative
		if hasSetup(description) {
			platform[execution.RunnerProperty] = execution.RunnerSetup
		}
		action.Platform = platform
	}
	if action.Prepared == nil {
		action.Prepared = map[string]execution.Action{}
	}
	if action.Written == nil {
		action.Written = map[string]execution.Written{}
	}
	for _, service := range RuntimeEntries(description) {
		program, found := programs[service.GetName()]
		if !found {
			if service == description.Application {
				return execution.Action{}, fmt.Errorf("test.application has no prepared program")
			}
			continue
		}
		if !testservice.Named(service.GetName()) {
			return execution.Action{}, fmt.Errorf("invalid prepared runtime name")
		}
		root := path.Join(RuntimeDirectory, service.GetName())
		if program.Told == nil {
			return execution.Action{}, fmt.Errorf("a service's program tells its confiner nothing")
		}
		layout, err := confine.ReadAction(program.Told)
		if err != nil {
			return execution.Action{}, err
		}
		program.Directories = append(program.Directories, layout.Home, layout.Temporary)
		action.Prepared[root] = program
		runtimeImage := strings.TrimPrefix(program.Platform["container-image"], "docker://")
		if service == description.Application {
			if runtimeImage != "" {
				return execution.Action{}, fmt.Errorf("test.application runs on the test worker without a service image")
			}
		} else if _, err := image.Read(runtimeImage); err != nil {
			return execution.Action{}, fmt.Errorf("the image a program is prepared in %w", err)
		}
		service.Program = &runnerv1.RunnerProgram{Root: root, Directory: path.Clean(program.WorkingDirectory), Arguments: program.Arguments, Image: runtimeImage, Platform: maps.Clone(program.Platform)}
		// Program environment is in what its root tells its confiner,
		// never passed to the image entrypoint or the confiner itself.
		service.Service.Environment = nil
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(description)
	if err != nil {
		return execution.Action{}, err
	}
	action.Written = put(action.Written, RunnerSandbox, execution.Written{Content: encoded})
	return action, nil
}

// NativeWorker prevents an older runner from ignoring required health checks.
func NativeWorker(d *runnerv1.RunnerSandbox, platform map[string]string) bool {
	return hasSetup(d) || platform["OSFamily"] == "darwin" || d.Application != nil || slices.ContainsFunc(d.Services, func(s *runnerv1.RunnerService) bool { return s.GetReadiness() != nil || s.GetLiveness() != nil })
}

func hasSetup(d *runnerv1.RunnerSandbox) bool {
	return slices.ContainsFunc(d.Services, func(s *runnerv1.RunnerService) bool { return s.GetSetup() != nil })
}
