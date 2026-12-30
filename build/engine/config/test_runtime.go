package config

import (
	"fmt"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"go.yaml.in/yaml/v4"
)

// TestRuntime declares additional data for a Component's inferred tests.
// Inputs are relative to Directory, the catalog file's directory; references
// keep the catalog's existing scope. Commands and test selection belong to
// the plugin. Tools name the repository's mise pins, never versions.
type TestRuntime struct {
	Application *Service
	// Repository is the repository it is written in; File the catalog
	// file, relative to it.
	Repository, File, Directory string
	Entity                      entity.Ref
	Inputs, Tools               []string
	InputsByAction              map[string][]string
	Environment                 map[string]string
}

func readTestRuntime(file place, directory string, ref entity.Ref, node *yaml.Node) (TestRuntime, error) {
	wrong := func(line int, format string, args ...any) (TestRuntime, error) {
		return TestRuntime{}, file.at(line, format, args...)
	}
	if node.Kind != yaml.MappingNode {
		return wrong(node.Line, "spec.frontseat.test is a map of application, inputs, inputsByAction, tools and environment")
	}
	if err := componentOnly(ref, node, "spec.frontseat.test"); err != nil {
		return TestRuntime{}, file.in(err)
	}
	out := TestRuntime{Repository: file.repository, File: file.file, Directory: directory, Entity: ref}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, said := node.Content[i], node.Content[i+1]
		switch key.Value {
		case "application":
			if said.Kind != yaml.MappingNode {
				return wrong(said.Line, "test.application must select a program")
			}
			for j := 0; j < len(said.Content); j += 2 {
				switch said.Content[j].Value {
				case "program", "ports", "ready", "ready-timeout", "environment":
				default:
					return wrong(said.Content[j].Line, "test.application takes no key %s", said.Content[j].Value)
				}
			}
			app, err := readService(file, directory, ref, said)
			if err != nil {
				return TestRuntime{}, err
			}
			for _, check := range app.Said.Ready {
				if check.GetCommand() != nil {
					return wrong(said.Line, "test.application readiness checks use http or port")
				}
			}
			out.Application = &app
		case "inputs", "tools":
			items, err := testList(key.Value, said)
			if err != nil {
				return wrong(said.Line, "%v", err)
			}
			if key.Value == "inputs" {
				out.Inputs = items
			} else {
				out.Tools = items
			}
		case "inputsByAction":
			if said.Kind != yaml.MappingNode {
				return wrong(said.Line, "test.inputsByAction must map action names to input lists")
			}
			out.InputsByAction = make(map[string][]string, len(said.Content)/2)
			for j := 0; j < len(said.Content); j += 2 {
				name, list := said.Content[j], said.Content[j+1]
				if label, err := model.ParseLabel("//:" + name.Value); err != nil || name.ShortTag() != "!!str" || !pattern.Name(label.Plugin) || pattern.CheckActionName(label.Name) != nil || strings.Contains(label.Name, "@") {
					return wrong(name.Line, "test.inputsByAction requires a plugin and an unsharded action name, such as go.test/config")
				}
				items, err := testList("inputsByAction."+name.Value, list)
				if err != nil {
					return wrong(list.Line, "%v", err)
				}
				out.InputsByAction[name.Value] = items
			}
		case "environment":
			if said.Kind != yaml.MappingNode {
				return wrong(said.Line, "test.environment is a map of names to text values")
			}
			out.Environment = make(map[string]string, len(said.Content)/2)
			for j := 0; j+1 < len(said.Content); j += 2 {
				name, content := said.Content[j], said.Content[j+1]
				if name.ShortTag() != "!!str" || !testservice.Exportable(name.Value) {
					return wrong(name.Line, "test.environment contains an invalid variable name")
				}
				value, ok := text(content)
				if !ok || strings.ContainsRune(value, '\x00') {
					return wrong(content.Line, "test.environment.%s must be text without NUL", name.Value)
				}
				out.Environment[name.Value] = value
			}
		default:
			return TestRuntime{}, &model.Mistake{Repository: file.repository, File: file.file, Line: key.Line, Message: "spec.frontseat.test takes no key " + key.Value, Help: "it takes application, inputs, inputsByAction, tools and environment"}
		}
	}
	return out, nil
}

func testList(key string, node *yaml.Node) ([]string, error) {
	read, err := valueOf(&pluginv1.OptionDeclaration{Name: "test." + key, Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{}}}}, node)
	if err != nil {
		return nil, err
	}
	items := read.GetStringListValue().GetValues()
	for _, item := range items {
		if item == "" || strings.ContainsRune(item, '\x00') {
			return nil, fmt.Errorf("test.%s entries must be nonempty text without NUL", key)
		}
	}
	return items, nil
}
