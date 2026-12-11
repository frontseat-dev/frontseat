package pluginhost_test

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// generatorPins are a repository's pins of what runs openapi-generator,
// the generator's with the postinstall that makes its jar a program.
const generatorPins = "[tools]\njava = \"temurin-21.0.12+8.0.LTS\"\ngo = \"1.27.3\"\n\n[tools.openapi-generator]\nversion = \"7.26.0\"\npostinstall = \"make it a program\"\n"

// generatorFixture is the openapi-generator plugin's: a configuration
// that generates Go from a spec of another directory, required of the
// OpenAPI plugin by its path, into a directory of its own, whose Go and
// the generator's own files are generated source.
func generatorFixture(t *testing.T) conformance.Fixture {
	context := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"java": "temurin-21.0.12+8.0.LTS", "openapi-generator": "7.26.0", "go": "1.27.3"}}
	spec := &pluginv1.Coordinate{Ecosystem: "openapi", Name: "orders/openapi.yaml"}
	pinned := func(source files) files {
		source["mise.toml"] = generatorPins
		return source
	}
	return conformance.Fixture{
		Name: "openapi-generator", ABI: 37, Description: &pluginv1.DescribeResponse{Name: "openapi-generator", Interests: []string{"**/openapi-generator.yaml", "**/openapi-generator.*.yaml", "!**/node_modules/**", "!**/testdata/**"}, GeneratesSources: true},
		Source: pinned(fixtureSource(t, "openapi-generator", "valid")), Absent: files{"mise.toml": generatorPins}, Malformed: pinned(fixtureSource(t, "openapi-generator", "malformed")), ErrorCode: "INVALID_YAML",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "openapi-generator", Manifest: "app/openapi-generator.yaml", AlwaysArranged: true,
			Requires: []*pluginv1.Requirement{{Coordinate: spec, Origin: &pluginv1.Origin{Path: "app/openapi-generator.yaml", Line: 2}}},
			Actions: []*pluginv1.Action{{
				Name: "generate",
				Command: &pluginv1.Command{Arguments: []string{"openapi-generator", "generate", "-c", "openapi-generator.yaml", "--enable-post-process-file",
					"--global-property", "models=,apis=,supportingFiles=client.go:configuration.go:response.go:utils.go,apiTests=false,modelTests=false,apiDocs=false,modelDocs=false",
					"--additional-properties", "withGoMod=false,hideGenerationTimestamp=true"}, Environment: map[string]string{"GO_POST_PROCESS_FILE": "gofmt -w"}},
				Inputs:  []*pluginv1.Input{pluginhost.SourceInput("openapi-generator.yaml"), {Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_Coordinate{Coordinate: spec}, Into: "{root}"}}}},
				Outputs: []*pluginv1.Output{{Path: "gen/"}},
				Tools:   []string{"java", "openapi-generator", "go"},
				Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
			}},
			GeneratedSources: []*pluginv1.GeneratedSource{{Action: "generate", Output: "gen/", Directory: "gen", Patterns: []string{"model_*.go", "api_*.go", "client.go", "configuration.go", "response.go", "utils.go", ".openapi-generator/FILES", ".openapi-generator/VERSION"}}},
		}},
		Reads:          []conformance.Observation{{Import: "glob", Argument: "openapi-generator.yaml\x00openapi-generator.*.yaml", Directory: "app", Found: true}, {Import: "read", Argument: "app/openapi-generator.yaml", Found: true}, {Import: "read", Argument: "mise.toml", Found: true}},
		Arrange:        &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: []string{"generate"}, Handed: []*pluginv1.Handoff{{Coordinate: spec, Into: "../orders"}}},
		Files:          []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: []string{"generate"}}, ArrangeErrorCode: "MISSING_SPEC", ArrangeErrorPath: "app/openapi-generator.yaml",
	}
}
