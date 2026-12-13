package pluginhost_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// A plugin plans a project from what its evaluation left, given whole in
// its request (sdk/plugin/examples/evaluating.rs): what the evaluation
// wrote, of many lines, is read whole, and the Plan is held to the
// contract. The plugin reads nothing of it through the host.
func TestAPluginPlansFromWhatItsEvaluationLeftInItsRequest(t *testing.T) {
	t.Parallel()
	plugin := conformance.SDKExample(t, "evaluating")
	lines := 1 << 16
	left := []byte("lines\n" + string(bytes.Repeat([]byte("a line of what MSBuild said\n"), lines)))
	sum := sha256.Sum256(left)
	request := &pluginv1.PlanRequest{
		Context:     &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT},
		Root:        "app",
		Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: hex.EncodeToString(sum[:]), Size: uint64(len(left)), Content: left}},
	}
	answer := &pluginv1.PlanResponse{}
	reads, err := plugin.Call(t.Context(), files{}, "Plan", request, answer)
	if err != nil {
		t.Fatalf("planned: %v", err)
	}
	if len(reads) != 0 {
		t.Errorf("the plugin read %v through the host: what the evaluation left is in its request", reads)
	}
	if len(answer.GetActions()) != 1 || !slices.Contains(answer.GetActions()[0].GetCommand().GetArguments(), fmt.Sprint(lines+1)) {
		t.Fatalf("the Plan is %v, want a compile told the %d lines it read", answer.GetActions(), lines+1)
	}
	analyzed := &pluginv1.Project{Root: "app", Kind: "evaluating-project", Name: "app", Manifest: "app/evaluating.txt"}
	if _, err := pluginhost.CheckPlan("evaluating", analyzed, answer); err != nil {
		t.Errorf("the Plan is not held to the contract: %v", err)
	}
	// A plugin that declares no evaluation serves no Plan, for its own
	// reason.
	if _, err := conformance.SDKExample(t, "make").Call(t.Context(), files{}, "Plan", request, &pluginv1.PlanResponse{}); !errors.Is(err, pluginhost.ErrUnsupported) {
		t.Errorf("a plugin with no evaluation asked to plan: %v, want it unserved", err)
	}
}

// planOf is a Plan of one compile that says interface of its project's.
func planOf(planned *pluginv1.PlannedInterface) *pluginv1.PlanResponse {
	return &pluginv1.PlanResponse{
		Actions:          []*pluginv1.Action{{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"cat", "a.txt"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("a.txt")}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}},
		PlannedInterface: planned,
	}
}

// analyzedRequiring is a project Analyze found, requiring lib and
// providing itself.
func analyzedRequiring() *pluginv1.Project {
	return &pluginv1.Project{
		Root: "app", Kind: "evaluating-project", Name: "app", Manifest: "app/evaluating.txt",
		Requires: []*pluginv1.Requirement{{Coordinate: &pluginv1.Coordinate{Ecosystem: "evaluating", Name: "lib"}, Origin: &pluginv1.Origin{Path: "app/evaluating.txt", Line: 1}}},
		Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "evaluating", Name: "app"}}},
	}
}

// A Plan that keeps its project's interface keeps what Analyze said the
// project requires and provides, as Analyze said it, beside the actions
// it declares. The control: one that replaces it with nothing requires
// and provides nothing.
func TestAPlanThatKeepsItsInterfaceKeepsWhatAnalyzeRequired(t *testing.T) {
	t.Parallel()
	kept, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}}))
	if err != nil {
		t.Fatalf("a Plan that keeps its interface was refused: %v", err)
	}
	if len(kept.GetRequires()) != 1 || kept.GetRequires()[0].GetCoordinate().GetName() != "lib" || len(kept.GetProvides()) != 1 || len(kept.GetActions()) != 1 {
		t.Errorf("a Plan that keeps its interface requires %v and provides %v with %d actions, want Analyze's and its compile", kept.GetRequires(), kept.GetProvides(), len(kept.GetActions()))
	}
	replaced, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Replace{Replace: &pluginv1.ProjectInterface{}}}))
	if err != nil {
		t.Fatalf("the control: a Plan that replaces its interface was refused: %v", err)
	}
	if len(replaced.GetRequires())+len(replaced.GetProvides()) != 0 {
		t.Errorf("the control: a Plan that replaces its interface with nothing requires %v and provides %v", replaced.GetRequires(), replaced.GetProvides())
	}
}

// A Plan that says neither that it keeps its project's interface nor
// what replaces it is refused by name: nothing it says is taken for one.
// The control is the same Plan keeping it.
func TestAPlanThatSaysNothingOfItsInterfaceIsRefused(t *testing.T) {
	t.Parallel()
	_, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), planOf(nil))
	if err == nil || !strings.Contains(err.Error(), "it says neither that it keeps what Analyze said the project provides and needs, nor what replaces it") {
		t.Errorf("a Plan that says nothing of its interface: %v, want it refused by name", err)
	}
	if _, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}})); err != nil {
		t.Errorf("the control: a Plan that keeps its interface was refused: %v", err)
	}
}

// What a test's runner reported is read by its plugin from the report
// alone: asked with no source at all, as the host asks it, the plugin
// answers, so its answer is of the report and nothing else. The control
// is the same plugin's Analyze asked with no source, which reads through
// the host and fails.
func TestAReportOfATestReadsNothingThroughTheHost(t *testing.T) {
	t.Parallel()
	plugin := conformance.SDKExample(t, "evaluating")
	report := []byte(`<testsuites><testsuite name="s"><testcase name="a"/><testcase name="b"><skipped/></testcase></testsuite></testsuites>`)
	sum := sha256.Sum256(report)
	request := &pluginv1.ReportRequest{
		Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}, Root: "app", Action: "test",
		Of: &pluginv1.ReportRequest_Test{Test: &pluginv1.TestRun{Report: &pluginv1.ToolReport{Sha256: hex.EncodeToString(sum[:]), Size: uint64(len(report)), Content: report}}},
	}
	answer := &pluginv1.ReportResponse{}
	if _, err := plugin.Call(t.Context(), nil, "Report", request, answer); err != nil {
		t.Fatalf("a test's report asked with no source: %v", err)
	}
	if err := pluginhost.CheckReport("evaluating", request, answer); err != nil || answer.GetTest().GetExecuted() != 1 || !answer.GetTest().GetComplete() {
		t.Errorf("the report of one test run and one skipped is read as %v (%v), want one executed of a complete run", answer.GetTest(), err)
	}
	analyze := &pluginv1.AnalyzeRequest{Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}, Roots: []string{"app"}}
	if _, err := plugin.Call(t.Context(), nil, "Analyze", analyze, &pluginv1.AnalyzeResponse{}); err == nil {
		t.Errorf("the control: Analyze asked with no source answered, so no source refuses nothing")
	}
}

// An evaluation a Plan declares is given its project's own directory or
// the whole repository, and reads nothing above its project: one whose
// pattern reaches above it is refused by name, as Analyze's pattern
// that does is. The control is a compile the same Plan declares reading
// the same pattern, which an action that is no evaluation may.
func TestAnEvaluationAPlanDeclaresReadsNothingAboveItsProject(t *testing.T) {
	t.Parallel()
	declaring := func(kind *pluginv1.Action) *pluginv1.PlanResponse {
		answer := planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}})
		answer.Actions = []*pluginv1.Action{kind}
		return answer
	}
	above := []*pluginv1.Input{pluginhost.SourceInput("**"), pluginhost.SourceInput("../shared/**")}
	evaluation := &pluginv1.Action{Name: "evaluate/more", Command: &pluginv1.Command{Arguments: []string{"tool", "list"}}, Inputs: above,
		Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}}}
	_, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), declaring(evaluation))
	if err == nil || !strings.Contains(err.Error(), `the evaluation evaluate/more reads "../shared/**", above its project: an evaluation is given the whole repository or its project's own directory`) {
		t.Errorf("an evaluation a Plan declares reading above its project: %v, want it refused by name", err)
	}
	compile := &pluginv1.Action{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"tool", "build"}}, Inputs: above, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}
	if _, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), declaring(compile)); err != nil {
		t.Errorf("the control: a compile a Plan declares reading above its project was refused: %v", err)
	}
}

// What publishes may be declared by a Plan, where only what an
// evaluation left says where a project is published to, and is held as
// Analyze's is: one given files its command names nowhere is refused by
// name. The control: one that names them is taken, beside the project's
// other actions.
func TestAPlanMayDeclareWhatPublishesHeldAsAnalyzesIs(t *testing.T) {
	t.Parallel()
	declaring := func(arguments ...string) *pluginv1.PlanResponse {
		answer := planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}})
		answer.Actions = []*pluginv1.Action{{Name: "publish/maven", Command: &pluginv1.Command{Arguments: arguments}, Tools: []string{"maven"},
			Files: []*pluginv1.File{{Path: "settings.xml", Content: []byte("<settings/>")}},
			Kind:  &pluginv1.Action_Publish{Publish: &pluginv1.Publish{Environment: []string{"MAVEN_PASSWORD"}}}}}
		return answer
	}
	merged, err := pluginhost.CheckPlan("evaluating", analyzedRequiring(), declaring("mvn", "-s", "{frontseat.files}/settings.xml", "deploy:deploy-file", "-Dversion={frontseat.version}"))
	if err != nil {
		t.Fatalf("a publish a Plan declares was refused: %v", err)
	}
	if !slices.ContainsFunc(merged.GetActions(), func(a *pluginv1.Action) bool { return a.GetName() == "publish/maven" && a.GetPublish() != nil }) {
		t.Errorf("a publish a Plan declares is not among the project's actions: %v", merged.GetActions())
	}
	_, err = pluginhost.CheckPlan("evaluating", analyzedRequiring(), declaring("mvn", "deploy:deploy-file"))
	if err == nil || !strings.Contains(err.Error(), "{frontseat.files}") {
		t.Errorf("a publish a Plan declares given files its command names nowhere: %v, want it refused as Analyze's is", err)
	}
}

func TestAKeptPlanAddsBuiltOutputsAndPreservesAnalyzedRequirements(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		files    []string
		sources  string
		output   string
		allowed  bool
		repeat   bool
		existing bool
	}{
		{name: "built output", output: "program", allowed: true},
		{name: "checkout file", files: []string{"main.go"}, output: "program"},
		{name: "source set", sources: "source", output: "program"},
		{name: "empty provision"},
		{name: "already analyzed", output: "program", existing: true},
		{name: "provided twice", output: "program", repeat: true},
		{name: "unknown output", output: "unbuilt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := analyzedRequiring()
			add := &pluginv1.Provision{Coordinate: &pluginv1.Coordinate{Ecosystem: "file", Name: "app/program"}, Files: test.files, Sources: test.sources}
			if test.output != "" {
				add.Artifacts = []*pluginv1.OutputRef{{Action: "compile", Output: test.output}}
			}
			if test.existing {
				add.Coordinate = project.Provides[0].Coordinate
			}
			additions := []*pluginv1.Provision{add}
			if test.repeat {
				additions = append(additions, add)
			}
			answer := planOf(&pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{Provides: additions}}})
			answer.Actions[0].Outputs = []*pluginv1.Output{{Path: "program"}}
			merged, err := pluginhost.CheckPlan("evaluating", project, answer)
			if !test.allowed {
				if err == nil {
					t.Fatal("accepted an invalid provision")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(merged.Requires, project.Requires) || !slices.Equal(merged.Provides, []*pluginv1.Provision{project.Provides[0], add}) {
				t.Fatalf("unexpected merged interface: %v", merged)
			}
		})
	}
}
