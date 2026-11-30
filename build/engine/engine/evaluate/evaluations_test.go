package evaluate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// evaluating is the plugin these specs plan with: it is asked nothing
// but what planning fakes answer, so it is its description alone.
const evaluating = "evaluating"

// planning answers each plugin's analysis with the projects of its name
// at the root it was asked about, and its Plan with what plan says of
// the request, keeping each Plan request.
type planning struct {
	asking
	projects map[string][]*pluginv1.Project
	plan     func(*pluginv1.PlanRequest) *pluginv1.PlanResponse
	asked    *[]*pluginv1.PlanRequest
}

func (p planning) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	switch method {
	case "Analyze":
		root := request.(*pluginv1.AnalyzeRequest).GetRoots()[0]
		found := slices.DeleteFunc(slices.Clone(p.projects[plugin.Description.GetName()]), func(project *pluginv1.Project) bool {
			return path.Clean(project.GetRoot()) != path.Clean(root)
		})
		response.(*pluginv1.AnalyzeResponse).Analyses = []*pluginv1.Analysis{{Root: root, Projects: found}}
	case "Plan":
		asked := request.(*pluginv1.PlanRequest)
		*p.asked = append(*p.asked, asked)
		proto.Merge(response, p.plan(asked))
	default:
		return p.asking.askObserved(ctx, plugin, view, method, request, response)
	}
	return false, nil, nil
}

func (p planning) ask(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, error) {
	again, _, err := p.askObserved(ctx, plugin, view, method, request, response)
	return again, err
}

// whole is the input of the whole repository, less the directories
// where the build makes what a checkout may hold a stale copy of.
func whole(excluded ...string) *pluginv1.Input {
	return &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Exclude: excluded}}}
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
			Inputs:  []*pluginv1.Input{whole(root+"/bin", root+"/obj"), pluginhosttest.OutputInput("fetch")},
			Tools:   []string{"dotnet"},
			Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true}},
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

// compile is the action a Plan declares from what MSBuild said: observed,
// given the whole repository but the project's bin and obj, what was
// fetched and more, leaving bin/.
func compile(root string, arguments []string, inputs ...*pluginv1.Input) *pluginv1.Action {
	return &pluginv1.Action{
		Name:     "compile",
		Observed: true,
		Command:  &pluginv1.Command{Arguments: append([]string{"dotnet", "build", "--no-restore"}, arguments...)},
		Inputs:   append([]*pluginv1.Input{whole(root+"/bin", root+"/obj"), pluginhosttest.OutputInput("fetch")}, inputs...),
		Outputs:  []*pluginv1.Output{{Path: "bin/"}},
		Tools:    []string{"dotnet"},
		Kind:     &pluginv1.Action_Build{Build: &pluginv1.Build{}},
	}
}

// requires is a requirement of name as a project's lock says it.
func requires(root, name string, outside bool) *pluginv1.Requirement {
	return &pluginv1.Requirement{Coordinate: coordinate(name), Origin: &pluginv1.Origin{Path: root + "/packages.lock.json", Line: 1}, Version: "1.0.0", Outside: outside, Direct: true}
}

// analyzedAs are requirements as Analyze says them: never direct, which
// is a Plan's to say.
func analyzedAs(requirements ...*pluginv1.Requirement) []*pluginv1.Requirement {
	for _, requirement := range requirements {
		requirement.Direct = false
	}
	return requirements
}

// needs is what a Plan says a project needs: the whole of it.
func needs(requirements ...*pluginv1.Requirement) *pluginv1.Requirements {
	return &pluginv1.Requirements{Requirements: requirements}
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
	".git/HEAD":              "ref: refs/heads/main\n",
	"scratch/notes.txt":      "an untracked file the repository does not ignore\n",
}

// trackedFiles is a workspace whose version control says which of its
// files it tracks: these, all but what a build left.
type trackedFiles struct {
	*counted
	untracked map[string]bool
}

func (f trackedFiles) Tracked(_ context.Context, _, file string) (bool, error) {
	return !f.untracked[file], nil
}

// workspaceOf is the workspace of files, its builds' leftovers untracked.
func workspaceOf(more map[string]string) trackedFiles {
	all := map[string]string{}
	for at, content := range files {
		all[at] = content
	}
	for at, content := range more {
		all[at] = content
	}
	return trackedFiles{counted: &counted{files: all}, untracked: map[string]bool{"app/bin/App.dll": true, "app/out/stale.dll": true, "lib/bin/Lib.dll": true, "scratch/notes.txt": true}}
}

// evaluatedIn is src, whose plugins found projects, by plugin, evaluated,
// with the Plan requests it will be asked kept in asked.
func evaluatedIn(t *testing.T, src Source, plan func(*pluginv1.PlanRequest) *pluginv1.PlanResponse, projects map[string][]*pluginv1.Project) (Evaluation, planning, *[]*pluginv1.PlanRequest, error) {
	t.Helper()
	var plugins []*pluginhost.Plugin
	for name := range projects {
		provides := map[string][]string{evaluating: {"nuget"}, "npm-evaluating": {"npm"}}[name]
		plugins = append(plugins, &pluginhost.Plugin{Description: &pluginv1.DescribeResponse{Name: name, Interests: []string{"**/*.csproj", "**/pom.xml", "**/package.json"}, PlanProvides: provides}})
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

// plansApp plans out from what each evaluation left, for a build
// pointed at the app, and says what was evaluated.
func plansApp(t *testing.T, fake planning, out *Evaluation, left map[model.Label]Evaluated) (*leaving, error) {
	t.Helper()
	grid := &leaving{left: left}
	return grid, planned(t.Context(), nil, nil, fake, out, []string{"app/"}, grid.run)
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
	if !out.Evaluations[0].Declared.GetObserved() {
		t.Errorf("the evaluation is not observed: an evaluation always is")
	}
	if slices.Contains(labels(out.Actions), label("app", "evaluate")) {
		t.Errorf("the evaluation is among the build's actions %v: it is no step of a build", labels(out.Actions))
	}
	out.Root = "/slot/build/action/root"
	if _, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(said)}); err != nil {
		t.Fatalf("the project was not planned from what its evaluation left: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("Plan was asked %d times, want once, of the project", len(*asked))
	}
	request := (*asked)[0]
	if request.GetRoot() != "app" || len(request.GetEvaluations()) != 1 {
		t.Fatalf("Plan was asked of %q with %d evaluations, want app with one", request.GetRoot(), len(request.GetEvaluations()))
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
	none, err := plansApp(t, fake, &plain, nil)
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
// every other file, untracked ones the repository does not ignore among
// them, and its .git, as GitVersioning reads HEAD; it is kept by what it
// reads of them. Left out are
// what an action leaves and the untracked files beneath what it
// excludes, a developer's own stale build. The fetch it reads reads its
// lock and what restoring reads. The control is a compile, given what it
// names alone.
func TestAnEvaluationIsGivenTheWholeRepositoryAndItsFetchTheLock(t *testing.T) {
	out, _, _ := evaluated(t, compiles, dotnet("app", "App", true), built("lib", "Lib"))
	if len(out.Evaluations) != 1 {
		t.Fatalf("the evaluations are %v, want the app's", labels(out.Evaluations))
	}
	for _, file := range []string{"Directory.Build.props", "version.json", "shared/Extra.cs", "README.md", "app/app.csproj", "app/Program.cs", "lib/Lib.cs", ".git/HEAD", "scratch/notes.txt"} {
		if !given(out.Evaluations[0], file) {
			t.Errorf("the evaluation is not given %s, a file of its repository", file)
		}
	}
	for _, file := range []string{"lib/bin/Lib.dll", "app/bin/App.dll"} {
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
		if _, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(content)}); err != nil {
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
// a name the project has, a shared fetch, what publishes, and an
// absolute path where a path is read or left, as one of the root an
// evaluation left, are refused by name. The control is an observed
// compile told MSBuild's switches, which begin with a slash, and the
// root it runs at in an argument and a value, that needs a sibling and
// the world.
func TestAPlanAddsToItsProjectAndReadsNoAbsolutePath(t *testing.T) {
	shared := &pluginv1.Action{Name: "fetch/newtonsoft.json@13.0.3", Command: &pluginv1.Command{Arguments: []string{"true"}}, Outputs: []*pluginv1.Output{{Path: "~/.nuget/packages/newtonsoft.json/"}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}
	publish := &pluginv1.Action{Name: "publish", Command: &pluginv1.Command{Arguments: []string{"dotnet", "nuget", "push"}}, Kind: &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}}}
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
		"a shared fetch":               {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil), shared}}, "shared fetch"},
		"what publishes":               {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil), publish}}, "publish"},
		"an input of the worker's":     {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, pluginhost.SourceInput("/worker/build/1a2b/root/app/**"))}}, "/worker/build/1a2b/root/app/**"},
		"an input of the root":         {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, pluginhost.SourceInput("/slot/build/action/root/app/**"))}}, "/slot/build/action/root/app/**"},
		"what it leaves, the worker's": {&pluginv1.PlanResponse{Actions: []*pluginv1.Action{leaves("/worker/build/1a2b/root/app/bin/")}}, "/worker/build/1a2b/root/app/bin/"},
		"the control": {&pluginv1.PlanResponse{
			Actions:  []*pluginv1.Action{control},
			Requires: needs(requires("app", "Lib", false), requires("app", "Newtonsoft.Json", false)),
		}, ""},
	} {
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse { return c.answer }, dotnet("app", "App", true), built("lib", "Lib"))
		projects := len(out.Projects)
		_, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")})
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
// a build pointed at the app.
func plannedNeeding(t *testing.T, planned *pluginv1.Requirements, projects ...*pluginv1.Project) (Evaluation, error) {
	t.Helper()
	all := &pluginv1.Input{Kind: &pluginv1.Input_Dependency{Dependency: &pluginv1.DependencyInput{Selection: &pluginv1.DependencyInput_All{All: &pluginv1.AllRequirements{}}, Into: ".deps/{name}"}}}
	out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
		return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil, all)}, Requires: planned}
	}, projects...)
	_, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")})
	return out, err
}

// What a project needs is what its tool resolved, where its Plan says
// it, and the whole of it: where Analyze would have the app built
// against its sibling and the tool resolved that coordinate from
// outside, as a Maven BOM that pins a released version does, the build
// follows the tool; and where the Plan says the app needs nothing, it
// needs nothing. Where the Plan says nothing of what the app needs,
// Analyze's word holds. The control is a Plan that says the app needs
// the sibling where Analyze said nothing.
func TestABuildFollowsWhatAProjectsPlanSaysItNeeds(t *testing.T) {
	for name, c := range map[string]struct {
		analyzed []*pluginv1.Requirement
		planned  *pluginv1.Requirements
		waits    bool
	}{
		"resolved from outside":       {[]*pluginv1.Requirement{requires("app", "Lib", false)}, needs(requires("app", "Lib", true)), false},
		"the Plan says it needs none": {[]*pluginv1.Requirement{requires("app", "Lib", false)}, needs(), false},
		"the Plan says nothing of it": {[]*pluginv1.Requirement{requires("app", "Lib", false)}, nil, true},
		"the control: a sibling":      {nil, needs(requires("app", "Lib", false)), true},
	} {
		app := dotnet("app", "App", true)
		app.Requires = analyzedAs(c.analyzed...)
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
	throughLib.Direct = false
	for name, c := range map[string]struct {
		planned *pluginv1.Requirements
		waits   bool
	}{
		"what the tool resolved, without extra": {needs(requires("app", "Lib", false)), false},
		"the control: extra, through the lib":   {needs(requires("app", "Lib", false), throughLib), true},
	} {
		lib := built("lib", "Lib")
		lib.Requires = analyzedAs(requires("lib", "Extra", false))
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

// What a project provides is what its Plan says, where it says it: a
// Maven module whose coordinate its parent gives is required by that
// coordinate, which Analyze could not read. A requirement no planned
// project provides has every project with an evaluation not yet
// planned, of a plugin that says its Plan provides that requirement's
// ecosystem, evaluated before it is taken to come from outside: so the
// app, which needs Lib.Real, has the lib evaluated, and not the web
// project of a plugin that says it provides npm; and where the lib's
// evaluation fails, the build fails naming it, as the requirement cannot
// be told without it. The control is the app needing
// the coordinate Analyze said, which the lib's Plan no longer provides:
// it comes from outside, and nothing waits.
func TestWhatAProjectProvidesIsWhatItsPlanSays(t *testing.T) {
	web := &pluginv1.Project{Root: "web", Kind: "npm-package", Name: "web", Manifest: "web/package.json",
		Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "npm", Name: "web"}}},
		Actions:  []*pluginv1.Action{{Name: "evaluate", Command: &pluginv1.Command{Arguments: []string{"node", "evaluate.js"}}, Inputs: []*pluginv1.Input{whole()}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true}}}}}
	for name, c := range map[string]struct {
		needs string
		waits bool
		fails bool
	}{
		"what the tool says it provides":     {"Lib.Real", true, false},
		"a project the scan reached, broken": {"Lib.Real", false, true},
		"the control: what Analyze said":     {"Lib", false, false},
	} {
		out, fake, _, err := evaluatedIn(t, workspaceOf(nil), func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			if asked.GetRoot() == "lib" {
				return &pluginv1.PlanResponse{
					Actions:  []*pluginv1.Action{compile("lib", nil)},
					Provides: &pluginv1.Provisions{Provisions: []*pluginv1.Provision{{Coordinate: coordinate("Lib.Real"), Artifacts: []*pluginv1.OutputRef{{Action: "compile", Output: "bin/"}}}}},
				}
			}
			return &pluginv1.PlanResponse{
				Actions:  []*pluginv1.Action{compile("app", nil, pluginhost.DependencyInput(coordinate(c.needs), ".deps/{name}"))},
				Requires: needs(requires("app", c.needs, false)),
			}
		}, map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true), dotnet("lib", "Lib", true)}, "npm-evaluating": {web}})
		if err != nil {
			t.Errorf("%s: not evaluated: %v", name, err)
			continue
		}
		lib := evaluatedOf("{}")
		if c.fails {
			lib = Evaluated{Failed: errors.New("MSB4025: the project file could not be loaded")}
		}
		grid, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): lib})
		if c.fails {
			if err == nil || !strings.Contains(err.Error(), "lib") {
				t.Errorf("%s: %v, want the build failed naming lib", name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: not planned: %v", name, err)
			continue
		}
		if want := [][]model.Label{{label("app", "evaluate")}, {label("lib", "evaluate")}}; !slices.EqualFunc(grid.labelled(), want, slices.Equal) {
			t.Errorf("%s: evaluated %v, want %v, and never the web project of another ecosystem", name, grid.labelled(), want)
		}
		if waits := waitsFor(t, out, label("lib", "compile")); waits != c.waits {
			t.Errorf("%s: the app's compile waits for the lib's: %v, want %v", name, waits, c.waits)
		}
	}
}

// One evaluation may cover several projects the plugin found, as a Maven
// reactor's root evaluates its modules at once: it is run once, for
// whichever of them a build reaches, and leaves a file for each, and
// each covered project's Plan is told its own file alone, so a change
// to one module re-plans that module. A project it says it covers that
// the plugin did not find is refused by name.
func TestOneEvaluationCoversTheProjectsOfAReactor(t *testing.T) {
	reactor := func(covers ...string) []*pluginv1.Project {
		coverage := make([]*pluginv1.Coverage, 0, len(covers))
		outputs := []*pluginv1.Output{{Path: "target/evaluation.json"}}
		for _, root := range covers {
			coverage = append(coverage, &pluginv1.Coverage{Root: root, Output: "target/" + root + ".json"})
			outputs = append(outputs, &pluginv1.Output{Path: "target/" + root + ".json"})
		}
		root := &pluginv1.Project{Root: "", Kind: "maven-reactor", Name: "reactor", Manifest: "pom.xml", Actions: []*pluginv1.Action{
			{Name: "fetch", Command: &pluginv1.Command{Arguments: []string{"mvn", "dependency:go-offline"}}, Inputs: []*pluginv1.Input{pluginhost.SourceInput("**/pom.xml")}, Outputs: []*pluginv1.Output{{Path: "~/.m2/repository/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "evaluate", Command: &pluginv1.Command{Arguments: []string{"mvn", "-o", "io.mojo:graph"}}, Inputs: []*pluginv1.Input{whole("target", "app/target", "lib/target"), pluginhosttest.OutputInput("fetch")}, Outputs: outputs, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Covers: coverage}}},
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
			answer.Requires = needs(requires("app", "Lib", false))
		}
		return answer
	}, reactor("app", "lib")...)
	left := evaluatedOf(`{"reactor":{}}`)
	left.Shards = map[string]Evaluated{"app": evaluatedOf(`{"app":{}}`), "lib": evaluatedOf(`{"lib":{}}`)}
	grid, err := plansApp(t, fake, &out, map[model.Label]Evaluated{evaluation: left})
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
	if shards["app"] != left.Shards["app"].SHA256 || shards["lib"] != left.Shards["lib"].SHA256 || len(shards) != 2 {
		t.Errorf("the Plans were told %v, want app and lib each its own file", shards)
	}

	_, _, _, err = evaluatedIn(t, workspaceOf(nil), compiles, map[string][]*pluginv1.Project{evaluating: reactor("app", "nowhere")})
	if err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("an evaluation that covers a project the plugin did not find: %v, want it refused naming it", err)
	}
}

// A Plan may declare further evaluations, of its project or of projects
// the evaluation that led to it covers: each runs, and Plan is asked
// again with what it left, round after round until a round adds no
// evaluation that has not run, so a Plan that declares the same one
// again ends the rounds. One that covers a project the first does not,
// and one that would ask for itself, of the name of one that ran and
// declared otherwise, are refused by name. The control is a Plan that
// declares one further evaluation and then plans.
func TestAPlanMayDeclareFurtherEvaluationsUntilNoneIsNew(t *testing.T) {
	further := func(command string, covers ...*pluginv1.Coverage) *pluginv1.Action {
		return &pluginv1.Action{Name: "evaluate/tests", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", command}}, Inputs: []*pluginv1.Input{whole("app/bin", "app/obj")}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true, Covers: covers}}}
	}
	for name, c := range map[string]struct {
		plan   func(round int) *pluginv1.PlanResponse
		rounds int
		fails  string
	}{
		"the control: one further evaluation": {func(round int) *pluginv1.PlanResponse {
			if round == 1 {
				return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("-getItem:Test")}}
			}
			return compiles(&pluginv1.PlanRequest{Root: "app"})
		}, 2, ""},
		"the same one declared again": {func(int) *pluginv1.PlanResponse {
			answer := compiles(&pluginv1.PlanRequest{Root: "app"})
			answer.Actions = append(answer.Actions, further("-getItem:Test"))
			return answer
		}, 2, ""},
		"one that covers what the first does not": {func(int) *pluginv1.PlanResponse {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("-getItem:Test", &pluginv1.Coverage{Root: "lib", Output: "lib.json"})}}
		}, 0, "lib"},
		"one that would ask for itself": {func(round int) *pluginv1.PlanResponse {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{further("-getItem:Test" + strings.Repeat(";Test", round))}}
		}, 0, "evaluate/tests"},
	} {
		round := 0
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
			round++
			return c.plan(round)
		}, dotnet("app", "App", true), dotnet("lib", "Lib", false))
		left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("app", "evaluate/tests"): evaluatedOf("{}")}
		grid, err := plansApp(t, fake, &out, left)
		switch {
		case c.fails == "" && (err != nil || len(grid.rounds) != c.rounds || !slices.Contains(labels(out.Actions), label("app", "compile"))):
			t.Errorf("%s: %v, evaluated %v, actions %v; want %d rounds and the compile", name, err, grid.labelled(), labels(out.Actions), c.rounds)
		case c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)):
			t.Errorf("%s: %v, want it refused naming %s", name, err, c.fails)
		}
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
	restored := &pluginv1.Action{Name: "evaluate/restored", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "-graph", "-getItem:Compile"}}, Inputs: []*pluginv1.Input{whole("app/bin", "app/obj"), pluginhosttest.OutputInput("fetch/packages")}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Stdout: true}}}
	round := 0
	out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
		round++
		if round == 1 {
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{packages, restored}}
		}
		return compiles(asked)
	}, dotnet("app", "App", true), dotnet("lib", "Lib", false))
	grid, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("app", "evaluate/restored"): evaluatedOf("{}")})
	if err != nil || len(grid.rounds) != 2 {
		t.Fatalf("%v, evaluated %v, want two rounds", err, grid.labelled())
	}
	if first := grid.rounds[0][0]; slices.Contains(first.Needs, label("app", "fetch/packages")) {
		t.Errorf("the control: the first evaluation needs %v, and the Plan's fetch was not yet declared", first.Needs)
	}
	if second := grid.rounds[1][0]; second.Label != label("app", "evaluate/restored") || !slices.Contains(second.Needs, label("app", "fetch/packages")) {
		t.Errorf("the second round ran %s, needing %v; want the restored evaluation, after the fetch its Plan declared", second.Label, second.Needs)
	}
}

// What a Plan says of the workspace is held to what its evaluation was
// seen to read and to what its plugin says its Plan provides: a
// requirement of a project whose manifest no evaluation covering this
// one read is refused by name, as is a coordinate of an ecosystem the
// plugin does not say its Plan provides. The controls are the same Plan
// where the evaluation read the lib's project file, and providing nuget.
func TestWhatAPlanSaysOfTheWorkspaceIsHeldToWhatItsEvaluationSaw(t *testing.T) {
	blind := evaluatedOf("{}")
	blind.Touched = slices.DeleteFunc(slices.Clone(blind.Touched), func(file string) bool { return file == "lib/lib.csproj" })
	for name, c := range map[string]struct {
		left   Evaluated
		answer *pluginv1.PlanResponse
		says   string
	}{
		"a project it did not see":      {blind, &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, Requires: needs(requires("app", "Lib", false))}, "lib"},
		"another ecosystem":             {evaluatedOf("{}"), &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, Provides: &pluginv1.Provisions{Provisions: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "npm", Name: "app"}}}}}, "npm"},
		"the control: a project it saw": {evaluatedOf("{}"), &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, Requires: needs(requires("app", "Lib", false))}, ""},
		"the control: nuget":            {evaluatedOf("{}"), &pluginv1.PlanResponse{Actions: []*pluginv1.Action{compile("app", nil)}, Provides: &pluginv1.Provisions{Provisions: []*pluginv1.Provision{{Coordinate: coordinate("App.Real")}}}}, ""},
	} {
		out, fake, _ := evaluated(t, func(*pluginv1.PlanRequest) *pluginv1.PlanResponse { return c.answer }, dotnet("app", "App", true), built("lib", "Lib"))
		_, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): c.left})
		answeredAs(t, name, err, c.says)
	}
}

// The .git an action given the whole repository is staged with is made
// of the repository's: HEAD, the refs, packed-refs and the object store,
// with a config of [core] alone, the common directory of a worktree
// resolved, so a tool reads it as a plain checkout's; never its own
// config, hooks or logs, where credentials are. The control is a plain
// checkout's .git, staged the same way.
func TestTheGitAnActionIsGivenHoldsNoCredentials(t *testing.T) {
	store := map[string]string{
		"/r/.git/HEAD":                    "ref: refs/heads/main\n",
		"/r/.git/refs/heads/main":         "1111\n",
		"/r/.git/refs/heads/feature":      "2222\n",
		"/r/.git/packed-refs":             "3333 refs/tags/v1.0.0\n",
		"/r/.git/objects/11/11":           "commit",
		"/r/.git/config":                  "[credential]\n\thelper = store\n[remote \"origin\"]\n\turl = https://token@forge/r\n",
		"/r/.git/hooks/post-checkout":     "#!/bin/sh\n",
		"/r/.git/logs/HEAD":               "0000 1111 someone\n",
		"/r/.git/worktrees/app/HEAD":      "ref: refs/heads/feature\n",
		"/r/.git/worktrees/app/commondir": "../..\n",
		"/r/.git/worktrees/app/gitdir":    "/w/app/.git\n",
		"/w/app/.git":                     "gitdir: /r/.git/worktrees/app\n",
	}
	read := func(at string) ([]byte, bool) {
		content, there := store[at]
		return []byte(content), there
	}
	list := func(directory string) []string {
		var beneath []string
		for at := range store {
			if strings.HasPrefix(at, directory+"/") {
				beneath = append(beneath, at)
			}
		}
		slices.Sort(beneath)
		return beneath
	}
	for name, c := range map[string]struct {
		dotgit, head string
	}{
		"a worktree":                    {"/w/app/.git", "ref: refs/heads/feature\n"},
		"the control: a plain checkout": {"/r/.git", "ref: refs/heads/main\n"},
	} {
		staged, err := gitFor(c.dotgit, read, list)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if string(staged[".git/HEAD"]) != c.head || string(staged[".git/refs/heads/feature"]) != "2222\n" || string(staged[".git/packed-refs"]) == "" || string(staged[".git/objects/11/11"]) != "commit" {
			t.Errorf("%s: staged %v, want its HEAD, the refs, packed-refs and the objects of the common directory", name, keysOf(staged))
		}
		if config := string(staged[".git/config"]); config == "" || strings.Contains(config, "credential") || strings.Contains(config, "token") || !strings.Contains(config, "[core]") {
			t.Errorf("%s: the config given is %q, want [core] alone", name, config)
		}
		for at := range staged {
			if strings.HasPrefix(at, ".git/hooks/") || strings.HasPrefix(at, ".git/logs/") || strings.HasPrefix(at, ".git/worktrees/") || at == ".git/commondir" || at == ".git/gitdir" {
				t.Errorf("%s: %s is given", name, at)
			}
		}
	}
}

// keysOf are the paths of what was staged, sorted.
func keysOf(staged map[string][]byte) []string {
	out := make([]string, 0, len(staged))
	for at := range staged {
		out = append(out, at)
	}
	slices.Sort(out)
	return out
}

// A build evaluates the projects it was pointed at, then the projects
// they need, as their Plans say, round by round until nothing new is
// reached, and no other: an evaluation that fails where no target
// reaches it fails nothing. One that fails where it is reached fails the
// build, naming its project; so does a target's own.
func TestABuildEvaluatesWhatItReachesAndNothingElse(t *testing.T) {
	failed := Evaluated{Failed: errors.New("MSB4025: the project file could not be loaded")}
	for name, c := range map[string]struct {
		targets []string
		needs   string
		rounds  [][]model.Label
		fails   string
	}{
		"the target and what it needs": {[]string{"app/"}, "Lib", [][]model.Label{{label("app", "evaluate")}, {label("lib", "evaluate")}}, ""},
		"a broken project reached":     {[]string{"app/"}, "Broken", [][]model.Label{{label("app", "evaluate")}, {label("broken", "evaluate")}}, "broken"},
		"the control: a broken target": {[]string{"broken/"}, "", [][]model.Label{{label("broken", "evaluate")}}, "broken"},
	} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compiles(asked)
			if asked.GetRoot() == "app" && c.needs != "" {
				answer.Requires = needs(requires("app", c.needs, false))
			}
			return answer
		}, dotnet("app", "App", true), dotnet("lib", "Lib", true), dotnet("broken", "Broken", true))
		grid := &leaving{left: map[model.Label]Evaluated{
			label("app", "evaluate"):    evaluatedOf("{}"),
			label("lib", "evaluate"):    evaluatedOf("{}"),
			label("broken", "evaluate"): failed,
		}}
		err := planned(t.Context(), nil, nil, fake, &out, c.targets, grid.run)
		if !slices.EqualFunc(grid.labelled(), c.rounds, slices.Equal) {
			t.Errorf("%s: evaluated %v, want %v", name, grid.labelled(), c.rounds)
		}
		switch {
		case c.fails == "" && err != nil:
			t.Errorf("%s: failed: %v", name, err)
		case c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)):
			t.Errorf("%s: %v, want the build failed naming %s", name, err, c.fails)
		}
	}
}

// An evaluation that leaves more than EvaluatedAtMost, which a plugin
// reads whole through the host, fails the build, naming its project and
// how much it may leave, before Plan is asked; nothing is cut. The
// control is one that leaves exactly as much.
func TestAnEvaluationThatLeavesTooMuchFailsByName(t *testing.T) {
	for _, size := range []int{EvaluatedAtMost, EvaluatedAtMost + 1} {
		out, fake, asked := evaluated(t, compiles, dotnet("app", "App", true))
		left := evaluatedOf("")
		left.Content, left.SHA256 = bytes.Repeat([]byte("x"), size), strings.Repeat("a", 64)
		_, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): left})
		if size == EvaluatedAtMost {
			if err != nil || len(*asked) != 1 {
				t.Errorf("the control: an evaluation of %d bytes: %v, Plan asked %d times", size, err, len(*asked))
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "app") || !strings.Contains(err.Error(), "64 MiB") || len(*asked) != 0 {
			t.Errorf("an evaluation of %d bytes: %v, Plan asked %d times; want it refused naming app and 64 MiB, and Plan asked nothing", size, err, len(*asked))
		}
	}
}

// A directory an evaluation excludes leaves out only what version
// control does not track beneath it: a stale, untracked build is left
// out, and a tracked file there is source, given as any other. Where
// what is tracked cannot be told, as of an archive, the excluded
// directories are left out whole. The control is the same workspace
// with nothing excluded, where both are given.
func TestAnExcludedDirectoryLeavesOutOnlyWhatIsNotTracked(t *testing.T) {
	for name, c := range map[string]struct {
		src     Source
		exclude bool
		given   map[string]bool
		refused bool
	}{
		"app/bin excluded":               {workspaceOf(map[string]string{"app/bin/Keep.props": "<Project/>\n"}), true, map[string]bool{"app/bin/Keep.props": true, "app/bin/App.dll": false}, false},
		"what is tracked cannot be told": {workspaceOf(map[string]string{"app/bin/Keep.props": "<Project/>\n"}).counted, true, map[string]bool{"app/bin/Keep.props": false, "app/bin/App.dll": false}, false},
		"the control: nothing excluded":  {workspaceOf(map[string]string{"app/bin/Keep.props": "<Project/>\n"}), false, map[string]bool{"app/bin/Keep.props": true, "app/bin/App.dll": true}, false},
	} {
		app := dotnet("app", "App", true)
		if !c.exclude {
			app.Actions[1].Inputs[0] = whole()
		}
		out, _, _, err := evaluatedIn(t, c.src, compiles, map[string][]*pluginv1.Project{evaluating: {app}})
		if c.refused {
			if err == nil || !strings.Contains(err.Error(), "tracked") {
				t.Errorf("%s: %v, want it refused, naming the repository", name, err)
			}
			continue
		}
		if err != nil || len(out.Evaluations) != 1 {
			t.Errorf("%s: not evaluated: %v", name, err)
			continue
		}
		for file, want := range c.given {
			if got := given(out.Evaluations[0], file); got != want {
				t.Errorf("%s: the evaluation is given %s: %v, want %v", name, file, got, want)
			}
		}
	}
}

// What a Plan says its project's actions leave is excluded from what its
// evaluation is given too, by the same rule: where that held an
// untracked file the evaluation was given, the evaluation is run again
// without it, until nothing more is left out, and a tracked file there
// stays source. The control is a Plan whose actions leave only what was
// excluded already, evaluated once.
func TestAnEvaluationIsRunAgainWithoutWhatItsPlansActionsLeave(t *testing.T) {
	for name, c := range map[string]struct {
		leaves string
		rounds int
	}{
		"out/, which held a stale build": {"out/", 2},
		"the control: bin/, excluded":    {"bin/", 1},
	} {
		out, fake, _, err := evaluatedIn(t, workspaceOf(map[string]string{"app/out/Keep.props": "<Project/>\n"}), func(*pluginv1.PlanRequest) *pluginv1.PlanResponse {
			action := compile("app", nil)
			action.Outputs = []*pluginv1.Output{{Path: c.leaves}}
			return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{action}}
		}, map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true)}})
		if err != nil {
			t.Fatalf("%s: not evaluated: %v", name, err)
		}
		grid, err := plansApp(t, fake, &out, map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}")})
		if err != nil || len(grid.rounds) != c.rounds {
			t.Errorf("%s: %v, evaluated %v, want %d rounds", name, err, grid.labelled(), c.rounds)
			continue
		}
		last := grid.rounds[len(grid.rounds)-1][0]
		if given(last, "app/out/stale.dll") == (c.rounds == 2) {
			t.Errorf("%s: the last evaluation is given app/out/stale.dll: %v", name, given(last, "app/out/stale.dll"))
		}
		if !given(last, "app/out/Keep.props") {
			t.Errorf("%s: the last evaluation is not given app/out/Keep.props, which version control tracks", name)
		}
	}
}

// A query of the whole graph evaluates every project, lists one whose
// evaluation failed with why, and answers the rest: the app is planned,
// and the broken project is kept with its tool's words. What the app
// needs that the broken project might provide is said to be unresolved
// for that reason, and is neither provided nor from outside. The control
// is a workspace whose evaluations all pass, where the broken project
// provides it.
func TestAQueryOfTheWholeGraphListsAProjectWhoseEvaluationFailed(t *testing.T) {
	for name, broken := range map[string]bool{"one broken": true, "the control: none broken": false} {
		out, fake, _ := evaluated(t, func(asked *pluginv1.PlanRequest) *pluginv1.PlanResponse {
			answer := compiles(asked)
			switch asked.GetRoot() {
			case "app":
				answer.Requires = needs(requires("app", "Broken", false))
			case "broken":
				answer.Provides = &pluginv1.Provisions{Provisions: []*pluginv1.Provision{{Coordinate: coordinate("Broken")}}}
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
		why, unplanned := out.Unplanned["broken"]
		if unplanned != broken || (broken && !strings.Contains(why, "MSB4025")) {
			t.Errorf("%s: unplanned %v, want broken listed with why: %v", name, out.Unplanned, broken)
		}
		app := slices.IndexFunc(out.Projects, func(p graph.Project) bool { return p.Root == "app" })
		need := slices.IndexFunc(out.Projects[app].Requires, func(r graph.Requirement) bool { return r.Coordinate.Name == "Broken" })
		if need < 0 {
			t.Errorf("%s: the app's requirements are %v, want what its Plan said", name, out.Projects[app].Requires)
			continue
		}
		_, provided := out.Graph.ProvidedBy(out.Projects[app].Requires[need].Coordinate)
		unresolved := out.Projects[app].Requires[need].Unresolved
		if broken == provided || broken != strings.Contains(unresolved, "broken") {
			t.Errorf("%s: what the app needs is provided %v, unresolved %q", name, provided, unresolved)
		}
	}
}

// rootTelling answers Analyze as planning does, keeping each request.
type rootTelling struct {
	planning
	mu       *sync.Mutex
	analyzed *[]*pluginv1.AnalyzeRequest
}

func (a rootTelling) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	if asked, is := request.(*pluginv1.AnalyzeRequest); is {
		a.mu.Lock()
		*a.analyzed = append(*a.analyzed, asked)
		a.mu.Unlock()
	}
	return a.planning.askObserved(ctx, plugin, view, method, request, response)
}

func (a rootTelling) ask(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, error) {
	again, _, err := a.askObserved(ctx, plugin, view, method, request, response)
	return again, err
}

// Every plugin is told the one root an action of the grid held to one
// runs at, and the temporary directory such an action has, from Analyze
// on, as its Plan is: what it declares names the root where its tool
// needs where it runs. The control is an evaluation told none, as where
// nothing runs on a grid, whose Analyze is told none.
func TestEveryPluginIsToldTheRootFromAnalyzeOn(t *testing.T) {
	const root, temporary = "/slot/build/action/root", "/tmp/frontseat-root"
	for name, c := range map[string]struct{ root, temporary string }{
		"told the root":             {root, temporary},
		"the control: told no root": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			analyzed := &[]*pluginv1.AnalyzeRequest{}
			fake := rootTelling{planning: planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true)}}, asked: &[]*pluginv1.PlanRequest{}}, mu: &sync.Mutex{}, analyzed: analyzed}
			plugins := []*pluginhost.Plugin{{Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}}}}
			out, err := evaluate(t.Context(), workspaceOf(nil), plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, c.root, c.temporary)
			if err != nil {
				t.Fatal(err)
			}
			if len(*analyzed) == 0 {
				t.Fatal("Analyze was asked nothing")
			}
			for _, request := range *analyzed {
				if got := request.GetContext(); got.GetRoot() != c.root || got.GetTemporary() != c.temporary {
					t.Errorf("Analyze of %v was told the root %q and the temporary directory %q, want %q and %q", request.GetRoots(), got.GetRoot(), got.GetTemporary(), c.root, c.temporary)
				}
			}
			if out.Root != c.root || out.Temporary != c.temporary {
				t.Errorf("the evaluation holds the root %q and %q, want %q and %q, which its Plans are told", out.Root, out.Temporary, c.root, c.temporary)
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
	plugins := []*pluginhost.Plugin{{Description: &pluginv1.DescribeResponse{Name: evaluating, Interests: []string{"**/*.csproj"}, PlanProvides: []string{"nuget"}}}}
	fake := planning{asking: &Answers{}, projects: map[string][]*pluginv1.Project{evaluating: {dotnet("app", "App", true)}}, plan: running, asked: &[]*pluginv1.PlanRequest{}}
	grid := &leaving{left: map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf(said)}}
	ran := func(_ context.Context, _ Source, _, evaluations []plan.Action) map[model.Label]Evaluated {
		return grid.run(t.Context(), evaluations)
	}
	const program = "//app:" + evaluating + ".run/app"
	for name, targets := range map[string][]string{"a run of the program": {program}, "a release, of the whole workspace": nil} {
		t.Run(name, func(t *testing.T) {
			out, err := plannedWhole(t.Context(), workspaceOf(nil), plugins, fake, typev1.Profile_PROFILE_DEVELOPMENT, nil, "/slot/build/action/root", "/tmp/frontseat-root", ran, targets)
			if err != nil {
				t.Fatalf("what a run and a release work on was not planned: %v", err)
			}
			needed, _, err := plan.Program(out.Actions, program)
			if err != nil {
				t.Fatalf("the program the Plan declares is not there to run: %v", err)
			}
			if !slices.Contains(labels(needed), label("app", "compile")) {
				t.Errorf("the program needs %v, want the compile the Plan declares", labels(needed))
			}
		})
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
