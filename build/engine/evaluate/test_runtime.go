package evaluate

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type testOwner struct {
	repository string
	entity     entity.Ref
}

// testRuntimes adds only data to inferred tests, after catalog ownership is
// known. The adapter's command, directory, selection, outputs and generated
// acceptance are retained. Every plugin and shard follows this same path.
func testRuntimes(out *Evaluation, configured map[string][]config.TestRuntime, pinned map[string]pinned) error {
	if len(configured) == 0 {
		return nil
	}
	type prepared struct {
		config.TestRuntime
		reading  catalogReading
		byAction map[string]catalogReading
	}
	settings := map[testOwner]prepared{}
	known := map[testOwner]bool{}
	for _, entity := range out.Entities {
		known[testOwner{entity.Repository, entity.Ref}] = true
	}
	for _, repository := range slices.Sorted(maps.Keys(configured)) {
		for _, written := range configured[repository] {
			key := testOwner{repository, written.Entity}
			if !known[key] {
				return &model.Mistake{Repository: written.Repository, File: written.File, Message: fmt.Sprintf("test runtime settings name %s, which the catalog has not discovered in this repository", written.Entity)}
			}
			if _, twice := settings[key]; twice {
				return &model.Mistake{Repository: written.Repository, File: written.File, Message: fmt.Sprintf("%s declares test runtime data twice", written.Entity)}
			}
			reading, err := readCatalogInputs(repository, written.Directory, written.File, "test.inputs", written.Inputs)
			if err != nil {
				return err
			}
			for _, tool := range written.Tools {
				if pinned[repository].tools[tool] == "" {
					return &model.Mistake{Repository: written.Repository, File: written.File, Message: fmt.Sprintf("test.tools names %q, which this repository's mise.toml does not pin", tool)}
				}
			}
			runtime := prepared{TestRuntime: written, reading: reading}
			if len(written.InputsByAction) > 0 {
				runtime.byAction = make(map[string]catalogReading, len(written.InputsByAction))
				for _, name := range slices.Sorted(maps.Keys(written.InputsByAction)) {
					inputs := slices.Concat(written.Inputs, written.InputsByAction[name])
					specific, err := readCatalogInputs(repository, written.Directory, written.File, "test.inputsByAction."+name, inputs)
					if err != nil {
						return err
					}
					runtime.byAction[name] = specific
				}
			}
			settings[key] = runtime
		}
	}
	// Many atoms share one project. Resolve its owner once, not for every
	// shard; graph.Owners keeps the normal nested ownership semantics.
	owners, owning := map[string]testOwner{}, graph.Owning(out.Entities)
	for i := range out.Actions {
		action := &out.Actions[i]
		if !plainTest(*action) {
			continue
		}
		key, found := owners[action.Label.Path]
		if !found {
			owner, _ := owning.Of(action.Label.Path)
			key = testOwner{owner.Repository, owner.Ref}
			owners[action.Label.Path] = key
		}
		setting, found := settings[key]
		if !found {
			continue
		}
		reading := setting.reading
		if len(setting.byAction) > 0 {
			name, _, _ := strings.Cut(action.Label.Name, "@")
			if specific, ok := setting.byAction[action.Label.Plugin+"."+name]; ok {
				reading = specific
			}
		}
		if read := reading.groups(); len(read) > 0 {
			action.Sources = append(slices.Clone(action.Sources), read...)
		}
		action.References = append(slices.Clone(action.References), reading.references...)
		if len(setting.Tools) > 0 {
			// Cached plugin replies are immutable. Only the plan's copy is
			// extended; the next build must not inherit this configuration.
			action.Declared = withTools(action.Declared, setting.Tools)
		}
		// A name the action's own command sets cannot be given as written
		// as well: said here, and of the file that wrote it. A test has no
		// fix: only a check has one.
		// Asked without sorting, since most are given none of them: the
		// first by name is the one said.
		twice := ""
		for name := range setting.Environment {
			_, command := action.Declared.GetCommand().GetEnvironment()[name]
			if command && (twice == "" || name < twice) {
				twice = name
			}
		}
		if twice != "" {
			return &model.Mistake{Repository: setting.Repository, File: setting.File, Message: fmt.Sprintf("test.environment gives %s, which %s sets for itself", twice, action.Label)}
		}
		action.Environment = setting.Environment
	}
	return nil
}

// withTools is a copy of a declared action that runs with the tools
// named as well. Only its list of tools is its own: every other field is
// the declared action's, which a plugin's cached reply holds and nothing
// changes, so a copy as deep as proto.Clone's is not made for each test.
func withTools(declared *pluginv1.Action, tools []string) *pluginv1.Action {
	copied := &pluginv1.Action{}
	into := copied.ProtoReflect()
	declared.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		into.Set(field, value)
		return true
	})
	// Clipped, so that what is added is never written into the declared
	// action's own list.
	copied.Tools = slices.Clip(declared.Tools)
	for _, tool := range tools {
		if !slices.Contains(copied.Tools, tool) {
			copied.Tools = append(copied.Tools, tool)
		}
	}
	return copied
}

// plainTest says whether an action is a project's test that a worker
// runs: a plugin's, of a project, that its plugin does not refuse. Only
// such a test is given its runtime and the services its Component's tests
// are given.
func plainTest(action plan.Action) bool {
	return action.IsTest() && !action.IsShared() && action.InStep == nil && !action.IsRefused()
}
