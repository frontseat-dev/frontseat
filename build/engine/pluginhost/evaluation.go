package pluginhost

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// EvaluationReadAtMost is the most bytes of what an evaluation left a
// plugin takes in one read (HostService.ReadEvaluation), and
// EvaluationAtMost the most an evaluation may leave: a plugin reads it in
// runs, as a module has 256 MiB of memory in all.
const (
	EvaluationReadAtMost = 4 << 20
	EvaluationAtMost     = 64 << 20
)

// IsEvaluation reports whether an action asks its project's own tool what
// the project is made of (pluginv1.Evaluate).
func IsEvaluation(action *pluginv1.Action) bool { return action.GetEvaluate() != nil }

// WholeRepositoryOf is the input of an action that selects the whole of
// its repository, or nil where it names none.
func WholeRepositoryOf(action *pluginv1.Action) *pluginv1.WholeRepository {
	for _, input := range action.GetInputs() {
		if whole := input.GetRepository(); whole != nil {
			return whole
		}
	}
	return nil
}

// plainDirectoryOf reports whether a directory of the repository is
// written plainly: relative, one spelling, and no pattern.
func plainDirectoryOf(directory string) bool {
	return pattern.Local(directory) && path.Clean(directory) == directory && !strings.ContainsAny(directory, "*?[]{}!\\")
}

// checkObserved holds what an action says of being kept by what it is
// seen to touch, and of the whole repository, which only such an action
// is given: a fetch and a shared fetch reach the network, which is no
// file, and a program and what publishes run where the daemon is. A
// fetch reads its lock and what restoring from it reads, never the whole
// repository.
func checkObserved(action *pluginv1.Action) error {
	n := action.GetName()
	if action.GetObserved() {
		switch action.GetKind().(type) {
		case *pluginv1.Action_Fetch:
			return fmt.Errorf("the action %s is observed, and is a fetch: the network is no file", n)
		case *pluginv1.Action_SharedFetch:
			return fmt.Errorf("the action %s is observed, and is a shared fetch: the network is no file", n)
		case *pluginv1.Action_Program:
			return fmt.Errorf("the action %s is observed, and is a program to run: it runs where the daemon is", n)
		case *pluginv1.Action_Publish:
			return fmt.Errorf("the action %s is observed, and publishes: it runs where the daemon is", n)
		}
	}
	what := "the action " + n
	if IsEvaluation(action) {
		what = "the evaluation " + n
	}
	given := 0
	for _, input := range action.GetInputs() {
		whole := input.GetRepository()
		if whole == nil {
			continue
		}
		given++
		switch {
		case given > 1:
			return fmt.Errorf("%s is given the whole repository twice", what)
		case action.GetFetch() != nil || action.GetSharedFetch() != nil:
			return fmt.Errorf("the action %s is given the whole repository: a fetch reads its lock and what restoring from it reads", n)
		case !action.GetObserved() && !IsEvaluation(action):
			return fmt.Errorf("the action %s is given the whole repository and is not observed", n)
		}
		seen := map[string]bool{}
		for _, excluded := range whole.GetExclude() {
			if !plainDirectoryOf(excluded) {
				return fmt.Errorf("%s excludes %q, which is no directory of the repository written plainly", what, excluded)
			}
			if seen[excluded] {
				return fmt.Errorf("%s excludes %q twice", what, excluded)
			}
			seen[excluded] = true
		}
	}
	return nil
}

// checkEvaluation holds an evaluation to what one is: given the whole
// repository and what a fetch of its project left, and nothing else
// another action leaves nor anything its project is handed; leaving one
// file beneath its project that it is sure to leave, or what it prints,
// for its own project, and one for each other project it covers, each
// covered once. Whether a covered project is one the plugin found is
// known once every project of the repository is (evaluate).
func checkEvaluation(project *pluginv1.Project, action *pluginv1.Action) error {
	n := action.GetName()
	what := "the evaluation " + n
	evaluate := action.GetEvaluate()
	given := false
	for _, input := range action.GetInputs() {
		switch kind := input.GetKind().(type) {
		case *pluginv1.Input_Repository:
			given = true
		case *pluginv1.Input_Dependency:
			return fmt.Errorf("%s reads what its project is handed: an evaluation is given the repository and what a fetch left", what)
		case *pluginv1.Input_Output:
			if leaver := leaverOf(project, kind.Output); leaver != nil && leaver.GetFetch() == nil && leaver.GetSharedFetch() == nil {
				return fmt.Errorf("%s reads what %s leaves: an evaluation is given the repository and what a fetch left", what, leaver.GetName())
			}
		}
	}
	if !given {
		return fmt.Errorf("%s is not given the whole repository: a tool that evaluates a project reads wherever its files lead", what)
	}
	for _, output := range action.GetOutputs() {
		at := output.GetPath()
		switch {
		case strings.HasPrefix(at, "~/"):
			return fmt.Errorf("%s leaves %q in its home: it leaves files beneath its project", what, at)
		case strings.HasSuffix(at, "/"):
			return fmt.Errorf("%s leaves the directory %q: it leaves files", what, at)
		case output.GetOptional():
			return fmt.Errorf("%s may not leave %q: it is sure to leave each file it says", what, at)
		}
	}
	covered := map[string]bool{}
	byCover := map[string]bool{}
	for _, cover := range evaluate.GetCovers() {
		root := cover.GetRoot()
		switch {
		case !plainDirectoryOf(root):
			return fmt.Errorf("%s covers %q, which is no directory of the repository", what, root)
		case root == path.Clean(project.GetRoot()) || root == project.GetRoot():
			return fmt.Errorf("%s covers its own project %s", what, root)
		case covered[root]:
			return fmt.Errorf("%s covers %s twice", what, root)
		}
		covered[root] = true
	}
	for _, cover := range evaluate.GetCovers() {
		root := cover.GetRoot()
		switch {
		case !slices.ContainsFunc(action.GetOutputs(), func(o *pluginv1.Output) bool { return o.GetPath() == cover.GetOutput() }):
			return fmt.Errorf("%s covers %s with %q, which it does not leave", what, root, cover.GetOutput())
		case byCover[cover.GetOutput()]:
			return fmt.Errorf("%s leaves %q for more than one project it covers", what, cover.GetOutput())
		}
		byCover[cover.GetOutput()] = true
	}
	own := 0
	for _, output := range action.GetOutputs() {
		if !byCover[output.GetPath()] {
			own++
		}
	}
	switch {
	case evaluate.GetStdout() && own > 0:
		return fmt.Errorf("%s leaves what it prints for its project, and declares an output for it", what)
	case !evaluate.GetStdout() && own == 0:
		return fmt.Errorf("%s leaves nothing for its project", what)
	case own > 1:
		return fmt.Errorf("%s leaves more than one file for its project: one is read by its Plan", what)
	}
	return nil
}

// EvaluationLeaves is the output an evaluation leaves for its own
// project: its one output no project it covers is left, or "" where it
// leaves what it prints.
func EvaluationLeaves(action *pluginv1.Action) string {
	if action.GetEvaluate().GetStdout() {
		return ""
	}
	for _, output := range action.GetOutputs() {
		if !slices.ContainsFunc(action.GetEvaluate().GetCovers(), func(c *pluginv1.Coverage) bool { return c.GetOutput() == output.GetPath() }) {
			return output.GetPath()
		}
	}
	return ""
}

// leaverOf is the action of a project an input that names what an action
// left names: the action of that name, or the one that leaves that place.
func leaverOf(project *pluginv1.Project, named string) *pluginv1.Action {
	place := strings.TrimSuffix(named, "/")
	for _, action := range project.GetActions() {
		if action.GetName() == place {
			return action
		}
	}
	for _, action := range project.GetActions() {
		for _, output := range action.GetOutputs() {
			if strings.TrimSuffix(output.GetPath(), "/") == place {
				return action
			}
		}
	}
	return nil
}

// checkAnalyzedRequirements holds what Analyze says a project needs to
// what Analyze may say: that a requirement is direct is a Plan's to say,
// which says each of its closure, direct or not.
func checkAnalyzedRequirements(project *pluginv1.Project) error {
	for _, requirement := range project.GetRequires() {
		if requirement.GetDirect() {
			return fmt.Errorf("it requires %s, and says it is direct: that is a Plan's to say", requirement.GetCoordinate().GetName())
		}
	}
	return nil
}

// CheckPlan holds a Plan answer to the contract, for the project Analyze
// found that it was asked of, and returns the project as it then is:
// Analyze's, with the Plan's actions added and, where the Plan says them,
// its requirements and what it provides in place of Analyze's. Each
// action is held as one Analyze declares is; one of a name the project
// has already, a shared fetch and what publishes are refused, and so is
// a path that is absolute, where one is read or left. What it provides
// of an ecosystem its plugin does not say its Plan provides
// (planProvides) is refused. Which projects of the workspace it may
// name, and which further evaluations it may declare, are held where
// the workspace is known (evaluate).
func CheckPlan(plugin string, planProvides []string, analyzed *pluginv1.Project, answer *pluginv1.PlanResponse) (*pluginv1.Project, error) {
	at := analyzed.GetRoot()
	if at == "" {
		at = "at the repository's root"
	}
	wrong := func(format string, args ...any) error {
		return fmt.Errorf("plugin %s: the Plan of project %s: %s", plugin, at, fmt.Sprintf(format, args...))
	}
	for _, action := range answer.GetActions() {
		switch {
		case action.GetSharedFetch() != nil:
			return nil, wrong("the action %s is a shared fetch: a Plan declares none, as the repository's lock says them", action.GetName())
		case action.GetPublish() != nil:
			return nil, wrong("the action %s publishes: a Plan's actions may not publish", action.GetName())
		}
	}
	for _, provision := range answer.GetProvides().GetProvisions() {
		if ecosystem := provision.GetCoordinate().GetEcosystem(); !slices.Contains(planProvides, ecosystem) {
			return nil, wrong("it provides %s of %s, an ecosystem plugin %s does not say its Plan provides (plan_provides)", provision.GetCoordinate().GetName(), ecosystem, plugin)
		}
	}
	// What a Plan's action reads above its project, as a fetch reads the
	// project files restoring reads, is held as a pattern of where it
	// leads; the rest as any action's inputs are.
	checked, cloned := answer.GetActions(), false
	for i, action := range answer.GetActions() {
		for j, input := range action.GetInputs() {
			selection := input.GetSource()
			if !strings.HasPrefix(selection, "../") {
				continue
			}
			_, rest, ok := Above(analyzed.GetRoot(), selection)
			if !ok {
				return nil, wrong("the action %s reads %q, which is not a pattern of files of the repository", action.GetName(), selection)
			}
			if !cloned {
				checked, cloned = make([]*pluginv1.Action, len(answer.GetActions())), true
				for k, each := range answer.GetActions() {
					checked[k] = proto.CloneOf(each)
				}
			}
			checked[i].Inputs[j] = SourceInput(rest)
		}
	}
	held := &pluginv1.Project{
		Root: analyzed.GetRoot(), Kind: analyzed.GetKind(), Name: analyzed.GetName(), Manifest: analyzed.GetManifest(),
		InputSets: analyzed.GetInputSets(), GeneratedSources: analyzed.GetGeneratedSources(), WorkspaceFiles: analyzed.GetWorkspaceFiles(),
		Provides: analyzed.GetProvides(), Requires: analyzed.GetRequires(), AlwaysArranged: analyzed.GetAlwaysArranged(),
		Actions: append(slices.Clip(analyzed.GetActions()), checked...),
	}
	merged := &pluginv1.Project{
		Root: analyzed.GetRoot(), Kind: analyzed.GetKind(), Name: analyzed.GetName(), Manifest: analyzed.GetManifest(),
		InputSets: analyzed.GetInputSets(), GeneratedSources: analyzed.GetGeneratedSources(), WorkspaceFiles: analyzed.GetWorkspaceFiles(),
		Provides: analyzed.GetProvides(), Requires: analyzed.GetRequires(), AlwaysArranged: analyzed.GetAlwaysArranged(),
	}
	merged.Actions = append(slices.Clip(analyzed.GetActions()), answer.GetActions()...)
	if answer.GetRequires() != nil {
		merged.Requires = answer.GetRequires().GetRequirements()
	}
	if answer.GetProvides() != nil {
		merged.Provides = answer.GetProvides().GetProvisions()
	}
	held.Requires, held.Provides = merged.GetRequires(), merged.GetProvides()
	if err := checkProject(plugin, analyzed.GetRoot(), held, map[string]bool{}); err != nil {
		return nil, wrong("%v", err)
	}
	return merged, nil
}

// Above reads a pattern a Plan's action writes of files above its
// project (root): one or more "../", and a pattern of files beneath
// where they lead, which is within the repository. It returns where they
// lead, relative to the repository ("" for its root), and the pattern.
func Above(root, selection string) (directory, rest string, ok bool) {
	up := 0
	rest = selection
	for strings.HasPrefix(rest, "../") {
		rest, up = rest[len("../"):], up+1
	}
	depth := 0
	if clean := path.Clean(root); clean != "." && clean != "" {
		depth = strings.Count(clean, "/") + 1
	}
	if up == 0 || up > depth || !pattern.Valid(rest) || strings.HasPrefix(rest, "!") {
		return "", "", false
	}
	directory = path.Clean(path.Join(root, strings.Repeat("../", up)))
	if directory == "." {
		directory = ""
	}
	return directory, rest, true
}
