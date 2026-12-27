package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"strings"
	"testing"
	"time"
)

func bufFixture(t *testing.T) conformance.Fixture {
	context := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}
	return arrangingNothing(context, conformance.Fixture{
		Name: "buf", ABI: 53, Description: &pluginv1.DescribeResponse{Name: "buf", Interests: []string{"**/buf.yaml", "**/buf.gen.yaml", "**/buf.gen.*.yaml", "!**/testdata/**"}, GeneratesSources: true, GeneratorConfigurations: []string{"**/buf.gen.yaml", "**/buf.gen.*.yaml"}},
		Source: fixtureSource(t, "buf", "valid"), Absent: files{}, Malformed: fixtureSource(t, "buf", "malformed"), ErrorCode: "INVALID_MANIFEST",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "buf-workspace", Manifest: "app/buf.yaml",
			Actions: []*pluginv1.Action{
				{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"buf", "lint"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("buf.yaml"), pluginhost.SourceInput("buf.lock"), pluginhost.SourceInput("**/*.proto")}, Tools: []string{"buf"}, Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{}}},
				{Name: "format", Command: &pluginv1.Command{Arguments: []string{"buf", "format", "-d", "--exit-code"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("buf.yaml"), pluginhost.SourceInput("**/*.proto")}, Tools: []string{"buf"}, Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"buf", "format", "-w"}}, Rewrites: []string{"**/*.proto"}}}},
				// A template whose output's files the plugin knows is
				// generated beneath the project, at where the repository
				// has it, and placed by the host where the template says:
				// at its destination outside the workspace, or in it.
				{Name: "generate/lib", Command: &pluginv1.Command{Arguments: []string{"buf", "generate", "--template", "buf.gen.lib.yaml", "-o", ".gen-lib/app"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("buf.yaml"), pluginhost.SourceInput("buf.lock"), pluginhost.SourceInput("**/*.proto"), pluginhost.SourceInput("buf.gen.lib.yaml")}, Tools: []string{"buf", "protoc-gen-go"}, Outputs: []*pluginv1.Output{{Path: ".gen-lib/lib/gen/"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
				{Name: "generate/buf.gen.yaml", Command: &pluginv1.Command{Arguments: []string{"buf", "generate", "-o", ".gen/app"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("buf.yaml"), pluginhost.SourceInput("buf.lock"), pluginhost.SourceInput("**/*.proto"), pluginhost.SourceInput("buf.gen.yaml")}, Tools: []string{"buf", "protoc-gen-go", "protoc-gen-connect-go"}, Outputs: []*pluginv1.Output{{Path: ".gen/app/gen/go/"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			},
			GeneratedSources: []*pluginv1.GeneratedSource{
				{Action: "generate/lib", Output: ".gen-lib/lib/gen/", Destination: "lib/gen", Patterns: []string{"**/*.pb.go", "**/*.pb.go.meta"}, Configuration: "app/buf.gen.lib.yaml"},
				{Action: "generate/buf.gen.yaml", Output: ".gen/app/gen/go/", Directory: "gen/go", Patterns: []string{"**/*.pb.go", "**/*.pb.go.meta", "**/*.connect.go"}, Configuration: "app/buf.gen.yaml"},
			},
		}},
		Reads:    []conformance.Observation{{Import: "read", Argument: "app/buf.yaml", Found: true}, {Import: "glob", Argument: "buf.gen.yaml\x00buf.gen.*.yaml", Directory: "app", Found: true}, {Import: "read", Argument: "app/buf.gen.lib.yaml", Found: true}, {Import: "read", Argument: "app/buf.gen.yaml", Found: true}},
		Report:   &pluginv1.ReportRequest{Context: context, Root: "app", Action: "format", Of: checkRun(100, []byte("--- hello/v1/hello.proto.orig\t2026-11-08 12:00:00.000000000 +0000\n+++ hello/v1/hello.proto\t2026-11-08 12:00:00.000000000 +0000\n@@ -1,3 +1,5 @@\n-message Hello {string message=1;}\n+message Hello {\n+  string message = 1;\n+}\n"), nil)},
		Findings: []*typev1.Diagnostic{{RuleId: "buf/format", Message: "it is not formatted as buf formats it", SourceLocation: &typev1.SourceLocation{Path: "app/hello/v1/hello.proto"}, Help: "Run `frontseat build --fix`, which runs buf format -w where the checkout is."}},
	})
}

func BenchmarkBufAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "buf")
	source := fixtureSource(b, "buf", "valid")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}}
	benchmarkAnalysis(b, plugin, "buf", source, request)
}

// `mise exec -- go test -run '^$' -bench '^BenchmarkBufAnalyze$' -benchmem
// -count=3 ./build/engine/pluginhost` measured 276–284 us and 1094
// allocations on 2026-11-14, including tracked YAML reads and host validation.
// The contract carries typed input messages; the allocation
// allowance includes those messages. The 3.5 ms time allowance is unchanged.
func TestBudgetOfBufAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 3500 * time.Microsecond, Allocs: 1150}, BenchmarkBufAnalyze)
}

// What the plugin does not serve of a template is refused at the
// template's action, naming the template, and the rest of the workspace
// is answered; the control is a template it serves.
func TestBufRejectsUnsupportedGeneration(t *testing.T) {
	t.Parallel()
	plugin := conformance.Plugin(t, "buf")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}}
	valid := "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen/go\ninputs:\n  - directory: .\n"
	cases := map[string]string{
		"remote input":                  strings.Replace(valid, "directory: .", "module: buf.build/acme/api", 1),
		"escaping input":                strings.Replace(valid, "directory: .", "directory: ../outside", 1),
		"absolute input":                strings.Replace(valid, "directory: .", "directory: /outside", 1),
		"two input formats":             strings.Replace(valid, "directory: .", "directory: .\n    git_repo: https://example.com/repo.git", 1),
		"remote generator":              strings.Replace(valid, "local: protoc-gen-go", "local: protoc-gen-go\n    remote: buf.build/protocolbuffers/go", 1),
		"builtin generator":             strings.Replace(valid, "local: protoc-gen-go", "local: protoc-gen-go\n    protoc_builtin: go", 1),
		"archive output":                strings.Replace(valid, "out: gen/go", "out: gen/go.zip", 1),
		"output outside the repository": strings.Replace(valid, "out: gen/go", "out: ../../outside", 1),
		"output absolute":               strings.Replace(valid, "out: gen/go", "out: /outside", 1),
		"output the repository":         strings.Replace(valid, "out: gen/go", "out: ..", 1),
		"output the workspace":          strings.Replace(valid, "out: gen/go", "out: .", 1),
	}
	// invoke is the refusal of the template's action, nil where it is
	// served.
	invoke := func(generation string) (*pluginv1.Action, error) {
		answer := new(pluginv1.AnalyzeResponse)
		if _, err := plugin.Call(t.Context(), files{"app/buf.yaml": "version: v2\nmodules: [{path: .}]\n", "app/buf.gen.yaml": generation}, "Analyze", request, answer); err != nil {
			return nil, err
		}
		for _, action := range answer.GetAnalyses()[0].GetProjects()[0].GetActions() {
			if action.GetName() == "generate" {
				return action, nil
			}
		}
		return nil, nil
	}
	if generate, err := invoke(valid); err != nil || generate.GetRefusal() != nil {
		t.Fatal(generate, err)
	}
	for name, generation := range cases {
		t.Run(name, func(t *testing.T) {
			generate, err := invoke(generation)
			if err != nil {
				t.Fatal(err)
			}
			if generate.GetRefusal() == nil || generate.GetChanges().GetConfiguration() != "app/buf.gen.yaml" || !strings.HasPrefix(generate.GetRefusal().GetMessage(), "app/buf.gen.yaml") {
				t.Fatalf("unsupported generation answered %v", generate)
			}
		})
	}
}

// A template is named buf.gen.yaml or buf.gen.<name>.yaml, and its action
// generate or generate/<name>: one whose name cannot be an action's is
// refused at an action of a name like it, naming its file, and a
// well-named one is accepted.
func TestBufNamesAnActionForEachTemplate(t *testing.T) {
	t.Parallel()
	plugin := conformance.Plugin(t, "buf")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}}
	template := "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: ../sdk/go/api\ninputs:\n  - directory: .\n"
	analyze := func(name string) (*pluginv1.AnalyzeResponse, error) {
		answer := new(pluginv1.AnalyzeResponse)
		_, err := plugin.Call(t.Context(), files{"app/buf.yaml": "version: v2\nmodules: [{path: .}]\n", "app/" + name: template}, "Analyze", request, answer)
		return answer, err
	}
	answer, err := analyze("buf.gen.sdk.yaml")
	if err != nil {
		t.Fatal(err)
	}
	project := answer.GetAnalyses()[0].GetProjects()[0]
	if got := project.GetActions()[2].GetName(); got != "generate/sdk" {
		t.Fatalf("buf.gen.sdk.yaml is generated by %s", got)
	}
	if got := project.GetGeneratedSources()[0]; got.GetDestination() != "sdk/go/api" || got.GetOutput() != ".gen-sdk/sdk/go/api/" || got.GetDirectory() != "" {
		t.Fatalf("buf.gen.sdk.yaml contributes %v", got)
	}
	for _, name := range []string{"buf.gen.Sdk.yaml", "buf.gen.a.b.yaml", "buf.gen..yaml", "buf.gen.x_y.yaml"} {
		answer, err := analyze(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		actions := answer.GetAnalyses()[0].GetProjects()[0].GetActions()
		refused := actions[len(actions)-1]
		if refused.GetRefusal() == nil || refused.GetChanges().GetConfiguration() != "app/"+name || !strings.HasPrefix(refused.GetName(), "generate/t-") {
			t.Errorf("%s is generated by %v", name, refused)
		}
	}
}
