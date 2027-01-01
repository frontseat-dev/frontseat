package evaluate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/plan/plantest"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// evaluating is the plugin these specs plan with: it is asked nothing
// but what planning fakes answer, so it is its description alone.
const evaluating = "evaluating"

// planningAsked is held while a fake planning answers a Plan.
var planningAsked sync.Mutex

// planning answers each plugin's analysis with the projects of its name
// at the root it was asked about, its Plan with what plan says of the
// request, keeping each Plan request, and its Arrange with no file.
type planning struct {
	asking
	projects  map[string][]*pluginv1.Project
	plan      func(*pluginv1.PlanRequest) *pluginv1.PlanResponse
	asked     *[]*pluginv1.PlanRequest
	planReads []pluginhost.Read
}

func (p planning) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	switch method {
	case "Analyze":
		root := request.(*pluginv1.AnalyzeRequest).GetRoots()[0]
		found := slices.DeleteFunc(slices.Clone(p.projects[plugin.Description.GetName()]), func(project *pluginv1.Project) bool {
			return path.Clean(project.GetRoot()) != path.Clean(root)
		})
		response.(*pluginv1.AnalyzeResponse).Analyses = []*pluginv1.Analysis{{Root: root, Projects: found}}
	case "Arrange":
		// What a project is handed its tool is told of by nothing more.
	case "Plan":
		// Plans are asked several at once; these fakes, and what each
		// test answers by, are asked one at a time.
		planningAsked.Lock()
		defer planningAsked.Unlock()
		asked := request.(*pluginv1.PlanRequest)
		*p.asked = append(*p.asked, asked)
		answer := p.plan(asked)
		// A Plan of these fakes that says nothing of its project's
		// interface replaces it, with what it says or with none.
		replaced(answer)
		proto.Merge(response, answer)
		return false, p.planReads, nil
	default:
		return p.asking.askObserved(ctx, plugin, view, method, request, response)
	}
	return false, nil, nil
}

func (p planning) ask(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, error) {
	again, _, err := p.askObserved(ctx, plugin, view, method, request, response)
	return again, err
}

// whole is the input of the whole repository.
func whole() *pluginv1.Input {
	return &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}
}

// coordinate is the coordinate a project of these workspaces is
// required by.
func coordinate(name string) *pluginv1.Coordinate {
	return &pluginv1.Coordinate{Ecosystem: "nuget", Name: name}
}

// dotnet is a project at root as a plugin for MSBuild finds it: a fetch
// of what its lock holds, reading its project file and its lock, and an
// evaluation that asks MSBuild what the project is made of, given the
// whole repository but the project's bin and obj, and what was fetched.
// Without evaluation, it is a project as one is today. It provides its
// name, and reads the props above it for the whole workspace.
// unplannedOf is why the project at a root of the workspace could not
// be planned, and whether it is listed so.
func unplannedOf(e Evaluation, root string) (string, bool) {
	for ref, why := range e.Unplanned {
		if ref.Root == root {
			return why, true
		}
	}
	return "", false
}

func dotnet(root, name string, evaluation bool) *pluginv1.Project {
	project := &pluginv1.Project{
		Root: root, Kind: "dotnet-project", Name: name, Manifest: root + "/" + root + ".csproj",
		WorkspaceFiles: []string{"Directory.Build.props"},
		Provides:       []*pluginv1.Provision{{Coordinate: coordinate(name)}},
		Actions: []*pluginv1.Action{{
			Name:    "fetch",
			Command: &pluginv1.Command{Arguments: []string{"dotnet", "restore", "--locked-mode"}},
			Inputs:  []*pluginv1.Input{pluginhost.SourceInput("*.csproj"), pluginhost.SourceInput("packages.lock.json")},
			Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/"}},
			Tools:   []string{"dotnet"},
			Kind:    &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}},
		}},
	}
	if evaluation {
		project.Actions = append(project.Actions, &pluginv1.Action{
			Name:    "evaluate",
			Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", root + ".csproj", "-getProperty:TargetPath", "-getItem:Compile;ProjectReference;PackageReference"}},
			Inputs:  []*pluginv1.Input{whole(), pluginhosttest.OutputInput("fetch")},
			Tools:   []string{"dotnet"},
			Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/evaluation.txt")}},
		})
	}
	return project
}

// built is a project with no evaluation whose compile leaves what it
// provides, in bin/.
func built(root, name string) *pluginv1.Project {
	project := dotnet(root, name, false)
	project.Actions = append(project.Actions, &pluginv1.Action{
		Name:    "compile",
		Command: &pluginv1.Command{Arguments: []string{"dotnet", "build", "--no-restore"}},
		Inputs:  []*pluginv1.Input{pluginhost.SourceInput("**/*.cs"), pluginhosttest.OutputInput("fetch")},
		Outputs: []*pluginv1.Output{{Path: "bin/" + name + ".dll"}},
		Tools:   []string{"dotnet"},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	})
	project.Provides[0].Artifacts = []*pluginv1.OutputRef{{Action: "compile", Output: "bin/" + name + ".dll"}}
	return project
}

// compile is the action a Plan declares from what MSBuild said: given the whole repository but the project's bin and obj, what was
// fetched and more, leaving bin/.
func compile(root string, arguments []string, inputs ...*pluginv1.Input) *pluginv1.Action {
	return &pluginv1.Action{
		Name:    "compile",
		Command: &pluginv1.Command{Arguments: append([]string{"dotnet", "build", "--no-restore"}, arguments...)},
		Inputs:  append([]*pluginv1.Input{whole(), pluginhosttest.OutputInput("fetch")}, inputs...),
		Outputs: []*pluginv1.Output{{Path: "bin/"}},
		Tools:   []string{"dotnet"},
		Kind:    &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	}
}

// requires is a requirement of name as a project's lock says it.
func requires(root, name string, outside bool) *pluginv1.Requirement {
	return &pluginv1.Requirement{Coordinate: coordinate(name), Origin: &pluginv1.Origin{Path: root + "/packages.lock.json", Line: 1}, Version: "1.0.0", Outside: outside}
}

// needs is what a Plan says a project needs: the whole of it.
func needs(requirements ...*pluginv1.Requirement) []*pluginv1.Requirement {
	return requirements
}

// evaluatedOf is what an evaluation left of content, having been seen to
// read every project file of the workspace, as one that traverses its
// graph does.
func evaluatedOf(content string) Evaluated {
	sum := sha256.Sum256([]byte(content))
	var touched []string
	for file := range files {
		if strings.HasSuffix(file, ".csproj") || strings.HasSuffix(file, "pom.xml") {
			touched = append(touched, file)
		}
	}
	return Evaluated{Content: []byte(content), SHA256: hex.EncodeToString(sum[:]), Touched: touched}
}

// label is the label of an action of the project at root.
func label(root, name string) model.Label {
	return model.Label{Path: root, Plugin: evaluating, Name: name}
}

// labels are the labels of actions, in their order.
func labels(actions []plan.Action) []model.Label {
	out := make([]model.Label, len(actions))
	for i, action := range actions {
		out[i] = action.Label
	}
	return out
}

// leaving is an evaluator that leaves what each evaluation is given in
// left, keeping each round of evaluations it was asked to run.
type leaving struct {
	left   map[model.Label]Evaluated
	rounds [][]plan.Action
}

func (l *leaving) run(_ context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
	l.rounds = append(l.rounds, evaluations)
	out := map[model.Label]Evaluated{}
	for _, each := range evaluations {
		out[each.Label] = l.left[each.Label]
	}
	return out
}

// labelled are the labels of each round an evaluator ran.
func (l *leaving) labelled() [][]model.Label {
	var out [][]model.Label
	for _, round := range l.rounds {
		out = append(out, labels(round))
	}
	return out
}

// files are the files of the workspace these specs evaluate: projects,
// files above and beside them their tool reads (an Exists-guarded
// import, a wildcard include beyond the project, a file a property
// function reads), a file no tool reads, and what a developer's own
// build left, which no commit holds.
var files = map[string]string{
	"frontseat.yaml":         "plugins: {" + evaluating + ": {}}\n",
	"Directory.Build.props":  "<Project><Import Project=\"shared/Optional.props\" Condition=\"Exists('shared/Optional.props')\"/><PropertyGroup><Version>$([System.IO.File]::ReadAllText('$(MSBuildThisFileDirectory)version.json'))</Version></PropertyGroup></Project>\n",
	"version.json":           "{\"version\": \"1.4\"}\n",
	"shared/Extra.cs":        "class Extra {}\n",
	"README.md":              "# hello\n",
	"app/app.csproj":         "<Project Sdk=\"Microsoft.NET.Sdk\"><ItemGroup><Compile Include=\"../shared/*.cs\"/></ItemGroup></Project>\n",
	"app/packages.lock.json": "{}\n",
	"app/Program.cs":         "class Program {}\n",
	"app/bin/App.dll":        "stale\n",
	"app/out/stale.dll":      "stale\n",
	"lib/lib.csproj":         "<Project Sdk=\"Microsoft.NET.Sdk\"/>\n",
	"lib/Lib.cs":             "class Lib {}\n",
	"lib/bin/Lib.dll":        "stale\n",
	"extra/extra.csproj":     "<Project Sdk=\"Microsoft.NET.Sdk\"/>\n",
	"broken/broken.csproj":   "<Project\n",
	"pom.xml":                "<project><modules><module>app</module><module>lib</module></modules></project>\n",
	"app/pom.xml":            "<project/>\n",
	"lib/pom.xml":            "<project/>\n",
	"web/package.json":       "{}\n",
	"scratch/notes.txt":      "a file no project names\n",
}

// workspaceOf is the workspace of files, and more.
func workspaceOf(more map[string]string) *counted {
	all := map[string]string{}
	for at, content := range files {
		all[at] = content
	}
	for at, content := range more {
		all[at] = content
	}
	return &counted{files: all}
}

// evaluatedIn is src, whose plugins found projects, by plugin, evaluated,
// with the Plan requests it will be asked kept in asked.
func evaluatedIn(t *testing.T, src Source, plan func(*pluginv1.PlanRequest) *pluginv1.PlanResponse, projects map[string][]*pluginv1.Project) (Evaluation, planning, *[]*pluginv1.PlanRequest, error) {
	t.Helper()
	var plugins []*pluginhost.Plugin
	for name := range projects {
		plugins = append(plugins, &pluginhost.Plugin{Description: &pluginv1.DescribeResponse{Name: name, Interests: []string{"**/*.csproj", "**/pom.xml", "**/package.json"}}})
	}
	asked := &[]*pluginv1.PlanRequest{}
	fake := planning{asking: &Answers{}, projects: projects, plan: plan, asked: asked}
	out, err := evaluate(t.Context(), src, plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "", "")
	return out, fake, asked, err
}

// evaluated is the workspace of these projects of the one plugin,
// evaluated; a workspace that cannot be fails the test.
func evaluated(t *testing.T, plan func(*pluginv1.PlanRequest) *pluginv1.PlanResponse, projects ...*pluginv1.Project) (Evaluation, planning, *[]*pluginv1.PlanRequest) {
	t.Helper()
	out, fake, asked, err := evaluatedIn(t, workspaceOf(nil), plan, map[string][]*pluginv1.Project{evaluating: projects})
	if err != nil {
		t.Fatalf("the workspace was not evaluated: %v", err)
	}
	return out, fake, asked
}

// plansBuild plans out from what each evaluation left, for a build, and
// says what was evaluated.
func plansBuild(t *testing.T, fake planning, out *Evaluation, left map[model.Label]Evaluated) (*leaving, error) {
	t.Helper()
	grid := &leaving{left: left}
	return grid, planned(t.Context(), nil, nil, fake, out, grid.run)
}

// answeredAs holds what a planning answered to what says names: a
// refusal naming it, or, where it names nothing, no refusal; and whether
// it was as wanted.
func answeredAs(t *testing.T, name string, err error, says string) bool {
	t.Helper()
	switch {
	case says == "" && err != nil:
		t.Errorf("%s: refused: %v", name, err)
		return false
	case says != "" && (err == nil || !strings.Contains(err.Error(), says)):
		t.Errorf("%s: %v, want it refused naming %s", name, err, says)
		return false
	}
	return true
}

// compiles is a Plan that declares a compile of each project and says
// nothing of what it needs or provides.
func compiles(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
	return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile(asked.GetRoot(), nil)}}
}

// given is whether an action is given a file of its repository.
func given(action plan.Action, file string) bool {
	return slices.ContainsFunc(action.Sources, func(g pattern.Group) bool { return g.Accepts(file) })
}

// A project's evaluation is no step of a build: it is what runs, with
// the fetch it reads, before its project is planned; and the project is
// then planned from what it left, by the plugin's Plan, which is told
// its file's digest and size, and declares what only the tool could say.
// The control is the same project with no evaluation, planned as it is
// today: nothing is evaluated, Plan is asked nothing, and its actions
// are what Analyze said.
func TestAProjectIsPlannedFromWhatItsEvaluationLeft(t *testing.T) {
	said := `{"Items":{"Compile":[{"Identity":"Program.cs","FullPath":"/slot/build/action/root/app/Program.cs"}]}}`
	out, fake, asked := evaluated(t, compiles, dotnet("app", "App", true))
	if len(out.Evaluations) != 1 || out.Evaluations[0].Label != label("app", "evaluate") {
		t.Fatalf("the evaluations are %v, want //app:%s.evaluate alone", labels(out.Evaluations), evaluating)
	}
	if !slices.Contains(out.Evaluations[0].Needs, label("app", "fetch")) {
		t.Errorf("the evaluation needs %v, want the fetch it reads, which runs before it", out.Evaluations[0].Needs)
	}
	if slices.Contains(labels(out.Actions), label("app", "evaluate")) {
		t.Errorf("the evaluation is among the build's actions %v: it is no step of a build", labels(out.Actions))
	}
	out.Root = "/slot/build/action/root"
	out.ExecutionPlatform = "linux/arm64"
	if _, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(said)}); err != nil {
		t.Fatalf("the project was not planned from what its evaluation left: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("Plan was asked %d times, want once, of the project", len(*asked))
	}
	request := (*asked)[0]
	if request.GetRoot() != "app" || len(request.GetEvaluations()) != 1 {
		t.Fatalf("Plan was asked of %q with %d evaluations, want app with one", request.GetRoot(), len(request.GetEvaluations()))
	}
	if request.GetContext().GetExecutionPlatform() != out.ExecutionPlatform {
		t.Error("Plan lost the worker platform")
	}
	if request.GetContext().GetRoot() != out.Root {
		t.Errorf("Plan was told the root %q, want the one every action runs at, %q, so it says paths of it relative to the repository", request.GetContext().GetRoot(), out.Root)
	}
	if got := request.GetEvaluations()[0]; got.GetRoot() != "app" || got.GetAction() != "evaluate" || got.GetSha256() != evaluatedOf(said).SHA256 || got.GetSize() != uint64(len(said)) {
		t.Errorf("Plan was told %s of %q, digest %s, %d bytes; want the evaluation of app by the sha256 and size of what it left", got.GetAction(), got.GetRoot(), got.GetSha256(), got.GetSize())
	}
	at := slices.Index(labels(out.Actions), label("app", "compile"))
	if at < 0 {
		t.Fatalf("the actions are %v, want the compile Plan declared among them", labels(out.Actions))
	}
	if !slices.Contains(out.Actions[at].Needs, label("app", "fetch")) {
		t.Errorf("the compile Plan declared needs %v, want the fetch it reads", out.Actions[at].Needs)
	}

	// The control: no evaluation, no Plan, and the actions Analyze said.
	plain, fake, asked := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
		t.Error("the control: Plan was asked of a project with no evaluation")
		return &pluginv1.PlanResponse{}
	}, dotnet("app", "App", false))
	before := labels(plain.Actions)
	none, err := plansBuild(t, fake, &plain, nil)
	if err != nil {
		t.Fatalf("the control: a project with no evaluation was not planned: %v", err)
	}
	if len(plain.Evaluations) != 0 || len(none.rounds) != 0 || len(*asked) != 0 || !slices.Equal(labels(plain.Actions), before) {
		t.Errorf("the control: evaluations %v, evaluated %v, Plan asked %d times, actions %v from %v", labels(plain.Evaluations), none.labelled(), len(*asked), labels(plain.Actions), before)
	}
}

// An evaluation is given the whole repository, with its content: what an
// Exists-guarded import above the project names, what a wildcard include
// beyond it selects, a file whose content a property function reads, and
// every other file, one no project names and a build's leftover no
// action declares among them, as every other action sees the
// repository; it is kept by what it reads of them. Left out is what an
// action leaves. The fetch it reads reads its
// lock and what restoring reads. The control is a compile, given what it
// names alone.
func TestAnEvaluationIsGivenTheWholeRepositoryAndItsFetchTheLock(t *testing.T) {
	out, _, _ := evaluated(t, compiles, dotnet("app", "App", true), built("lib", "Lib"))
	if len(out.Evaluations) != 1 {
		t.Fatalf("the evaluations are %v, want the app's", labels(out.Evaluations))
	}
	for _, file := range []string{"Directory.Build.props", "version.json", "shared/Extra.cs", "README.md", "app/app.csproj", "app/Program.cs", "lib/Lib.cs", "scratch/notes.txt", "app/bin/App.dll"} {
		if !given(out.Evaluations[0], file) {
			t.Errorf("the evaluation is not given %s, a file of its repository", file)
		}
	}
	for _, file := range []string{"lib/bin/Lib.dll"} {
		if given(out.Evaluations[0], file) {
			t.Errorf("the evaluation is given %s from the checkout, where a build left it", file)
		}
	}
	fetch := slices.IndexFunc(out.Actions, func(a plan.Action) bool { return a.Label == label("app", "fetch") })
	for file, want := range map[string]bool{"app/app.csproj": true, "app/packages.lock.json": true, "shared/Extra.cs": false, "README.md": false, "app/Program.cs": false} {
		if given(out.Actions[fetch], file) != want {
			t.Errorf("the fetch is given %s: %v, want %v: a fetch reads its lock and what restoring reads", file, !want, want)
		}
	}
	compiled := slices.IndexFunc(out.Actions, func(a plan.Action) bool { return a.Label == label("lib", "compile") })
	if given(out.Actions[compiled], "shared/Extra.cs") || given(out.Actions[compiled], "README.md") {
		t.Errorf("the control: lib's compile is given the whole repository: %v", out.Actions[compiled].Sources)
	}
}

// What Plan is asked is what the evaluations left, by their digests, and
// nothing else that changes: an evaluation run again that left the same
// file makes the same request, which the daemon keeps an answer by, so
// the project is not planned again; another file is another request.
func TestAPlanIsAskedByWhatItsEvaluationsLeft(t *testing.T) {
	asks := func(content string) []byte {
		t.Helper()
		out, fake, asked := evaluated(t, compiles, dotnet("app", "App", true))
		if _, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(content)}); err != nil {
			t.Fatalf("not planned: %v", err)
		}
		if len(*asked) != 1 {
			t.Fatalf("Plan was asked %d times, want once", len(*asked))
		}
		request, err := proto.MarshalOptions{Deterministic: true}.Marshal((*asked)[0])
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	first, again, other := asks(`{"a":1}`), asks(`{"a":1}`), asks(`{"a":2}`)
	if !bytes.Equal(first, again) {
		t.Error("an evaluation that left the same file made two Plan requests: its answer would not be kept")
	}
	if bytes.Equal(first, other) {
		t.Error("the control: an evaluation that left another file made the same Plan request")
	}
}

// Plan adds to the project Analyze found, and finds nothing new: there
// is no field of its answer for a project or an entity, and an action of
// a name the project has and an
// absolute path where a path is read or left, as one of the root an
// evaluation left, are refused by name. The control is an observed
// compile told MSBuild's switches, which begin with a slash, and the
// root it runs at in an argument and a value, that needs a sibling and
// the world.
func TestAPlanAddsToItsProjectAndReadsNoAbsolutePath(t *testing.T) {
	shared := &pluginv1.Action{Name: "fetch/newtonsoft.json@13.0.3", Command: &pluginv1.Command{Arguments: []string{"true"}}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/newtonsoft.json/"}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}
	leaves := func(at string) *pluginv1.Action {
		a := compile("app", nil)
		a.Outputs = []*pluginv1.Output{{Path: at}}
		return a
	}
	control := compile("app", []string{"/p:Configuration=Release", "-p:BaseIntermediateOutputPath=/slot/build/action/root/app/obj/"})
	control.Command.Environment = map[string]string{"DOTNET_CLI_HOME": "/slot/build/action/root/.dotnet"}
	for name, c := range map[string]struct {
		answer *pluginv1.PlanResponse
		says   string
	}{
		"an action the project has":    {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{dotnet("app", "App", true).GetActions()[0]}}, "fetch"},
		"a shared fetch":               {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, pluginhosttest.OutputInput(shared.Name)), shared}}, ""},
		"an input of the worker's":     {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, pluginhost.SourceInput("/worker/build/1a2b/root/app/**"))}}, "/worker/build/1a2b/root/app/**"},
		"an input of the root":         {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, pluginhost.SourceInput("/slot/build/action/root/app/**"))}}, "/slot/build/action/root/app/**"},
		"what it leaves, the worker's": {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{leaves("/worker/build/1a2b/root/app/bin/")}}, "/worker/build/1a2b/root/app/bin/"},
		"the control": {&pluginv1.PlanResponse{
			Actions:          []*pluginv1.Action{control},
			PlannedInterface: replacing(needs(requires("app", "Lib", false), requires("app", "Newtonsoft.Json", false))),
		}, ""},
	} {
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse { return c.answer }, dotnet("app", "App", true), built("lib", "Lib"))
		projects := len(out.Projects)
		_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")})
		if answeredAs(t, name, err, c.says) && len(out.Projects) != projects {
			t.Errorf("%s: the workspace has %d projects after Plan, and had %d", name, len(out.Projects), projects)
		}
	}
}

// waitsFor is whether the app's compile, as planned, waits for an action
// and is handed what it left.
func waitsFor(t *testing.T, out Evaluation, action model.Label) bool {
	t.Helper()
	at := slices.Index(labels(out.Actions), label("app", "compile"))
	if at < 0 {
		t.Fatalf("the actions are %v, want the app's compile", labels(out.Actions))
	}
	return slices.Contains(out.Actions[at].Needs, action)
}

// plannedNeeding is the workspace of projects, the app's Plan declaring
// a compile handed all it needs and saying it needs planned, planned for
// a build.
func plannedNeeding(t *testing.T, planned []*pluginv1.Requirement, projects ...*pluginv1.Project) (Evaluation, error) {
	t.Helper()
	all := &pluginv1.Input{Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_All{All: &pluginv1.AllRequirements{}}, Into: ".deps/{name}"}}}
	out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, all)}, PlannedInterface: replacing(planned)}
	}, projects...)
	_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")})
	return out, err
}

// What a project needs is what its tool resolved, where its Plan says
// it, and the whole of it: where Analyze would have the app built
// against its sibling and the tool resolved that coordinate from
// outside, as a Maven BOM that pins a released version does, the build
// follows the tool; and where the Plan says the app needs nothing, or
// says nothing of what it needs, it needs nothing: Analyze's word is not
// taken. The control is a Plan that says the app needs the sibling where
// Analyze said nothing.
func TestABuildFollowsWhatAProjectsPlanSaysItNeeds(t *testing.T) {
	for name, c := range map[string]struct {
		analyzed []*pluginv1.Requirement
		planned  []*pluginv1.Requirement
		waits    bool
	}{
		"resolved from outside":       {[]*pluginv1.Requirement{requires("app", "Lib", false)}, needs(requires("app", "Lib", true)), false},
		"the Plan says it needs none": {[]*pluginv1.Requirement{requires("app", "Lib", false)}, needs(), false},
		"the Plan says nothing of it": {[]*pluginv1.Requirement{requires("app", "Lib", false)}, nil, false},
		"the control: a sibling":      {nil, needs(requires("app", "Lib", false)), true},
	} {
		app := dotnet("app", "App", true)
		app.Requires = c.analyzed
		out, err := plannedNeeding(t, c.planned, app, built("lib", "Lib"))
		if err != nil {
			t.Errorf("%s: not planned: %v", name, err)
			continue
		}
		if waits := waitsFor(t, out, label("lib", "compile")); waits != c.waits {
			t.Errorf("%s: the app's compile waits for the sibling: %v, want %v", name, waits, c.waits)
		}
	}
}

// What a Plan says a project needs is the whole of what the tool
// resolved, through other projects too, and the project is handed that
// and nothing else: the host follows no other project's requirements
// for it. Where the app needs the lib, and the lib, as Analyze found it,
// needs extra, which the tool did not resolve for the app (excluded, or
// mediated away), the app does not wait for extra. The control is the
// app's Plan naming extra too, needed through the lib, which it waits
// for.
func TestAPlanSaysTheWholeOfWhatItsProjectIsHanded(t *testing.T) {
	throughLib := requires("app", "Extra", false)
	for name, c := range map[string]struct {
		planned []*pluginv1.Requirement
		waits   bool
	}{
		"what the tool resolved, without extra": {needs(requires("app", "Lib", false)), false},
		"the control: extra, through the lib":   {needs(requires("app", "Lib", false), throughLib), true},
	} {
		lib := built("lib", "Lib")
		lib.Requires = []*pluginv1.Requirement{requires("lib", "Extra", false)}
		out, err := plannedNeeding(t, c.planned, dotnet("app", "App", true), lib, built("extra", "Extra"))
		if err != nil {
			t.Errorf("%s: not planned: %v", name, err)
			continue
		}
		if !waitsFor(t, out, label("lib", "compile")) {
			t.Errorf("%s: the app's compile does not wait for the lib it needs", name)
		}
		if waits := waitsFor(t, out, label("extra", "compile")); waits != c.waits {
			t.Errorf("%s: the app's compile waits for extra: %v, want %v", name, waits, c.waits)
		}
	}
}

// What a project provides is what its Plan says, the whole of it: a
// Maven module whose coordinate its parent gives is required by that
// coordinate, which Analyze could not read, and what Analyze said of it
// is not taken, where its Plan says it provides nothing too. Every
// project with an evaluation is evaluated, at once. The control is the
// app needing the coordinate Analyze said, which the lib's Plan does not
// provide: it comes from outside, and nothing waits.
func TestWhatAProjectProvidesIsWhatItsPlanSays(t *testing.T) {
	for name, c := range map[string]struct {
		needs    string
		provides bool
		waits    bool
	}{
		"what the tool says it provides":    {"Lib.Real", true, true},
		"a Plan that says it provides none": {"Lib", false, false},
		"the control: what Analyze said":    {"Lib", true, false},
	} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			if asked.GetRoot() == "lib" {
				answer := &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("lib", nil)}}
				if c.provides {
					replaced(answer).Provides = []*pluginv1.Provision{{Coordinate: coordinate("Lib.Real"), Artifacts: []*pluginv1.OutputRef{{Action: "compile", Output: "bin/"}}}}
				}
				return answer
			}
			return &pluginv1.PlanResponse{
				Actions:          []*pluginv1.Action{compile("app", nil, pluginhost.DependencyInput(coordinate(c.needs), ".deps/{name}"))},
				PlannedInterface: replacing(needs(requires("app", c.needs, false))),
			}
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true))
		grid, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")})
		if err != nil {
			t.Errorf("%s: not planned: %v", name, err)
			continue
		}
		if want := [][]model.Label{{label("app", "evaluate"), label("lib", "evaluate")}}; !slices.EqualFunc(grid.labelled(), want, slices.Equal) {
			t.Errorf("%s: evaluated %v, want %v", name, grid.labelled(), want)
		}
		if waits := waitsFor(t, out, label("lib", "compile")); waits != c.waits {
			t.Errorf("%s: the app's compile waits for the lib's: %v, want %v", name, waits, c.waits)
		}
	}
}

// One evaluation may cover several projects the plugin found, as a Maven
// reactor's root evaluates its modules at once: it is run once, and
// leaves a file for each, and
// each covered project's Plan is told its own file alone, so a change
// to one module re-plans that module. A project it says it covers that
// the plugin did not find is refused by name.
func TestOneEvaluationCoversTheProjectsOfAReactor(t *testing.T) {
	reactor := func(covers ...string) []*pluginv1.Project {
		coverage := make([]*pluginv1.Coverage, 0, len(covers))
		var outputs []*pluginv1.Output
		for _, root := range covers {
			coverage = append(coverage, &pluginv1.Coverage{Root: root, Output: "target/" + root + ".json"})
			outputs = append(outputs, &pluginv1.Output{Path: "target/" + root + ".json"})
		}
		root := &pluginv1.Project{Root: "", Kind: "maven-reactor", Name: "reactor", Manifest: "pom.xml", Actions: []*pluginv1.Action{
			{Name: "fetch", Command: &pluginv1.Command{Arguments: []string{"mvn", "dependency:go-offline"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("**/pom.xml")}, Outputs: []*pluginv1.Output{{Path: "~/.m2/repository/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "evaluate", Command: &pluginv1.Command{Arguments: []string{"mvn", "-o", "io.mojo:graph"}}, Inputs: []*pluginv1.Input{whole(), pluginhosttest.OutputInput("fetch")}, Outputs: outputs, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("target/evaluation.json"), Covers: coverage}}},
		}}
		module := func(dir, name string) *pluginv1.Project {
			return &pluginv1.Project{Root: dir, Kind: "maven-module", Name: name, Manifest: dir + "/pom.xml", Provides: []*pluginv1.Provision{{Coordinate: coordinate(name)}}}
		}
		return []*pluginv1.Project{root, module("app", "App"), module("lib", "Lib")}
	}
	evaluation := model.Label{Path: "", Plugin: evaluating, Name: "evaluate"}
	out, fake, asked := evaluated(t, func(request *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		answer := compiles(request)
		// A module has no fetch of its own: the reactor's root fetches.
		answer.Actions[0].Inputs = answer.Actions[0].Inputs[:1]
		if request.GetRoot() == "app" {
			replaced(answer).Requires = needs(requires("app", "Lib", false))
		}
		return answer
	}, reactor("app", "lib")...)
	left := evaluatedOf(`{"reactor":{}}`)
	left.Shards = map[string]Evaluated{"app": evaluatedOf(`{"app":{}}`), "lib": evaluatedOf(`{"lib":{}}`)}
	grid, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{evaluation: left})
	if err != nil {
		t.Fatalf("the reactor was not planned: %v", err)
	}
	if want := [][]model.Label{{evaluation}}; !slices.EqualFunc(grid.labelled(), want, slices.Equal) {
		t.Errorf("evaluated %v, want the reactor's evaluation once", grid.labelled())
	}
	shards := map[string]string{}
	for _, request := range *asked {
		if len(request.GetEvaluations()) != 1 || request.GetEvaluations()[0].GetRoot() != "" {
			t.Errorf("the Plan of %q was told %v, want the reactor's evaluation alone", request.GetRoot(), request.GetEvaluations())
			continue
		}
		shards[request.GetRoot()] = request.GetEvaluations()[0].GetSha256()
	}
	if shards[""] != left.SHA256 || shards["app"] != left.Shards["app"].SHA256 || shards["lib"] != left.Shards["lib"].SHA256 || len(shards) != 3 {
		t.Errorf("the Plans were told %v, want the reactor, app and lib each its own file", shards)
	}

	_, _, _, err = evaluatedIn(t, workspaceOf(nil), compiles, map[string][]*pluginv1.Project{evaluating: reactor("app", "nowhere")})
	if err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("an evaluation that covers a project the plugin did not find: %v, want it refused naming it", err)
	}
}

// The evaluations that cover a project are given to its Plan sorted by
// their labels, whichever project declared each: a reactor's at the
// repository's root, which covers the app, comes before the app's own.
// The control is the reactor's Plan, given its own alone.
func TestAPlanIsGivenWhatCoversItsProjectByLabel(t *testing.T) {
	asked := plansAReactor(t, "", nil)
	given := map[string][]string{}
	for _, request := range asked {
		for _, each := range request.GetEvaluations() {
			given[request.GetRoot()] = append(given[request.GetRoot()], each.GetRoot())
		}
	}
	if want := []string{"", "app"}; !slices.Equal(given["app"], want) {
		t.Errorf("the app's Plan was given the evaluations of %q, want %q, by their labels", given["app"], want)
	}
	if want := []string{""}; !slices.Equal(given[""], want) {
		t.Errorf("the control: the reactor's Plan was given the evaluations of %q, want %q", given[""], want)
	}
}

func further(name, command string, covers ...*pluginv1.Coverage) *pluginv1.Action {
	var outputs []*pluginv1.Output
	for _, cover := range covers {
		outputs = append(outputs, &pluginv1.Output{Path: cover.GetOutput()})
	}
	return &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", command}}, Inputs: []*pluginv1.Input{whole()}, Outputs: outputs, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/tests.txt"), Covers: covers}}}
}

func TestFollowUpEvaluationOnlyRunsForSelectedConsumers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
		only   []string
		kind   projectionKind
		want   int
	}{
		{"query", "", nil, projectFacts, 1},
		{"inspect", "", nil, projectPlanned, 1},
		{"diagnose", "", nil, projectDiagnosis, 1},
		{"generate without producers", "compile", nil, projectGenerating, 1},
		{"direct", "compile", nil, projectPlan, 2},
		{"prerequisite", "package", nil, projectPlan, 2},
		{"unrelated", "format", nil, projectPlan, 1},
		{"build", "", nil, projectUntested, 2},
		{"only", "", []string{"format"}, projectUntested, 1},
		{"filter", "", nil, projectPlan, 1},
	} {
		out, fake, asked := evaluated(t, func(req *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			resolve := further("evaluate/resolve", "-resolve")
			resolve.GetEvaluate().WhenSelected = []string{"compile"}
			resolve.Inputs = append(resolve.Inputs, pluginhosttest.OutputInput("fetch"))
			format := compile("app", nil)
			format.Name, format.Inputs, format.Outputs = "format", []*pluginv1.Input{whole()}, nil
			pack := compile("app", nil, pluginhosttest.OutputInput("compile"))
			pack.Name, pack.Outputs = "package", nil
			build := compile("app", nil)
			if len(req.GetEvaluations()) == 2 {
				build.Command.Arguments = append(build.Command.Arguments, string(req.GetEvaluations()[1].GetContent()))
			}
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{build, format, pack, resolve}}
		}, dotnet("app", "App", true))
		grid := &leaving{left: map[model.Label]Evaluated{
			label("app", "evaluate"): evaluatedOf("base"), label("app", "evaluate/resolve"): evaluatedOf("resolved"),
		}}
		p := newPlanner(workspaceOf(nil), nil, fake, &out, grid.run)
		p.mode.kind, p.only = tc.kind, tc.only
		if tc.target != "" {
			p.targets = []string{"//app:evaluating." + tc.target}
			p.demand = requestedProjects(&out, p.targets)
		}
		if tc.name == "filter" {
			p.mode.filter = func(needed, asked []plan.Action) ([]plan.Action, error) {
				for _, action := range asked {
					if action.Label.Name == "format" {
						return plan.With(needed, []plan.Action{action})
					}
				}
				return nil, errors.New("missing format action")
			}
		}
		if err := p.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(grid.rounds) != tc.want || len(*asked) != tc.want || len((*asked)[tc.want-1].GetEvaluations()) != tc.want {
			t.Errorf("%s: rounds %v, plan requests %v", tc.name, grid.labelled(), *asked)
		}
		got := slices.ContainsFunc(out.Actions, func(a plan.Action) bool {
			return a.Label == label("app", "compile") && slices.Contains(a.Declared.GetCommand().GetArguments(), "resolved")
		})
		if got != (tc.want == 2) {
			t.Errorf("%s: compile resolved = %t", tc.name, got)
		}
	}
}

func TestEarlierPlanningReadsDetermineTheEvaluationRounds(t *testing.T) {
	ctx := t.Context()
	out, fake, asked := evaluated(t, nil, dotnet("app", "App", true))
	fake.plan = func(r *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		if len(*asked) == 1 {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("evaluate/tests", "-getItem:Test")}}
		}
		return compiles(r)
	}
	rounds := 0
	reads, err := plannedReads(ctx, nil, nil, &fake, &out, func(_ context.Context, roots []plan.Action) map[model.Label]Evaluated {
		rounds++
		fake.planReads = nil
		if rounds == 1 {
			fake.planReads = []pluginhost.Read{{Import: "read", Argument: "app/flag", Found: true, Digest: "enabled"}}
		}
		return map[model.Label]Evaluated{roots[0].Label: evaluatedOf(roots[0].Label.Name)}
	}, nil)
	if err != nil || rounds != 2 || len(*asked) != 2 {
		t.Fatalf("rounds %d, requests %d, err %v", rounds, len(*asked), err)
	}
	g, err := new(pluginSession).plan(ctx, targetRoot, reads, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := planFiles{hashes: map[string]string{"/app/flag": "enabled"}, reads: map[string]int{}}
	check := func(want bool) {
		t.Helper()
		ok, err := g.validate(ctx, src, plan.Changes{"": {"app/flag"}}, false, nil, nil)
		if err != nil || ok != want {
			t.Fatalf("retained %t, want %t, error %v", ok, want, err)
		}
	}
	check(true)
	src.hashes["/app/flag"] = "disabled"
	check(false)
	check(false)
	src.hashes["/app/flag"] = "enabled"
	check(true)
}

// A Plan may declare further evaluations, of its project or of projects
// the evaluation that led to it covers: each runs, and Plan is asked
// again with what it left, round after round until a round runs no
// evaluation that has not run as it is declared now, so a Plan that
// declares the same one again ends the rounds. Evaluations run in at
// most EvaluationRounds (4) rounds: a Plan that declares a new one each
// round, or the same one otherwise each round, is refused by name at the
// fifth, which runs nothing. One that covers a project the first does
// not is refused by name. The controls are a Plan that declares one
// further evaluation and then plans, and one that declares a new one in
// each of three rounds, which run in four.
func TestAPlanMayDeclareFurtherEvaluationsForFourRounds(t *testing.T) {
	// declaring declares a new further evaluation in each round to the
	// last of them, and then plans.
	declaring := func(last int) func(round int) *pluginv1.PlanResponse {
		return func(round int) *pluginv1.PlanResponse {
			if round > last {
				return compiles(&pluginv1.PlanRequest{Root: "app"})
			}
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further(fmt.Sprintf("evaluate/tests-%d", round), "-getItem:Test")}}
		}
	}
	for name, c := range map[string]struct {
		plan   func(round int) *pluginv1.PlanResponse
		rounds int
		fails  string
	}{
		"the control: one further evaluation": {declaring(1), 2, ""},
		"the control: four rounds":            {declaring(3), 4, ""},
		"the same one declared again": {func(int) *pluginv1.PlanResponse {
			answer := compiles(&pluginv1.PlanRequest{Root: "app"})
			answer.Actions = append(answer.Actions, further("evaluate/tests", "-getItem:Test"))
			return answer
		}, 2, ""},
		"a new one in a fifth round": {declaring(4), 4, "evaluate/tests-4"},
		"one declared otherwise each round": {func(round int) *pluginv1.PlanResponse {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("evaluate/tests", "-getItem:Test"+strings.Repeat(";Test", round))}}
		}, 4, "evaluate/tests"},
		"one that covers what the first does not": {func(int) *pluginv1.PlanResponse {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("evaluate/tests", "-getItem:Test", &pluginv1.Coverage{Root: "lib", Output: "lib.json"})}}
		}, 1, "lib"},
	} {
		round := 0
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
			round++
			return c.plan(round)
		}, dotnet("app", "App", true), dotnet("lib", "Lib", false))
		// Each evaluation leaves what its command says, so one declared
		// otherwise leaves another file.
		var rounds [][]model.Label
		err := planned(t.Context(), nil, nil, fake, &out, func(_ context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
			rounds = append(rounds, labels(evaluations))
			left := map[model.Label]Evaluated{}
			for _, each := range evaluations {
				left[each.Label] = evaluatedOf(strings.Join(each.Declared.GetCommand().GetArguments(), " "))
			}
			return left
		})
		switch {
		case len(rounds) != c.rounds:
			t.Errorf("%s: evaluated %v, want %d rounds", name, rounds, c.rounds)
		case c.fails == "" && (err != nil || !slices.Contains(labels(out.Actions), label("app", "compile"))):
			t.Errorf("%s: %v, actions %v; want the compile", name, err, labels(out.Actions))
		case c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails) || !strings.Contains(err.Error(), "app")):
			t.Errorf("%s: %v, want it refused naming %s and its project", name, err, c.fails)
		}
	}
}

func TestTargetedPlanningResolvesCatalogInputsForReachedTests(t *testing.T) {
	for _, name := range []string{"compile", "test"} {
		src := workspaceOf(map[string]string{
			"frontseat.yaml":        "plugins: {evaluating: {}, backstage: {}}\n",
			"app/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: app}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    test:\n      inputs: ['//lib:evaluating.compile']\n",
		})
		plugins := []*pluginhost.Plugin{loadedPlugin(t, "backstage"), {Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}}}}
		fake := planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true), dotnet("lib", "Lib", true)}}, asked: &[]*pluginv1.PlanRequest{}, plan: func(req *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compiles(req)
			if req.GetRoot() == "app" {
				test := compile("app", nil)
				test.Name = "test"
				test.Outputs = nil
				test.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
				answer.Actions = append(answer.Actions, test)
			}
			return answer
		}}
		out, err := evaluate(t.Context(), src, plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "", "")
		if err != nil {
			t.Fatal(err)
		}
		grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")}}
		p := newPlanner(src, plugins, fake, &out, grid.run)
		targets := []string{"//app:evaluating." + name}
		p.targets = targets
		p.demand = requestedProjects(&out, targets)
		if err := p.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := labels(plantest.With(t, out.Actions, plan.Reached(out.Actions, out.Entities, targets)))
		if slices.Contains(got, label("lib", "compile")) != (name == "test") || len(grid.rounds) != map[string]int{"test": 2, "compile": 1}[name] {
			t.Fatalf("%s needs %v, evaluated %v", name, got, grid.labelled())
		}
	}
}

func TestTargetedPlanningWaitsForExternalResolution(t *testing.T) {
	for _, outside := range []bool{true, false} {
		app := dotnet("app", "App", true)
		app.Requires = needs(requires("app", "Dependency", false))
		out, fake, _ := evaluated(t, func(request *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compiles(request)
			if request.GetRoot() == "app" {
				if len(request.GetEvaluations()) == 1 {
					more := &pluginv1.Action{Name: "evaluate/details", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild"}}, Inputs: []*pluginv1.Input{whole()}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/details.txt")}}}
					return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{more}, PlannedInterface: replacing(needs(requires("app", "Dependency", false)))}
				}
				replaced(answer).Requires = needs(requires("app", "Dependency", outside))
			}
			return answer
		}, app, dotnet("lib", "Lib", true))
		var ran []string
		p := newPlanner(nil, nil, fake, &out, func(_ context.Context, actions []plan.Action) map[model.Label]Evaluated {
			left := map[model.Label]Evaluated{}
			for _, a := range actions {
				ran = append(ran, a.ProjectRoot)
				left[a.Label] = evaluatedOf("{}")
			}
			return left
		})
		p.demand = requestedProjects(&out, []string{"app/"})
		if err := p.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := []string{"app", "app"}
		if !outside {
			want = append(want, "lib")
		}
		if !slices.Equal(ran, want) {
			t.Errorf("outside=%v ran %v, want %v", outside, ran, want)
		}
	}
}

func TestTargetedPlanningRechecksDroppedProviders(t *testing.T) {
	app := dotnet("app", "App", true)
	app.Requires = needs(requires("app", "Lib", false))
	out, fake, _ := evaluated(t, func(req *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		answer := compiles(req)
		switch req.GetRoot() {
		case "app":
			replaced(answer).Requires = app.Requires
		case "extra":
			replaced(answer).Provides = dotnet("extra", "Lib", true).Provides
		}
		return answer
	}, app, dotnet("lib", "Lib", true), dotnet("extra", "Extra", true))
	grid := &leaving{left: map[model.Label]Evaluated{}}
	for _, root := range []string{"app", "lib", "extra"} {
		grid.left[label(root, "evaluate")] = evaluatedOf("{}")
	}
	fake.planReads = []pluginhost.Read{{Import: "read", Argument: "extra/extra.csproj", Found: true}}
	p := newPlanner(nil, nil, fake, &out, grid.run)
	p.demand = requestedProjects(&out, []string{"app/"})
	if err := p.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if provider, ok := out.Graph.ProvidedBy("", model.Coordinate{Ecosystem: coordinate("Lib").GetEcosystem(), Name: "Lib"}); !ok || provider.Path() != "extra" {
		t.Fatalf("provider %v, rounds %v", provider, grid.labelled())
	}
}

func TestDeferredProviderHasAllItsEvaluationRounds(t *testing.T) {
	calls := 0
	out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		if asked.GetRoot() == "app" {
			answer := compiles(asked)
			replaced(answer).Requires = needs(requires("app", "Lib", false))
			return answer
		}
		calls++
		if calls == EvaluationRounds {
			return compiles(asked)
		}
		a := &pluginv1.Action{Name: fmt.Sprintf("evaluate/tests-%d", calls), Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild"}}, Inputs: []*pluginv1.Input{whole()}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/tests.txt")}}}
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{a}}
	}, dotnet("app", "App", true), dotnet("lib", "Lib", true))
	p := newPlanner(nil, nil, fake, &out, func(_ context.Context, actions []plan.Action) map[model.Label]Evaluated {
		left := map[model.Label]Evaluated{}
		for _, a := range actions {
			left[a.Label] = evaluatedOf("{}")
		}
		return left
	})
	p.demand = requestedProjects(&out, []string{"app/"})
	if len(p.demand) != 1 {
		t.Fatalf("initial scope %v", p.demand)
	}
	if err := p.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls != EvaluationRounds {
		t.Fatalf("lib planned %d times", calls)
	}
}

// What a project's fetch reads only its tool can say, so a Plan declares
// it from the restore graph its evaluation said, with a further
// evaluation that reads what it fetched: the fetch reads the lock and
// the project files restoring reads, and runs before that evaluation.
// The control is the first round, whose evaluation needs only the fetch
// Analyze declared.
func TestAPlanDeclaresTheFetchOfWhatItsProjectRestores(t *testing.T) {
	packages := &pluginv1.Action{Name: "fetch/packages", Command: &pluginv1.Command{Arguments: []string{"dotnet", "restore", "--locked-mode"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("app.csproj"), pluginhost.SourceInput("packages.lock.json"), pluginhost.SourceInput("../lib/lib.csproj")}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}}
	restored := &pluginv1.Action{Name: "evaluate/restored", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "-graph", "-getItem:Compile"}}, Inputs: []*pluginv1.Input{whole(), pluginhosttest.OutputInput("fetch/packages")}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/evaluation.txt")}}}
	round := 0
	out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		round++
		if round == 1 {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{packages, restored}}
		}
		return compiles(asked)
	}, dotnet("app", "App", true), dotnet("lib", "Lib", false))
	grid, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("app", "evaluate/restored"): evaluatedOf("{}")})
	if err != nil || len(grid.rounds) != 2 {
		t.Fatalf("%v, evaluated %v, want two rounds", err, grid.labelled())
	}
	if !grid.rounds[0][0].Whole || !grid.rounds[1][0].Whole {
		t.Error("both rounds need the whole repository")
	}
	if first := grid.rounds[0][0]; slices.Contains(first.Needs, label("app", "fetch/packages")) {
		t.Errorf("the control: the first evaluation needs %v, and the Plan's fetch was not yet declared", first.Needs)
	}
	if second := grid.rounds[1][0]; second.Label != label("app", "evaluate/restored") || !slices.Contains(second.Needs, label("app", "fetch/packages")) {
		t.Errorf("the second round ran %s, needing %v; want the restored evaluation, after the fetch its Plan declared", second.Label, second.Needs)
	}
}

// What a Plan says of the workspace is held to what its evaluation was
// seen to read: a requirement of a project whose manifest no evaluation
// covering this one read is refused by name. The controls are the same
// Plan where the evaluation read the lib's project file, and a Plan that
// keeps what Analyze said the project requires, which Analyze's checks
// held, and which no evaluation is held to.
func TestWhatAPlanSaysOfTheWorkspaceIsHeldToWhatItsEvaluationSaw(t *testing.T) {
	blind := evaluatedOf("{}")
	blind.Touched = slices.DeleteFunc(slices.Clone(blind.Touched), func(file string) bool { return file == "lib/lib.csproj" })
	keeping := &pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Keep{Keep: &pluginv1.KeepInterface{}}}
	for name, c := range map[string]struct {
		left     Evaluated
		analyzed []*pluginv1.Requirement
		answer   *pluginv1.PlanResponse
		says     string
	}{
		"a project it did not see":                      {blind, nil, &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, PlannedInterface: replacing(needs(requires("app", "Lib", false)))}, "lib"},
		"the control: a project it saw":                 {evaluatedOf("{}"), nil, &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, PlannedInterface: replacing(needs(requires("app", "Lib", false)))}, ""},
		"the control: what Analyze said of it, kept":    {blind, needs(requires("app", "Lib", false)), &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, PlannedInterface: keeping}, ""},
		"what Analyze said of it, replaced by the same": {blind, needs(requires("app", "Lib", false)), &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, PlannedInterface: replacing(needs(requires("app", "Lib", false)))}, "lib"},
	} {
		app := dotnet("app", "App", true)
		app.Requires = c.analyzed
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse { return c.answer }, app, built("lib", "Lib"))
		_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): c.left})
		answeredAs(t, name, err, c.says)
	}
}

func TestPlainWorkersRequireThePlanToReadTheExactProviderManifest(t *testing.T) {
	const manifest = "lib/lib.csproj"
	for _, tc := range []struct {
		name, root, method, file string
		found, allowed           bool
	}{
		{"direct read", "", "read", manifest, true, true},
		{"missing", "", "read", manifest, false, false},
		{"glob", "", "glob", manifest, true, false},
		{"other file", "", "read", "lib/other.csproj", true, false},
		{"observed worker", "/worker", "read", manifest, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
				answer := compiles(asked)
				replaced(answer).Requires = needs(requires("app", "Lib", false))
				return answer
			}, dotnet("app", "App", true), built("lib", "Lib"))
			out.Root = tc.root
			fake.planReads = []pluginhost.Read{{Import: tc.method, Argument: tc.file, Found: tc.found}}
			left := evaluatedOf("{}")
			left.Touched = nil
			_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): left})
			want := manifest
			if tc.allowed {
				want = ""
			}
			answeredAs(t, tc.name, err, want)
		})
	}
}

// A whole-workspace build evaluates every project with an evaluation. An evaluation that fails fails a build that reaches
// its project, naming it and why: one of the whole workspace; and one
// pointed at what does not reach it is planned. The control is the same
// workspace whose evaluations all pass, every one evaluated in one round.
func TestABuildEvaluatesEveryProjectWithAnEvaluation(t *testing.T) {
	for name, broken := range map[string]bool{"a project nothing needs, broken": true, "the control: none broken": false} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compiles(asked)
			if asked.GetRoot() == "app" {
				replaced(answer).Requires = needs(requires("app", "Lib", false))
			}
			return answer
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true), dotnet("broken", "Broken", true))
		left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}"), label("broken", "evaluate"): evaluatedOf("{}")}
		if broken {
			left[label("broken", "evaluate")] = Evaluated{Failed: errors.New("MSB4025: the project file could not be loaded")}
		}
		grid, err := plansBuild(t, fake, &out, left)
		if want := [][]model.Label{{label("app", "evaluate"), label("broken", "evaluate"), label("lib", "evaluate")}}; !slices.EqualFunc(grid.labelled(), want, slices.Equal) {
			t.Errorf("%s: evaluated %v, want %v", name, grid.labelled(), want)
		}
		if apart := builtOf(out, "app/"); apart != nil {
			t.Errorf("%s: a build of app, which reaches no broken project: %v", name, apart)
		}
		switch {
		case broken && (err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "MSB4025")):
			t.Errorf("%s: %v, want the build failed naming broken and why", name, err)
		case !broken && err != nil:
			t.Errorf("%s: failed: %v", name, err)
		}
	}
}

// What the evaluations that cover a project left for it is given to its
// Plan whole, in the request, at most plan.ReportAtMost (16 MiB) of it in
// all: two evaluations of the project that leave more between them fail
// the build, naming the project and how much they left, before Plan is
// asked; nothing is cut. The control is two that leave exactly as much,
// whose Plan is given each file whole.
func TestWhatEvaluationsLeaveAProjectBeyondWhatItsPlanIsGivenFailsByName(t *testing.T) {
	for _, extra := range []int{0, 1} {
		app := dotnet("app", "App", true)
		more := proto.CloneOf(app.GetActions()[1])
		more.Name, more.Kind = "evaluate/more", &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/more.txt")}}
		app.Actions = append(app.Actions, more)
		out, fake, asked := evaluated(t, compiles, app)
		own, other := evaluatedOf(""), evaluatedOf("")
		own.Content, own.SHA256 = bytes.Repeat([]byte("x"), plan.ReportAtMost/2), strings.Repeat("a", 64)
		other.Content, other.SHA256 = bytes.Repeat([]byte("y"), plan.ReportAtMost/2+extra), strings.Repeat("b", 64)
		_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): own, label("app", "evaluate/more"): other})
		if extra == 0 {
			if err != nil || len(*asked) != 1 {
				t.Fatalf("the control: evaluations of %d bytes in all: %v, Plan asked %d times", plan.ReportAtMost, err, len(*asked))
			}
			given := (*asked)[0].GetEvaluations()
			if len(given) != 2 || !bytes.Equal(given[0].GetContent(), own.Content) || !bytes.Equal(given[1].GetContent(), other.Content) || given[1].GetSize() != uint64(len(other.Content)) {
				t.Errorf("the control: the Plan was not given what each evaluation left whole")
			}
			continue
		}
		left := fmt.Sprint(plan.ReportAtMost + extra)
		if err == nil || !strings.Contains(err.Error(), "app") || !strings.Contains(err.Error(), left) || !strings.Contains(err.Error(), "16777216") || len(*asked) != 0 {
			t.Errorf("evaluations of %s bytes in all: %v, Plan asked %d times; want it refused naming app, %s bytes and 16777216, and Plan asked nothing", left, err, len(*asked), left)
		}
	}
}

// A query of the whole graph evaluates every project, lists one whose
// evaluation failed with why, and answers the rest: the app is planned,
// and the broken project is kept with its tool's words, providing and
// requiring nothing, which only its tool could say: what the app needs
// of it is provided by no project. The control is a workspace whose
// evaluations all pass, where the broken project provides it.
func TestAQueryOfTheWholeGraphListsAProjectWhoseEvaluationFailed(t *testing.T) {
	for name, broken := range map[string]bool{"one broken": true, "the control: none broken": false} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compilesRequiring(asked, map[string]string{"app": "Broken"})
			if asked.GetRoot() == "broken" {
				replaced(answer).Provides = []*pluginv1.Provision{{Coordinate: coordinate("Broken")}}
			}
			return answer
		}, dotnet("app", "App", true), dotnet("broken", "Broken", true))
		left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("broken", "evaluate"): evaluatedOf("{}")}
		if broken {
			left[label("broken", "evaluate")] = Evaluated{Failed: errors.New("MSB4025: the project file could not be loaded")}
		}
		grid := &leaving{left: left}
		if err := listedAll(t.Context(), nil, nil, fake, &out, grid.run); err != nil {
			t.Errorf("%s: the query failed: %v, want the rest answered", name, err)
			continue
		}
		why, unplanned := unplannedOf(out, "broken")
		if unplanned != broken || (broken && !strings.Contains(why, "MSB4025")) {
			t.Errorf("%s: unplanned %v, want broken listed with why: %v", name, out.Unplanned, broken)
		}
		app := slices.IndexFunc(out.Projects, func(p graph.Project) bool { return p.Root == "app" })
		need := slices.IndexFunc(out.Projects[app].Requires, func(r graph.Requirement) bool { return r.Coordinate.Name == "Broken" })
		if need < 0 {
			t.Errorf("%s: the app's requirements are %v, want what its Plan said", name, out.Projects[app].Requires)
			continue
		}
		_, provided := out.Graph.ProvidedBy(out.Projects[app].Repository, out.Projects[app].Requires[need].Coordinate)
		failed := slices.IndexFunc(out.Projects, func(p graph.Project) bool { return p.Root == "broken" })
		if broken == provided || (broken && (len(out.Projects[failed].Provides) != 0 || !strings.Contains(out.Projects[failed].Failure, "MSB4025"))) {
			t.Errorf("%s: what the app needs is provided %v; the broken project provides %v, failed %q", name, provided, out.Projects[failed].Provides, out.Projects[failed].Failure)
		}
	}
}

// A plugin is told, beside the version a repository's mise.toml selects
// each tool by, the version its mise.lock resolves the tool to, in
// Analyze and Arrange alike: a selector that names no version exactly
// is no reason to refuse what the lock pins. The control is the same
// repository with no lock, whose plugins are told none.
func TestEveryPluginIsToldWhatTheLockResolvesEachToolTo(t *testing.T) {
	for name, tc := range map[string]struct {
		lock string
		want map[string]string
	}{
		"locked":               {"[[tools.dotnet]]\nversion = \"10.0.100\"\n", map[string]string{"dotnet": "10.0.100"}},
		"the control: no lock": {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"mise.toml": "[tools]\ndotnet = \"10\"\n"}
			if tc.lock != "" {
				files["mise.lock"] = tc.lock
			}
			analyzed, arranged, _ := told(t, files, "")
			var contexts []*pluginv1.Context
			for _, request := range analyzed {
				contexts = append(contexts, request.GetContext())
			}
			for _, request := range arranged {
				contexts = append(contexts, request.GetContext())
			}
			for _, context := range contexts {
				if context.GetTools()["dotnet"] != "10" || !maps.Equal(context.GetLocked(), tc.want) {
					t.Errorf("a plugin was told the tools %v, locked at %v; want dotnet selected by 10, locked at %v", context.GetTools(), context.GetLocked(), tc.want)
				}
			}
		})
	}
}

// rootTelling answers Analyze and Arrange as planning does, keeping
// each request.
type rootTelling struct {
	planning
	mu       *sync.Mutex
	analyzed *[]*pluginv1.AnalyzeRequest
	arranged *[]*pluginv1.ArrangeRequest
}

func (a rootTelling) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	a.keep(request)
	return a.planning.askObserved(ctx, plugin, view, method, request, response)
}

func (a rootTelling) ask(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, error) {
	a.keep(request)
	return a.planning.ask(ctx, plugin, view, method, request, response)
}

// keep keeps a request of Analyze or Arrange.
func (a rootTelling) keep(request proto.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch asked := request.(type) {
	case *pluginv1.AnalyzeRequest:
		*a.analyzed = append(*a.analyzed, asked)
	case *pluginv1.ArrangeRequest:
		*a.arranged = append(*a.arranged, asked)
	}
}

// told evaluates a project arranged whatever it is handed, as a Cargo
// package of a workspace is, in a workspace of the files given and at
// the root given, and returns what its Analyze and Arrange were asked,
// each asked at least once, and the evaluation.
func told(t *testing.T, files map[string]string, root string) ([]*pluginv1.AnalyzeRequest, []*pluginv1.ArrangeRequest, Evaluation) {
	t.Helper()
	analyzed, arranged := &[]*pluginv1.AnalyzeRequest{}, &[]*pluginv1.ArrangeRequest{}
	app := dotnet("app", "App", true)
	app.AlwaysArranged = true
	app.Actions[0].Inputs = append(app.Actions[0].Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_All{All: &pluginv1.AllRequirements{}}, Into: ".deps/{name}"}}})
	fake := rootTelling{planning: planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {app}}, asked: &[]*pluginv1.PlanRequest{}}, mu: &sync.Mutex{}, analyzed: analyzed, arranged: arranged}
	plugins := []*pluginhost.Plugin{{Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}}}}
	out, err := evaluate(t.Context(), workspaceOf(files), plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, root, "linux/arm64")
	if err != nil {
		t.Fatal(err)
	}
	if len(*analyzed) == 0 || len(*arranged) == 0 {
		t.Fatalf("Analyze was asked %d times and Arrange %d", len(*analyzed), len(*arranged))
	}
	return *analyzed, *arranged, out
}

// Every plugin is told the one root every action of the grid runs at
// from Analyze on, as its Plan is, and its Arrange: what it declares and
// what it writes for its tool name the root where its tool needs where
// it runs. The control is an evaluation told none, as where nothing runs
// on a grid, whose Analyze and Arrange are told none.
func TestEveryPluginIsToldTheRootFromAnalyzeOn(t *testing.T) {
	for name, root := range map[string]string{
		"told the root":             "/slot/build/action/root",
		"the control: told no root": "",
	} {
		t.Run(name, func(t *testing.T) {
			analyzed, arranged, out := told(t, nil, root)
			for _, request := range analyzed {
				if request.GetContext().GetExecutionPlatform() != "linux/arm64" {
					t.Error("Analyze lost the worker platform")
				}
				if got := request.GetContext().GetRoot(); got != root {
					t.Errorf("Analyze of %v was told the root %q, want %q", request.GetRoots(), got, root)
				}
			}
			for _, request := range arranged {
				if request.GetContext().GetExecutionPlatform() != "linux/arm64" {
					t.Error("Arrange lost the worker platform")
				}
				if got := request.GetContext().GetRoot(); got != root {
					t.Errorf("Arrange of %s was told the root %q, want %q", request.GetRoot(), got, root)
				}
			}
			if out.Root != root {
				t.Errorf("the evaluation holds the root %q, want %q, which its Plans are told", out.Root, root)
			}
		})
	}
}

// running is a Plan that declares a compile of its project and a
// program that runs it, as a Plan of a project whose tool says what it
// runs does.
func running(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
	program := &pluginv1.Action{
		Name:    "run/app",
		Command: &pluginv1.Command{Arguments: []string{"bin/App"}},
		Inputs:  []*pluginv1.Input{pluginhosttest.OutputInput("compile")},
		Kind:    &pluginv1.Action_Program{Program: &pluginv1.Program{}},
	}
	return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile(asked.GetRoot(), nil), program}}
}

// A run of a program and a release work on what a build would: a project
// with an evaluation is planned from what it left, run on the grid, so
// that a program and an action its Plan declares are there, with what
// they need. The control is the evaluation as Analyze left it, which a
// run and a release were given before: the program is not there, and
// nothing is planned of the project.
func TestARunAndAReleaseWorkOnWhatAPlanDeclares(t *testing.T) {
	said := `{"Items":{"Compile":[{"Identity":"Program.cs"}]}}`
	plugins := []*pluginhost.Plugin{{Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}}}}
	fake := planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true)}}, plan: running, asked: &[]*pluginv1.PlanRequest{}}
	grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(said)}}
	ran := func(_ context.Context, _ Source, _, evaluations []plan.Action) map[model.Label]Evaluated {
		return grid.run(t.Context(), evaluations)
	}
	const program = "//app:" + evaluating + ".run/app"
	out, err := plannedWhole(t.Context(), workspaceOf(nil), plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "/slot/build/action/root", "linux/arm64", ran)
	if err != nil {
		t.Fatalf("what a run and a release work on was not planned: %v", err)
	}
	if len(*fake.asked) == 0 || (*fake.asked)[0].GetContext().GetExecutionPlatform() != "linux/arm64" {
		t.Fatal("run lost the execution platform")
	}
	needed, _, err := plan.Program(out.Actions, program)
	if err != nil {
		t.Fatalf("the program the Plan declares is not there to run: %v", err)
	}
	if !slices.Contains(labels(needed), label("app", "compile")) {
		t.Errorf("the program needs %v, want the compile the Plan declares", labels(needed))
	}

	// The control: as Analyze left it, the program is not there.
	plain, err := evaluate(t.Context(), workspaceOf(nil), plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := plan.Program(plain.Actions, program); err == nil {
		t.Errorf("the control: the program is there as Analyze left the workspace, want it planned by its project's Plan alone")
	}
}

// resultIn is an evaluation's result in a file beneath its project.
func resultIn(file string) *pluginv1.ResultSource {
	return &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: file}}
}

// replaced is what a Plan answer replaces its project's interface with,
// made where it says nothing of it yet.
func replaced(answer *pluginv1.PlanResponse) *pluginv1.ProjectInterface {
	if answer.GetPlannedInterface() == nil {
		answer.PlannedInterface = &pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Replace{Replace: &pluginv1.ProjectInterface{}}}
	}
	return answer.GetPlannedInterface().GetReplace()
}

// replacing is a Plan's interface in place of Analyze's: what it requires.
func replacing(requires []*pluginv1.Requirement) *pluginv1.PlannedInterface {
	return &pluginv1.PlannedInterface{Choice: &pluginv1.PlannedInterface_Replace{Replace: &pluginv1.ProjectInterface{Requires: requires}}}
}

// What an evaluation's tool left beneath its directory
// (Evaluate.directory) comes to its own project's Plan after its result,
// each file by its path, sorted; a project it covers is given what it
// left for that project alone. The controls are the reactor's Plan,
// given its result and its files, and the app's, given the reactor's
// file for it and its own result alone.
func TestAPlanIsGivenTheFilesItsEvaluationLeftBeneathItsDirectory(t *testing.T) {
	asked := plansAReactor(t, "_evaluated", []EvaluatedFile{
		{Path: "_evaluated/1a/main-d", Content: []byte("package main\n"), SHA256: "1a"},
		{Path: "_evaluated/2b/main-d", Content: []byte("package main // 2\n"), SHA256: "2b"},
	})
	given := map[string][]string{}
	for _, request := range asked {
		for _, each := range request.GetEvaluations() {
			given[request.GetRoot()] = append(given[request.GetRoot()], each.GetRoot()+":"+each.GetPath()+":"+string(each.GetContent()))
		}
	}
	if want := []string{`::{"reactor":{}}`, ":_evaluated/1a/main-d:package main\n", ":_evaluated/2b/main-d:package main // 2\n"}; !slices.Equal(given[""], want) {
		t.Errorf("the reactor's Plan was given %q, want its result and then its files by path, %q", given[""], want)
	}
	if want := []string{`::{"app":{}}`, "app::{}"}; !slices.Equal(given["app"], want) {
		t.Errorf("the app's Plan was given %q, want what was left for it alone, %q", given["app"], want)
	}
}

// plansAReactor plans a Maven reactor at the repository's root, whose
// evaluation covers a .NET app beneath it and fills directory with
// files, and the app; it answers what each Plan was asked.
func plansAReactor(t *testing.T, directory string, files []EvaluatedFile) []*pluginv1.PlanRequest {
	t.Helper()
	var selecting []string
	if directory != "" {
		selecting = []string{"**"}
	}
	root := &pluginv1.Project{Root: "", Kind: "maven-reactor", Name: "reactor", Manifest: "pom.xml", Actions: []*pluginv1.Action{
		{Name: "evaluate", Command: &pluginv1.Command{Arguments: []string{"mvn", "-o", "io.mojo:graph"}}, Inputs: []*pluginv1.Input{whole()}, Outputs: []*pluginv1.Output{{Path: "target/app.json"}}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("target/evaluation.json"), Directory: directory, Files: selecting, Covers: []*pluginv1.Coverage{{Root: "app", Output: "target/app.json"}}}}},
	}}
	out, fake, asked := evaluated(t, func(request *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		answer := compiles(request)
		if request.GetRoot() == "" {
			// The reactor's root has no fetch of its own.
			answer.Actions[0].Inputs = answer.Actions[0].Inputs[:1]
		}
		return answer
	}, dotnet("app", "App", true), root)
	reactor := evaluatedOf(`{"reactor":{}}`)
	reactor.Shards = map[string]Evaluated{"app": evaluatedOf(`{"app":{}}`)}
	reactor.Files = files
	if _, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("", "evaluate"): reactor, label("app", "evaluate"): evaluatedOf("{}")}); err != nil {
		t.Fatalf("not planned: %v", err)
	}
	return *asked
}

func TestPlansShareOnlyIdenticalFetches(t *testing.T) {
	const name = "fetch/nuget/tiny@1.0.0"
	for _, different := range []bool{false, true} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			arg := "same"
			if different {
				arg = asked.GetRoot()
			}
			fetch := &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{"download", arg}}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/tiny/1.0.0/"}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{fetch, compile(asked.GetRoot(), nil, pluginhosttest.OutputInput(name))}}
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true))
		_, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")})
		if different {
			if err == nil || !strings.Contains(err.Error(), "app") || !strings.Contains(err.Error(), "lib") {
				t.Errorf("want both conflicting owners, got %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		n, readers := 0, 0
		for _, a := range out.Actions {
			if a.Label == label("", name) {
				n++
			}
			if a.Name() == "compile" && slices.Contains(a.Needs, label("", name)) {
				readers++
			}
		}
		if n != 1 || readers != 2 {
			t.Fatalf("got %d fetches, %d readers: %v", n, readers, labels(out.Actions))
		}
	}
}

func TestAPlannedSharedFetchIsUnambiguousBeforeEvaluation(t *testing.T) {
	const name = "fetch/nuget/tiny@1.0.0"
	for _, mode := range []string{"same", "changed", "collision", "replaced", "indirect", "shared-build", "changed-build"} {
		t.Run(mode, func(t *testing.T) {
			projects := []*pluginv1.Project{dotnet("app", "App", true)}
			if mode == "collision" {
				root := dotnet("", "Root", false)
				root.Manifest = "root.csproj"
				root.WorkspaceFiles = nil
				root.Actions[0].Name = name
				root.Actions[0].Inputs = nil
				projects = append(projects, root)
			}
			round := 0
			out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
				round++
				arg := "same"
				if round > 1 && mode == "changed" {
					arg = "different"
				}
				fetch := &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{"download", arg}}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/tiny/"}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}
				if (mode == "replaced" || mode == "indirect") && round > 1 {
					fetch.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}
				}
				restored := &pluginv1.Action{Name: "evaluate/restored", Command: &pluginv1.Command{Arguments: []string{"restore"}}, Inputs: []*pluginv1.Input{whole(), pluginhosttest.OutputInput(name)}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: resultIn("obj/result.txt")}}}
				if mode == "indirect" {
					group := &pluginv1.Action{Name: "fetch/group", Command: &pluginv1.Command{Arguments: []string{"group"}}, Inputs: []*pluginv1.Input{pluginhosttest.OutputInput(name)}, Outputs: []*pluginv1.Output{{Path: "group/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}}
					restored.Inputs[1] = pluginhosttest.OutputInput(group.Name)
					return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{fetch, group, restored, compile("app", nil, pluginhosttest.OutputInput(name))}}
				}
				if mode == "shared-build" || mode == "changed-build" {
					source := "sdk/lib.rs"
					if round > 1 && mode == "changed-build" {
						source = "sdk/other.rs"
					}
					build := &pluginv1.Action{Name: "compile/sdk", Command: &pluginv1.Command{Arguments: []string{"compile"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput(source), pluginhosttest.OutputInput(name)}, Outputs: []*pluginv1.Output{{Path: "~/sdk/"}}, Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}}
					return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{fetch, restored, build, compile("app", nil, pluginhosttest.OutputInput(build.Name))}}
				}
				return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{fetch, restored, compile("app", nil, pluginhosttest.OutputInput(name))}}
			}, projects...)
			grid, err := plansBuild(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("app", "evaluate/restored"): evaluatedOf("{}")})
			if mode == "replaced" || mode == "indirect" {
				if err != nil || len(grid.rounds) != 3 {
					t.Errorf("changed producer must rerun evaluation: %v, %v", err, grid.labelled())
				}
				return
			}
			if mode == "changed-build" {
				if err == nil || !strings.Contains(err.Error(), "compile/sdk") {
					t.Fatalf("changed shared build: %v", err)
				}
				return
			}
			if mode == "same" || mode == "shared-build" {
				if err != nil || len(grid.rounds) != 2 {
					t.Fatalf("same fetch: %v, rounds %v", err, grid.labelled())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), name) || mode == "collision" && len(grid.rounds) > 1 {
				t.Errorf("want refusal naming fetch before use, got %v, rounds %v", err, grid.labelled())
			}
		})
	}
}

func TestFailedOrWithdrawnFollowUpCannotExecuteTheProvisionalProducer(t *testing.T) {
	for _, tc := range []struct {
		result Evaluated
		want   string
	}{
		{evaluatedOf("allow"), ""},
		{Evaluated{Failed: errors.New("cannot resolve")}, "cannot resolve"},
		{evaluatedOf("withdraw"), "compile-dependencies/native"},
	} {
		const producer = "compile-dependencies/native"
		out, fake, _ := evaluated(t, func(req *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			reply := compiles(req)
			if len(req.GetEvaluations()) > 1 && string(req.GetEvaluations()[1].GetContent()) == "withdraw" {
				return reply
			}
			dep := compile("app", nil)
			dep.Name, dep.Outputs = producer, []*pluginv1.Output{{Path: "deps/"}}
			resolve := further("evaluate/resolve", "-resolve")
			resolve.GetEvaluate().WhenSelected = []string{"compile", producer}
			reply.Actions = append(reply.Actions, dep, resolve)
			return reply
		}, dotnet("app", "App", true))
		grid := &leaving{left: map[model.Label]Evaluated{
			label("app", "evaluate"): evaluatedOf("initial"), label("app", "evaluate/resolve"): tc.result,
		}}
		p := newPlanner(workspaceOf(nil), nil, fake, &out, grid.run)
		p.targets = []string{label("app", producer).String()}
		p.mode = planningMode{kind: projectUntested, build: true, selects: true}
		err := p.run(t.Context())
		if err == nil {
			err = builtOf(out, p.targets...)
		}
		if len(grid.rounds) != 2 || (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("grid %v, producer error %v, want %q", grid.labelled(), err, tc.want)
		}
	}
}
