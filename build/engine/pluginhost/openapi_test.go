package pluginhost_test

import (
	"errors"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// openapiFixture is the OpenAPI plugin's: the spec an API entity names,
// a project with no action that hands over the spec and the file its
// reference reaches, and nothing else of its directory.
func openapiFixture(t *testing.T) conformance.Fixture {
	context := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}
	return arrangingNothing(context, conformance.Fixture{
		Name: "openapi", ABI: 38, Description: &pluginv1.DescribeResponse{Name: "openapi", Interests: []string{"**/catalog-info.yaml", "**/openapi.yaml", "**/openapi.yml", "**/openapi.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: fixtureSource(t, "openapi", "valid"), Absent: files{}, Malformed: fixtureSource(t, "openapi", "malformed"), ErrorCode: "INVALID_YAML",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "pets-api", Kind: "openapi-spec", Manifest: "app/openapi.yaml",
			Provides:  []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "openapi", Name: "app/openapi.yaml"}, Sources: "spec"}},
			InputSets: []*pluginv1.InputSet{{Name: "spec", Inputs: []*pluginv1.Input{pluginhost.SourceInput("openapi.yaml"), pluginhost.SourceInput("schemas/pet.yaml")}}},
		}},
		Reads: []conformance.Observation{{Import: "read", Argument: "app/catalog-info.yaml", Found: true}, {Import: "read", Argument: "app/openapi.yaml", Found: true}, {Import: "read", Argument: "app/schemas/pet.yaml", Found: true}},
	})
}

// A reference a build could not follow is refused by its own reason
// through the module, as the host reads it; the control is the same
// spec referring to a file of its directory, which is a project.
func TestOpenAPIRefusesAReferenceABuildCannotFollowByName(t *testing.T) {
	t.Parallel()
	plugin := conformance.Plugin(t, "openapi")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}}
	spec := func(reference string) files {
		return files{"app/openapi.yaml": "openapi: 3.1.0\ncomponents:\n  schemas:\n    Pet: {$ref: '" + reference + "'}\n", "app/pet.yaml": "type: object\n", "shared/pet.yaml": "type: object\n"}
	}
	answer := new(pluginv1.AnalyzeResponse)
	if _, err := plugin.Call(t.Context(), spec("pet.yaml"), "Analyze", request, answer); err != nil || len(answer.GetAnalyses()[0].GetProjects()) != 1 {
		t.Fatalf("a spec whose reference stays beneath it was not a project: %v, %v", answer, err)
	}
	for reference, reason := range map[string]string{
		"https://example.com/pet.yaml": "REMOTE_REFERENCES_NOT_SERVED",
		"../../pet.yaml":               "REFERENCE_OUTSIDE_REPOSITORY",
		"../shared/pet.yaml":           "REFERENCES_OUTSIDE_PROJECT_NOT_SERVED",
		"absent.yaml":                  "MISSING_REFERENCE",
	} {
		t.Run(reference, func(t *testing.T) {
			_, err := plugin.Call(t.Context(), spec(reference), "Analyze", request, new(pluginv1.AnalyzeResponse))
			var failure *pluginhost.Error
			if !errors.As(err, &failure) || failure.Reason != reason {
				t.Fatalf("refused for %v, and was to be for %s", err, reason)
			}
		})
	}
}
