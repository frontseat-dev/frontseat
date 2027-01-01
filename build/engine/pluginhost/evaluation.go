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

// checkWholeRepository holds who is given the whole repository: an
// action that reaches no network, which is kept by what its tool is seen
// to read of it, and only once. A fetch and a shared fetch reach the
// network, which is no file, and read their lock and what restoring
// from it reads; a program and what publishes run where the daemon is,
// where nothing is seen.
func checkWholeRepository(action *pluginv1.Action) error {
	n := action.GetName()
	// Named only where something is refused: most actions are given no
	// whole repository, and nothing is made to look at them.
	what := func() string {
		if IsEvaluation(action) {
			return "the evaluation " + n
		}
		return "the action " + n
	}
	given := 0
	for _, input := range action.GetInputs() {
		if input.GetRepository() == nil {
			continue
		}
		given++
		switch {
		case given > 1:
			return fmt.Errorf("%s is given the whole repository twice", what())
		case action.GetFetch() != nil || action.GetSharedFetch() != nil:
			return fmt.Errorf("the action %s is given the whole repository: a fetch reads its lock and what restoring from it reads", n)
		case action.GetProgram() != nil:
			return fmt.Errorf("the action %s is given the whole repository, and is a program to run: it runs where the daemon is, where nothing sees what it reads", n)
		case action.GetPublish() != nil:
			return fmt.Errorf("the action %s is given the whole repository, and publishes: it runs where the daemon is, where nothing sees what it reads", n)
		}
		// What it says it reads of it is a pattern of the repository's
		// files, as a source is of the project's.
		selection := input.GetRepository()
		if selection.GetOnlyReads() && !slices.ContainsFunc(selection.GetReads(), func(p string) bool { return !strings.HasPrefix(p, "!") }) {
			return fmt.Errorf("%s: only_reads requires a positive repository pattern", what())
		}
		for i, read := range selection.GetReads() {
			if !pattern.Valid(read) {
				return fmt.Errorf("%s says it reads of the whole repository what is no pattern of its files (entry %d of its reads)", what(), i+1)
			}
		}
	}
	return nil
}

// checkExcerpts holds who is given files as their excerpt (Excerpt):
// an evaluation and a build, which are kept by what their tool reads of
// what they are given, and no other, as a test reads what it is given
// whole; and the patterns of the whole repository's excerpt are each a
// pattern of a source.
func checkExcerpts(project *pluginv1.Project, action *pluginv1.Action) error {
	if repo := WholeRepositoryOf(action); repo != nil {
		if err := checkReductions("the action "+action.GetName(), repo.GetExcerpted(), repo.GetPlaceholders()); err != nil {
			return err
		}
	}
	if _, build := action.GetKind().(*pluginv1.Action_Build); build || action.GetKind() == nil || IsEvaluation(action) {
		return nil
	}
	sets := make(map[string]*pluginv1.InputSet, len(project.GetInputSets()))
	for _, set := range project.GetInputSets() {
		sets[set.GetName()] = set
	}
	var excerpts func(inputs []*pluginv1.Input, within []string) bool
	excerpts = func(inputs []*pluginv1.Input, within []string) bool {
		for _, input := range inputs {
			if len(input.GetDependency().GetExcerpted())+len(input.GetRepository().GetExcerpted())+len(input.GetRepository().GetPlaceholders()) > 0 {
				return true
			}
			name := input.GetInputSet()
			if name == "" || slices.Contains(within, name) {
				continue
			}
			if set := sets[name]; len(set.GetExcerpted())+len(set.GetPlaceholders()) > 0 || excerpts(set.GetInputs(), append(within, name)) {
				return true
			}
		}
		return false
	}
	if !excerpts(action.GetInputs(), nil) {
		return nil
	}
	return fmt.Errorf("the action %s is given files as their excerpt, which only an evaluation and a build are given", action.GetName())
}

// checkEvaluation holds an evaluation to what one is: given the whole
// repository or its project's own directory (source patterns of it,
// which select nothing of a project of its plugin nested in it: that is
// held where the workspace's projects are known, evaluate), what a fetch
// of its project left and what one coordinate its project requires
// hands, and nothing else another action leaves;
// saying what its own project is made of where its result is (a file
// beneath its project that is none of its outputs, or its standard
// output), and leaving one file beneath its project for each other
// project it covers, each covered once, and nothing else.
// Whether a covered project is one the plugin found is known once every
// project of the repository is (evaluate).
func checkEvaluation(project *pluginv1.Project, action *pluginv1.Action) error {
	n := action.GetName()
	what := "the evaluation " + n
	evaluate := action.GetEvaluate()
	for i, name := range evaluate.GetWhenSelected() {
		if slices.Contains(evaluate.GetWhenSelected()[:i], name) {
			return fmt.Errorf("%s repeats selected action %q", what, name)
		}
		if !slices.ContainsFunc(project.GetActions(), func(candidate *pluginv1.Action) bool {
			return candidate.GetName() == name && (candidate.GetBuild() != nil || candidate.GetPackage() != nil)
		}) {
			return fmt.Errorf("%s requires selection of %q, which is not a build or package action of its project", what, name)
		}
	}
	given := false
	for _, input := range action.GetInputs() {
		switch kind := input.GetKind().(type) {
		case *pluginv1.Input_Repository, *pluginv1.Input_Source, *pluginv1.Input_SourceAll, *pluginv1.Input_InputSet:
			given = true
		case *pluginv1.Input_Dependency:
			// What a provider built before planning hands (Evaluate), by
			// one coordinate: which provider it is the host knows once
			// every project is found.
			if kind.Dependency.GetCoordinate() == nil {
				return fmt.Errorf("%s reads all its project is handed: an evaluation is handed what one coordinate its project requires names", what)
			}
		case *pluginv1.Input_Output:
			if leaver := leaverOf(project, kind.Output); leaver != nil && leaver.GetFetch() == nil && leaver.GetSharedFetch() == nil {
				return fmt.Errorf("%s reads what %s leaves: an evaluation is given the repository and what a fetch left", what, leaver.GetName())
			}
		case *pluginv1.Input_Export:
			return fmt.Errorf("%s reads what %s exports: an evaluation is given the repository and what a fetch left", what, kind.Export.GetAction())
		}
	}
	if evaluate.GetResult() == nil {
		return fmt.Errorf("%s says nowhere its result is: a file it writes, or its standard output", what)
	}
	if err := checkResultSource(func() string { return what + "'s result" }, action, evaluate.GetResult()); err != nil {
		return err
	}
	if err := checkEvaluationDirectory(what, action); err != nil {
		return err
	}
	if !given {
		return fmt.Errorf("%s is given neither the whole repository nor its project's own directory: a tool that evaluates a project reads its files", what)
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
	// What it leaves is for the projects it covers: what it says of its
	// own is its result, which is none of its outputs (checkResultSource).
	for _, output := range action.GetOutputs() {
		if !byCover[output.GetPath()] {
			return fmt.Errorf("%s leaves %q, which is for no project it covers: what it says of its own project is its result", what, output.GetPath())
		}
	}
	return nil
}

// handing is what a project provides, as Analyze said it, with the
// files a Plan that keeps it hands over beside each provision
// (KeepInterface.files), which are held where the project's are
// (checkProject). A coordinate the project does not provide is refused.
func handing(provides []*pluginv1.Provision, files []*pluginv1.HandedFiles) ([]*pluginv1.Provision, error) {
	if len(files) == 0 {
		return provides, nil
	}
	provides = slices.Clone(provides)
	for _, handed := range files {
		at := slices.IndexFunc(provides, func(provide *pluginv1.Provision) bool {
			return provide.GetCoordinate().GetEcosystem() == handed.GetCoordinate().GetEcosystem() && provide.GetCoordinate().GetName() == handed.GetCoordinate().GetName()
		})
		if at < 0 {
			return nil, fmt.Errorf("it keeps what Analyze said and hands files over with %s:%s, which the project does not provide", handed.GetCoordinate().GetEcosystem(), handed.GetCoordinate().GetName())
		}
		provides[at] = proto.CloneOf(provides[at])
		provides[at].Files = append(provides[at].Files, handed.GetFiles()...)
	}
	return provides, nil
}

// leaverOf is the action of a project an input that names what an action
// left names: the action of that name, or the one that leaves that place,
// which is never a shared build, read by its name alone (plan.Resolve).
func leaverOf(project *pluginv1.Project, named string) *pluginv1.Action {
	place := strings.TrimSuffix(named, "/")
	for _, action := range project.GetActions() {
		if action.GetName() == place {
			return action
		}
	}
	for _, action := range project.GetActions() {
		if action.GetSharedBuild() != nil {
			continue
		}
		for _, output := range action.GetOutputs() {
			if strings.TrimSuffix(output.GetPath(), "/") == place {
				return action
			}
		}
	}
	return nil
}

// CheckPlan holds a Plan answer to the contract, for the project Analyze
// found that it was asked of, and returns the project as it then is:
// Analyze's, with the Plan's actions added, and what the Plan says of
// the project's interface (PlannedInterface): Analyze's requirements and
// what it provides, kept as they are; or the Plan's, in place of
// Analyze's, which are not taken, so that a Plan that replaces them with
// none provides and requires none. A Plan that says neither is refused.
// Shared actions follow the same checks as in Analyze.
// An action name already declared by the project and an absolute path
// for an input or output are refused. Which projects of the workspace
// it may name, and which further evaluations it may declare, are held
// where the workspace is known (evaluate).
func CheckPlan(plugin string, analyzed *pluginv1.Project, answer *pluginv1.PlanResponse) (*pluginv1.Project, error) {
	at := analyzed.GetRoot()
	if at == "" {
		at = "at the repository's root"
	}
	wrong := func(format string, args ...any) error {
		return fmt.Errorf("plugin %s: the Plan of project %s: %s", plugin, at, fmt.Sprintf(format, args...))
	}
	provides, requires := analyzed.GetProvides(), analyzed.GetRequires()
	switch choice := answer.GetPlannedInterface().GetChoice().(type) {
	case *pluginv1.PlannedInterface_Keep:
		var err error
		if provides, err = handing(provides, choice.Keep.GetFiles()); err != nil {
			return nil, wrong("%v", err)
		}
		if added := choice.Keep.GetProvides(); len(added) != 0 {
			coordinates := make(map[[2]string]bool, len(provides)+len(added))
			key := func(p *pluginv1.Provision) [2]string {
				c := p.GetCoordinate()
				return [2]string{c.GetEcosystem(), c.GetName()}
			}
			for _, provision := range provides {
				coordinates[key(provision)] = true
			}
			for _, provision := range added {
				c := key(provision)
				if coordinates[c] {
					return nil, wrong("a kept plan adds %s:%s, which this project already provides", c[0], c[1])
				}
				if provision.GetSources() != "" || len(provision.GetFiles()) != 0 || len(provision.GetArtifacts())+len(provision.GetExports()) == 0 {
					return nil, wrong("a provision added by a kept plan must hand only built artifacts or exports")
				}
				coordinates[c] = true
			}
			provides = append(slices.Clip(provides), added...)
		}
	case *pluginv1.PlannedInterface_Replace:
		provides, requires = choice.Replace.GetProvides(), choice.Replace.GetRequires()
	default:
		return nil, wrong("it says neither that it keeps what Analyze said the project provides and needs, nor what replaces it")
	}
	// What a Plan's action reads above its project, as a fetch reads the
	// project files restoring reads, is held as a pattern of where it
	// leads; the rest as any action's inputs are.
	checked, cloned := answer.GetActions(), false
	for i, action := range answer.GetActions() {
		if IsShared(action) {
			continue
		} // Already repository-relative. Never rebase "../".
		for j, input := range action.GetInputs() {
			selection := input.GetSource()
			if !strings.HasPrefix(selection, "../") {
				continue
			}
			// An evaluation is given the whole repository or its
			// project's own directory (Evaluate).
			if IsEvaluation(action) {
				return nil, wrong("the evaluation %s reads %q, above its project: an evaluation is given the whole repository or its project's own directory", action.GetName(), selection)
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
	merged := &pluginv1.Project{
		Root: analyzed.GetRoot(), Kind: analyzed.GetKind(), Name: analyzed.GetName(), Manifest: analyzed.GetManifest(),
		InputSets: analyzed.GetInputSets(), GeneratedSources: analyzed.GetGeneratedSources(), WorkspaceFiles: analyzed.GetWorkspaceFiles(),
		Provides: provides, Requires: requires, AlwaysArranged: analyzed.GetAlwaysArranged(),
	}
	merged.Actions = append(slices.Clip(analyzed.GetActions()), answer.GetActions()...)
	held := merged
	if cloned {
		held = proto.CloneOf(merged)
		held.Actions = append(slices.Clip(analyzed.GetActions()), checked...)
	}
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
