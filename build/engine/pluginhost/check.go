package pluginhost

import (
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"maps"
	"net/url"
	"slices"
	"strconv"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/frontseat-dev/frontseat/sdk/go/entity"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// checkDescription holds what a module says of itself to the contract.
func checkDescription(d *pluginv1.DescribeResponse) error {
	if !pattern.Name(d.GetName()) {
		return fmt.Errorf("the plugin's name %q is not lower-case [a-z0-9-]", d.GetName())
	}
	seenMetadata := map[string]bool{}
	for _, command := range d.GetMetadata() {
		file := command.GetFilename()
		valid := pattern.Name(command.GetTool())
		if command.GetEmbedded() != "" {
			valid = pattern.Name(command.Embedded) && command.Tool == "" && len(command.Arguments) == 0 && len(command.Environment) == 0
		}
		if !valid || !pattern.Valid(file) || pattern.Escaped(file) != file || strings.ContainsAny(file, "/\x00") || seenMetadata[file] {
			return fmt.Errorf("plugin %s has an invalid or duplicate metadata provider for %q", d.GetName(), file)
		}
		for _, arg := range command.GetArguments() {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("plugin %s metadata argument contains NUL", d.GetName())
			}
		}
		for name, value := range command.GetEnvironment() {
			if !testservice.Exportable(name) || hostSets(name) || strings.ContainsRune(value, 0) {
				return fmt.Errorf("plugin %s has invalid metadata environment variable %q", d.GetName(), name)
			}
		}
		seenMetadata[file] = true
	}
	// What it reads is said in the contract's pattern language, of files
	// beneath the repository's root, as an action's source inputs are.
	for _, interest := range slices.Concat(d.GetInterests(), d.GetCatalogInterests()) {
		if !pattern.Valid(interest) {
			return fmt.Errorf("plugin %s has an interest that is not a pattern of files beneath the repository", d.GetName())
		}
	}
	// What it generates source from is said as its interests are, and
	// only by a plugin that generates source.
	for _, configuration := range d.GetGeneratorConfigurations() {
		if !pattern.Valid(configuration) {
			return fmt.Errorf("plugin %s has a pattern of generator configurations that is not a pattern of files beneath the repository", d.GetName())
		}
	}
	if len(d.GetGeneratorConfigurations()) > 0 && !d.GetGeneratesSources() {
		return fmt.Errorf("plugin %s says what it generates source from, and does not generate sources", d.GetName())
	}
	// A plugin says which branching and versioning strategies it serves,
	// each by a name of its own.
	if roles := d.GetRelease(); roles != nil {
		if len(roles.GetBranchings()) == 0 && len(roles.GetVersionings()) == 0 {
			return fmt.Errorf("plugin %s says what it serves of releasing, and says none", d.GetName())
		}
		for _, of := range []struct {
			kind       string
			strategies []string
		}{{"branching", roles.GetBranchings()}, {"versioning", roles.GetVersionings()}} {
			kind, seen := of.kind, map[string]bool{}
			for _, strategy := range of.strategies {
				switch {
				case !pattern.Name(strategy):
					return fmt.Errorf("plugin %s serves the %s strategy %q, whose name is not lower-case [a-z0-9-]", d.GetName(), kind, strategy)
				case seen[strategy]:
					return fmt.Errorf("plugin %s serves the %s strategy %s twice", d.GetName(), kind, strategy)
				}
				seen[strategy] = true
			}
		}
	}
	// What it starts is named as an entity names it, each name once.
	services := map[string]bool{}
	for _, as := range d.GetServices() {
		if !pattern.Name(as) || services[as] {
			return fmt.Errorf("plugin %s says it starts %q: a name is lower-case [a-z0-9-], and is said once", d.GetName(), as)
		}
		services[as] = true
	}
	// What a repository sets is checked against the options a plugin
	// declares, so the declarations are checked first: each has a name
	// of its own and a default, whose kind is the kind it takes.
	declared := map[string]bool{}
	for _, option := range d.GetOptions() {
		switch {
		case !pattern.Name(option.GetName()):
			return fmt.Errorf("plugin %s declares the option %q, whose name is not lower-case [a-z0-9-]", d.GetName(), option.GetName())
		case declared[option.GetName()]:
			return fmt.Errorf("plugin %s declares the option %s twice", d.GetName(), option.GetName())
		case !valued(option.GetDefault()):
			return fmt.Errorf("plugin %s declares the option %s with no default: a default is a string, a bool, an int or a string list, and says the kind the option takes", d.GetName(), option.GetName())
		}
		declared[option.GetName()] = true
	}
	return nil
}

// valued reports whether a value is one of a kind an option takes.
func valued(value *typev1.OptionValue) bool {
	switch v := value.GetValue().(type) {
	case *typev1.OptionValue_StringValue, *typev1.OptionValue_BoolValue, *typev1.OptionValue_IntValue:
		return true
	case *typev1.OptionValue_StringListValue:
		return v.StringListValue != nil
	}
	return false
}

// CheckAnalysis holds an Analyze answer to the contract, for the roots
// that were asked about. The host checks; a plugin need not.
func CheckAnalysis(plugin string, roots []string, a *pluginv1.AnalyzeResponse) error {
	if len(roots) == 0 {
		roots = []string{""}
	}
	if len(a.GetAnalyses()) != len(roots) {
		return fmt.Errorf("plugin %s answered for %d roots and was asked about %d", plugin, len(a.GetAnalyses()), len(roots))
	}
	found := map[string]bool{}
	for i, analysis := range a.GetAnalyses() {
		if analysis.GetRoot() != roots[i] {
			return fmt.Errorf("plugin %s answered for the root %q where %q was asked", plugin, analysis.GetRoot(), roots[i])
		}
		for _, project := range analysis.GetProjects() {
			if err := checkProject(plugin, analysis.GetRoot(), project, found); err != nil {
				return err
			}
			for _, action := range project.GetActions() {
				if len(action.GetEvaluate().GetWhenSelected()) > 0 {
					return fmt.Errorf("plugin %s: only Plan can defer evaluation %q until action selection", plugin, action.GetName())
				}
			}
			// What files a project hands is known once its tool is asked:
			// only a Plan says them (Provision.files).
			for _, provide := range project.GetProvides() {
				if len(provide.GetFiles()) > 0 {
					return fmt.Errorf("plugin %s: project %s: Analyze says files it hands over with %s, which only a Plan says, as it keeps or replaces what it provides", plugin, project.GetRoot(), provide.GetCoordinate().GetName())
				}
			}
		}

	}
	return nil
}

// CheckCatalog validates the source holdings and relationships before they configure projects.
func CheckCatalog(plugin, root string, response *pluginv1.CatalogResponse) error {
	for _, entity := range response.GetEntities() {
		if err := checkEntity(root, entity); err != nil {
			return fmt.Errorf("plugin %s: %w", plugin, err)
		}
	}
	return nil
}

var relationName = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)

func checkEntity(root string, described *pluginv1.Entity) error {
	identity := func(ref *typev1.EntityRef) error {
		return (entity.Ref{Kind: ref.GetKind(), Namespace: ref.GetNamespace(), Name: ref.GetName()}).Validate()
	}
	if err := identity(described.GetRef()); err != nil {
		return err
	}
	manifest := described.GetManifest()
	if !pattern.Local(manifest) || path.Clean(manifest) != manifest || !beneath(root, manifest) || manifest == root || strings.ContainsAny(manifest, "\\\x00") {
		return fmt.Errorf("catalog manifest %q is not a file beneath %q", manifest, root)
	}
	wrong := func(format string, args ...any) error {
		return fmt.Errorf("the entity of %s: %s", manifest, fmt.Sprintf(format, args...))
	}
	seen := map[string]bool{}
	for _, at := range described.GetRoots() {
		switch {
		case seen[at]:
			return wrong("its root %q is said twice", at)
		case at == "." || at != "" && path.Clean(at) != at || strings.ContainsAny(at, "\\\x00"):
			return wrong("its root %q is not written plainly: the repository's root is the empty path, and any other has no \".\", \"..\" or empty part", at)
		case !beneath(root, at):
			return wrong("its root %q is not beneath %q, the root that was asked about", at, root)
		}
		seen[at] = true
	}
	for _, relation := range described.GetRelations() {
		if !relationName.MatchString(relation.GetType()) || !relationName.MatchString(relation.GetInverseType()) {
			return wrong("a relation's type and its inverse type are each lowerCamelCase, a lower-case letter and then letters and digits")
		}
		if err := identity(relation.GetTarget()); err != nil {
			return wrong("a relation's target: %v", err)
		}
	}
	return nil
}

// beneath reports whether a path is a directory or beneath it; the
// empty directory is the repository, which everything local is beneath.
func beneath(directory, at string) bool {
	if directory == "" {
		return at == "" || pattern.Local(at)
	}
	return at == directory || pattern.Local(at) && strings.HasPrefix(path.Clean(at)+"/", directory+"/")
}

// checkPatterns holds an input set to source patterns and nested sets.
func checkPatterns(what string, inputs []*pluginv1.Input, sets map[string]bool) error {
	for _, input := range inputs {
		if err := checkInput(what, input, sets); err != nil {
			return err
		}
		switch input.GetKind().(type) {
		case *pluginv1.Input_Source, *pluginv1.Input_SourceAll, *pluginv1.Input_InputSet:
		default:
			return fmt.Errorf("%s holds a produced or dependency input: a set is of source, and what an action left is named in an action's own inputs", what)
		}
	}
	return nil
}

// checkInput validates the explicit variant without interpreting its contents
// as another variant. Reference resolution belongs to the project and planner.
func checkInput(what string, input *pluginv1.Input, sets map[string]bool) error {
	switch kind := input.GetKind().(type) {
	case *pluginv1.Input_Output:
		return nil
	case *pluginv1.Input_InputSet:
		if !sets[kind.InputSet] {
			return fmt.Errorf("%s names the input set %q, which the project does not declare", what, kind.InputSet)
		}
	case *pluginv1.Input_Source:
		if err := checkSourcePattern(what, kind.Source); err != nil {
			return err
		}
	case *pluginv1.Input_SourceAll:
		// What it selects is what it matches, dot parts and all, so
		// what would be taken out is written in a source of its own.
		if strings.HasPrefix(kind.SourceAll, "!") {
			return fmt.Errorf("%s holds %q among the patterns of every file, which take nothing out: a source excludes", what, kind.SourceAll)
		}
		if err := checkSourcePattern(what, kind.SourceAll); err != nil {
			return err
		}
	case *pluginv1.Input_Dependency:
		if err := checkDependency(what, kind.Dependency); err != nil {
			return err
		}
	case *pluginv1.Input_Export:
		// What it names is the project's to hold (checkExportRefs).
		return nil
	case *pluginv1.Input_Repository:
		// Who may be given it is the action's kind's to say
		// (checkWholeRepository).
		return nil
	default:
		return fmt.Errorf("%s has an input without a supported kind", what)
	}
	return nil
}

// Validate both groups without concatenating them or formatting diagnostics
// on the successful path.
func checkReductions(owner string, excerpts, placeholders []string) error {
	if len(excerpts) > 0 {
		what := owner + ", of what it excerpts,"
		for _, selection := range excerpts {
			if err := checkSourcePattern(what, selection); err != nil {
				return err
			}
		}
	}
	if len(placeholders) > 0 {
		what := owner + ", of its placeholders,"
		for _, selection := range placeholders {
			if err := checkSourcePattern(what, selection); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkSourcePattern(what, selection string) error {
	if !pattern.Valid(selection) {
		return fmt.Errorf("%s holds %q, which is not a pattern of files beneath the project", what, selection)
	}
	return nil
}

func checkDependency(what string, dependency *pluginv1.DependencyInput) error {
	if err := checkReductions(what, dependency.GetExcerpted(), nil); err != nil {
		return err
	}
	switch selection := dependency.GetSelection().(type) {
	case *pluginv1.DependencyInput_All:
		if selection.All == nil {
			return fmt.Errorf("%s has a dependency input without a selection", what)
		}
	case *pluginv1.DependencyInput_Coordinate:
		if selection.Coordinate.GetEcosystem() == "" || selection.Coordinate.GetName() == "" {
			return fmt.Errorf("%s has a dependency input with an incomplete coordinate", what)
		}
	default:
		return fmt.Errorf("%s has a dependency input without a selection", what)
	}
	into := dependency.GetInto()
	if into == "" || into != "{root}" && (strings.Contains(into, "{root}") || !pattern.Local(strings.ReplaceAll(into, "{name}", "name"))) {
		return fmt.Errorf("%s has what it is handed placed in %q, which is neither beneath the project nor {root}", what, into)
	}
	return nil
}

// CheckOutputs holds what an action says it writes to where an action
// may write: beneath its project, or, written "~/…", in its home, and
// never the whole of either. What is written becomes a path in the
// action's root and in the root of whatever reads it, and is a name
// others read it by: so it is written plainly, one spelling for one
// place, a directory's ending in a slash.
func CheckOutputs(what string, outputs []string) error {
	for _, output := range outputs {
		if !plainOutput(output) {
			return fmt.Errorf("%s writes %q, which is not a plain path beneath the project or the action's home", what, output)
		}
	}
	return nil
}

// plainOutput reports whether an output is written as CheckOutputs
// holds it to be.
func plainOutput(output string) bool {
	rest, home := strings.CutPrefix(output, "~/")
	place := strings.TrimSuffix(rest, "/")
	// .frontseat in a project is where an action's root holds its home
	// and what the daemon places for it: no output of a project's, or a
	// place there and "~/…" would be two spellings of one.
	if !home && (place == ".frontseat" || strings.HasPrefix(place, ".frontseat/")) {
		return false
	}
	return pattern.Local(place) && place != "." && place != "~" && path.Clean(place) == place && !strings.ContainsAny(output, "\\\x00")
}

// PlainFile reports whether a file a provision hands over
// (Provision.files) is written as one: a path beneath the project, one
// spelling for one place, of nothing closed.
func PlainFile(file string) bool {
	return pattern.Local(file) && file != "." && path.Clean(file) == file && !pattern.Closed(file) && !strings.ContainsRune(file, 0)
}

// SplitInputs extracts source patterns and planner references after input-set
// expansion. Dependency handoffs are resolved separately through the graph.
func SplitInputs(inputs []*pluginv1.Input) (patterns, references []string) {
	// Each is made once, at the size it ends at.
	var sources, outputs int
	for _, input := range inputs {
		switch input.GetKind().(type) {
		case *pluginv1.Input_Source, *pluginv1.Input_SourceAll:
			sources++
		case *pluginv1.Input_Output:
			outputs++
		}
	}
	if sources > 0 {
		patterns = make([]string, 0, sources)
	}
	if outputs > 0 {
		references = make([]string, 0, outputs)
	}
	for _, input := range inputs {
		switch kind := input.GetKind().(type) {
		case *pluginv1.Input_Source:
			patterns = append(patterns, kind.Source)
		case *pluginv1.Input_SourceAll:
			patterns = append(patterns, pattern.All(kind.SourceAll))
		case *pluginv1.Input_Output:
			// Of its own project, always: a plugin names no other's.
			references = append(references, ":"+kind.Output)
		}
	}
	return patterns, references
}

// checkReferences holds what a project's actions name of each other to
// the project: a plugin names only its own actions, so each reference
// is ":what", and what follows the colon is one action of the project,
// which leaves something, or one output of one that is no shared build,
// read by its name alone.
func checkReferences(project *pluginv1.Project) error {
	// A project whose actions name nothing of each other, as most are
	// answered on every build, is not looked at further.
	referenced := false
	for _, action := range project.GetActions() {
		for _, input := range action.GetInputs() {
			_, isOutput := input.GetKind().(*pluginv1.Input_Output)
			referenced = referenced || isOutput
		}
	}
	if !referenced {
		return nil
	}
	leaves := map[string]*pluginv1.Action{}
	// How many actions of the project declare each output: one that
	// several declare names no one of them.
	outputs := map[string]int{}
	for _, action := range project.GetActions() {
		leaves[action.GetName()] = action
		if action.GetSharedBuild() != nil {
			// What a shared build leaves is read by its name alone.
			continue
		}
		for i, output := range action.GetOutputs() {
			// By where it sits: a file and a directory of one name
			// are one place, and an action that declares a place twice
			// leaves there once.
			place := strings.TrimSuffix(output.GetPath(), "/")
			again := false
			for _, before := range action.GetOutputs()[:i] {
				again = again || strings.TrimSuffix(before.GetPath(), "/") == place
			}
			if !again {
				outputs[place]++
			}
		}
	}
	for _, action := range project.GetActions() {
		for _, input := range action.GetInputs() {
			if _, isOutput := input.GetKind().(*pluginv1.Input_Output); !isOutput {
				continue
			}
			rest := input.GetOutput()
			if strings.HasPrefix(rest, "//") {
				return fmt.Errorf("the action %q reads %q, which names another project: a plugin names only its own actions", action.GetName(), input.GetOutput())
			}
			// A slash at the end changes nothing of what is named.
			place := strings.TrimSuffix(rest, "/")
			_, named := leaves[place]
			left := outputs[place]
			switch {
			case named && left > 0:
				return fmt.Errorf("the action %q reads %q, which names both an action and what an action leaves", action.GetName(), ":"+input.GetOutput())
			case !named && left == 0:
				return fmt.Errorf("the action %q reads %q, which names no action of the project and nothing one leaves", action.GetName(), ":"+input.GetOutput())
			case left > 1:
				return fmt.Errorf("the action %q reads %q, which more than one action of the project leaves: name the action whose it is", action.GetName(), ":"+input.GetOutput())
			case action.GetSharedBuild() != nil && (!IsShared(leaves[place]) || rest != place || place == action.GetName()):
				return fmt.Errorf("the shared build %q must name another shared action, got %q", action.GetName(), rest)
			case named && len(leaves[place].GetOutputs()) == 0:
				return fmt.Errorf("the action %q reads %q, which leaves nothing", action.GetName(), ":"+input.GetOutput())
			}
		}
	}
	return nil
}

// ProjectNameAtMost is the most bytes a project's name, and its kind,
// may be.
const ProjectNameAtMost = 256

// checkProject holds one project of an answer to the contract. What it
// names becomes paths in a workspace and in the root of an action, so
// each is held to the project it is of.
func checkProject(plugin, root string, project *pluginv1.Project, found map[string]bool) error {
	at := project.GetRoot()
	if at == "" {
		at = "at the repository's root"
	}
	wrong := func(format string, args ...any) error {
		return fmt.Errorf("plugin %s: project %s: %s", plugin, at, fmt.Sprintf(format, args...))
	}
	switch {
	case !beneath(root, project.GetRoot()):
		return wrong("it is not beneath %q, the root that was asked about", root)
	case path.Clean(project.GetRoot()) == ".frontseat" || strings.HasPrefix(path.Clean(project.GetRoot()), ".frontseat/"):
		// Where an action's root holds its home and what the daemon
		// places for it: a project there would leave its outputs where
		// "~/…" does, two spellings of one place.
		return wrong("it is in .frontseat, which an action's root keeps for the action's home: no project is there")
	case found[path.Clean(project.GetRoot())]:
		return wrong("it was found twice: a directory is one project of a plugin's")
	case !pattern.Local(project.GetManifest()):
		return wrong("its manifest %q is not a file of the repository", project.GetManifest())
	case project.GetName() == "":
		// A name is what a person points at and what the graph prints:
		// a project at the repository's root has one as any other has.
		return wrong("it has no name: a project is named, at the repository's root too")
	case !printable(project.GetName()) || len(project.GetName()) > ProjectNameAtMost:
		return wrong("its name is not one line of printable text of at most %d bytes", ProjectNameAtMost)
	case !pattern.Name(project.GetKind()) || len(project.GetKind()) > ProjectNameAtMost:
		return wrong("its kind is not lower-case words of [a-z0-9] joined by single hyphens, of at most %d bytes", ProjectNameAtMost)
	}
	found[path.Clean(project.GetRoot())] = true
	sets := map[string]bool{}
	for _, set := range project.GetInputSets() {
		if set.GetName() == "" || sets[set.GetName()] {
			return wrong("the input set %q has no name of its own", set.GetName())
		}
		sets[set.GetName()] = true
	}
	for _, set := range project.GetInputSets() {
		if err := checkPatterns(fmt.Sprintf("the input set %s", set.GetName()), set.GetInputs(), sets); err != nil {
			return wrong("%v", err)
		}
		if err := checkReductions("the input set "+set.GetName(), set.GetExcerpted(), set.GetPlaceholders()); err != nil {
			return wrong("%v", err)
		}
	}
	contents := map[string][]*pluginv1.Input{}
	for _, set := range project.GetInputSets() {
		contents[set.GetName()] = set.GetInputs()
	}
	for _, set := range project.GetInputSets() {
		var path [8]string
		var scratch [16]*pluginv1.Input
		path[0] = set.GetName()
		if _, err := resolve(set.GetInputs(), contents, path[:1], scratch[:0]); err != nil {
			return wrong("%v", err)
		}
	}
	coordinate := func(c *pluginv1.Coordinate) error {
		if c.GetEcosystem() == "" || c.GetName() == "" {
			return wrong("the coordinate %q of %q names no package of an ecosystem", c.GetName(), c.GetEcosystem())
		}
		return nil
	}
	for _, provide := range project.GetProvides() {
		if err := coordinate(provide.GetCoordinate()); err != nil {
			return err
		}
		if provide.GetSources() != "" && !sets[provide.GetSources()] {
			return wrong("it hands over the input set %q, which it does not declare", provide.GetSources())
		}
		for _, file := range provide.GetFiles() {
			if !PlainFile(file) {
				return wrong("it hands over %q with %s, which is not a plain path of a file of the project", file, provide.GetCoordinate().GetName())
			}
		}
	}
	for _, requirement := range project.GetRequires() {
		origin := requirement.GetOrigin()
		if !pattern.Local(origin.GetPath()) || origin.GetLine() < 1 {
			return wrong("it requires %s and does not say where that is said: origin must name a repository file and a positive line", requirement.GetCoordinate().GetName())
		}
		if err := coordinate(requirement.GetCoordinate()); err != nil {
			return err
		}
		// A version is what a lock spells, printed as it is: one word of
		// printable text, or none.
		if version := requirement.GetVersion(); version != "" && (len(version) > VersionAtMost || !printable(version) || strings.ContainsAny(version, " \t")) {
			return wrong("it requires %s at a version that is not one word of printable text of at most %d bytes", requirement.GetCoordinate().GetName(), VersionAtMost)
		}
	}
	seen := map[string]bool{}
	// tested is an action that tests the project, by whether it is a
	// piece of its tests (true) or the whole of them (false).
	// Coordinate membership is indexed once when an action first selects one.
	var required map[[2]string]bool
	tested := map[bool]string{}
	exported := map[string]bool{}
	for _, action := range project.GetActions() {
		if err := checkWholeRepository(action); err != nil {
			return wrong("%v", err)
		}
		if err := checkExcerpts(project, action); err != nil {
			return wrong("%v", err)
		}
		if r := action.GetResources(); r != nil && (r.Cpu == 0 || r.MemoryBytes == 0 || r.MemoryBytes > 1<<63-1) {
			return wrong("action %q needs positive CPU and memory estimates within the supported range", action.GetName())
		}
		if err := checkDepfiles(action); err != nil {
			return wrong("%v", err)
		}
		if err := checkExports(action, exported); err != nil {
			return wrong("%v", err)
		}
		if IsEvaluation(action) {
			if err := checkEvaluation(project, action); err != nil {
				return wrong("%v", err)
			}
		}
		switch action.GetKind().(type) {
		case nil:
			return wrong("the action %q says no kind: an action is a step of a build, a test, a check, a fetch, a shared fetch, a shared build, an evaluation, a program, a package or what publishes", action.GetName())
		case *pluginv1.Action_Program:
			if err := checkProgram(action); err != nil {
				return wrong("%v", err)
			}
		case *pluginv1.Action_SharedFetch, *pluginv1.Action_SharedBuild:
			if err := checkShared(action); err != nil {
				return wrong("%v", err)
			}
		default:
			if err := checkNamed(action); err != nil {
				return wrong("%v", err)
			}
		}
		if seen[action.GetName()] {
			return wrong("it declares the action %q twice", action.GetName())
		}
		seen[action.GetName()] = true
		// A project's tests are one action or pieces, never both: asked
		// for its tests, a run would test what a piece tests twice.
		if kind, _, pieced := strings.Cut(action.GetName(), "/"); kind == "test" && !IsShared(action) {
			if other, had := tested[!pieced]; had {
				return wrong("it declares the tests %q and %q: a project's tests are one action named test, or pieces of it, never both", other, action.GetName())
			}
			tested[pieced] = action.GetName()
		}
		if action.GetRefusal() != nil {
			if err := checkRefused(plugin, action); err != nil {
				return wrong("%v", err)
			}
			continue
		}
		if err := checkDirectory(action); err != nil {
			return wrong("%v", err)
		}
		if err := checkIdle(project, action); err != nil {
			return wrong("%v", err)
		}
		// A shared action's files are held with what it downloads.
		if !IsShared(action) {
			if err := CheckFiles(action); err != nil {
				return wrong("%v", err)
			}
		}
		// A shared action that downloads runs nothing of its own: the
		// host unpacks what it downloaded. One whose lock holds the
		// whole of what it fetches, as an apk lock holds a signing key,
		// downloads nothing either: its files are what it leaves.
		shared := action.GetSharedFetch()
		whole := shared != nil && len(action.GetFiles()) > 0 && len(action.GetOutputs()) > 0
		if len(action.GetCommand().GetArguments()) == 0 && len(shared.GetDownloads()) == 0 && !whole {
			return wrong("the action %q runs nothing", action.GetName())
		}
		what := "the action " + action.GetName()
		for _, input := range action.GetInputs() {
			if err := checkInput(what, input, sets); err != nil {
				return wrong("%v", err)
			}
		}
		if err := CheckRewrites(what, action.GetCheck().GetRewrites()); err != nil {
			return wrong("%v", err)
		}
		if err := CheckFix(what, action); err != nil {
			return wrong("%v", err)
		}
		if err := CheckVersion(what, action); err != nil {
			return wrong("%v", err)
		}
		if action.GetPublish() != nil {
			if err := CheckPublish(what, action); err != nil {
				return wrong("%v", err)
			}
		}
		// Few actions are packages: one that is none is not named to
		// be looked at.
		if action.GetPackage() != nil {
			if err := CheckPackage(what, action); err != nil {
				return wrong("%v", err)
			}
		}
		if err := CheckChanges(what, action); err != nil {
			return wrong("%v", err)
		}
		for _, output := range action.GetOutputs() {
			if !plainOutput(output.GetPath()) {
				return wrong("the action %q writes %q, which is not a plain path beneath the project or the action's home", action.GetName(), output.GetPath())
			}
		}
		for _, dependency := range Dependencies(action.GetInputs()) {
			if coordinate := dependency.GetCoordinate(); coordinate != nil {
				if required == nil {
					required = make(map[[2]string]bool, len(project.GetRequires()))
					for _, requirement := range project.GetRequires() {
						coordinate := requirement.GetCoordinate()
						required[[2]string{coordinate.GetEcosystem(), coordinate.GetName()}] = true
					}
				}
				if !required[[2]string{coordinate.GetEcosystem(), coordinate.GetName()}] {
					return wrong("the action %q selects a dependency coordinate %s:%s that its project does not require", action.GetName(), coordinate.GetEcosystem(), coordinate.GetName())
				}
			}
		}
		for _, tool := range action.GetTools() {
			if tool == "" {
				return wrong("the action %q names a tool with no name", action.GetName())
			}
		}
	}
	if err := checkShards(project); err != nil {
		return wrong("%v", err)
	}
	if err := checkExportRefs(project); err != nil {
		return wrong("%v", err)
	}
	// What the actions name of each other, once each is sound in itself.
	if err := checkReferences(project); err != nil {
		return wrong("%v", err)
	}
	if err := checkGenerated(project); err != nil {
		return wrong("%v", err)
	}
	// What the project's tool reads above it, for the whole workspace:
	// each a literal file of the repository that is not the project's.
	workspace := map[string]bool{}
	for _, file := range project.GetWorkspaceFiles() {
		at := path.Clean(file)
		switch {
		case root == "":
			return wrong("it names %q as a file of its workspace, and a project at the repository's root has nothing above it", file)
		case !pattern.Local(file) || at == ".":
			return wrong("it names %q as a file of its workspace, which is not a file of the repository", file)
		case strings.ContainsAny(file, "*?[]{}!"):
			return wrong("it names %q as a file of its workspace, which is a pattern: a workspace file is named literally", file)
		case pattern.Closed(at):
			return wrong("it names %q as a file of its workspace, which is in a repository's version control or the host's own place: no run reads either", file)
		case at == root || beneath(root, at):
			return wrong("it names %q as a file of its workspace, which is a file of the project", file)
		case workspace[at]:
			return wrong("it names %q as a file of its workspace twice", at)
		}
		workspace[at] = true
	}
	if err := checkProvidedArtifacts(project); err != nil {
		return wrong("%v", err)
	}
	return nil
}

// Each provided artifact is one declared output of the provider itself.
// Consumers know the coordinate, never these private action names.
func checkProvidedArtifacts(project *pluginv1.Project) error {
	if !slices.ContainsFunc(project.GetProvides(), func(p *pluginv1.Provision) bool { return len(p.GetArtifacts()) > 0 }) {
		return nil
	}
	actions := make(map[string]*pluginv1.Action, len(project.GetActions()))
	for _, action := range project.GetActions() {
		actions[action.GetName()] = action
	}
	for _, provide := range project.GetProvides() {
		var paths []string
		for _, artifact := range provide.GetArtifacts() {
			action := actions[artifact.GetAction()]
			if action == nil || IsShared(action) || action.GetProgram() != nil || action.GetPublish() != nil {
				return fmt.Errorf("provided artifact %q names no finite action of its project", artifact.GetAction())
			}
			output := artifact.GetOutput()
			if strings.HasPrefix(output, "~/") || !slices.ContainsFunc(action.GetOutputs(), func(o *pluginv1.Output) bool { return o.GetPath() == output }) {
				return fmt.Errorf("provided artifact %q is not an exact project output of %q", output, action.GetName())
			}
			at := strings.TrimSuffix(output, "/")
			for _, before := range paths {
				if at == before || strings.HasPrefix(at, before+"/") || strings.HasPrefix(before, at+"/") {
					return fmt.Errorf("provided artifacts %q and %q overlap", before, at)
				}
			}
			paths = append(paths, at)
		}
	}
	return nil
}

// checkRefused holds an action its plugin refuses (Action.refusal) to
// being one a run is asked for, saying its name, its kind and why, and
// nothing else, why held to the rules of a call's failure (readError).
// A refused build that would generate from a generator configuration
// says that too (changes, with its configuration alone, written
// plainly).
func checkRefused(plugin string, action *pluginv1.Action) error {
	switch action.GetKind().(type) {
	case *pluginv1.Action_Build, *pluginv1.Action_Test, *pluginv1.Action_Check, *pluginv1.Action_Package:
	default:
		return fmt.Errorf("the action %q is refused, and is no build, test, check or package: only what a run is asked for is refused", action.GetName())
	}
	said := &pluginv1.Action{Name: action.GetName(), Kind: action.GetKind(), Refusal: action.GetRefusal()}
	if configuration := action.GetChanges().GetConfiguration(); action.GetBuild() != nil && plainDirectory(configuration) {
		said.Changes = &pluginv1.Changes{Configuration: configuration}
	}
	if !proto.Equal(said, action) {
		return fmt.Errorf("the action %q is refused and says more than its name, its kind and why: a refused action declares nothing", action.GetName())
	}
	if _, err := readError(plugin, action.GetRefusal()); err != nil {
		return fmt.Errorf("the action %q is refused, and why is not said as a failure is: %w", action.GetName(), err)
	}
	return nil
}

// checkNamed holds a project's action to its name: a kind, lower-case
// [a-z0-9-]; or a kind, a slash and what piece of that kind it is, a
// plain path written one way. The host reads nothing more of a name but
// that "test/" names a piece of the project's tests, and only a test is
// named so.
func checkNamed(action *pluginv1.Action) error {
	n := action.GetName()
	if err := pattern.CheckActionName(n); err != nil {
		return err
	}
	kind, piece, pieced := strings.Cut(n, "/")
	switch {
	case !pieced || kind != "test":
		return nil
	case action.GetTest() == nil:
		return fmt.Errorf("the action %q is named as a piece of the project's tests, and is no test", n)
	case strings.Contains(piece, "@") && !shardOf(piece):
		return fmt.Errorf("the action name %q holds an @ and is no shard's: a shard is named its piece, @, which it is and of how many, as test/internal/ledger@2of4", n)
	}
	return nil
}

// shardName is how a piece's name ends where it is a shard's: "@", which
// shard it is and of how many, neither written with a zero before it.
var shardName = regexp.MustCompile(`^[^@]+@([1-9][0-9]{0,8})of([1-9][0-9]{0,8})$`)

// shardOf reports whether a piece's name is a shard's: one of two or
// more, and no later than the last.
func shardOf(piece string) bool {
	parts := shardName.FindStringSubmatch(piece)
	if parts == nil {
		return false
	}
	which, _ := strconv.Atoi(parts[1])
	of, _ := strconv.Atoi(parts[2])
	return of >= 2 && which <= of
}

// checkShards holds the shards of each piece of a project's tests to
// being one cut of it: every shard of the count they all say, each once,
// and no action for the piece whole beside them. A run asked for the
// project's tests runs every action named for them, so a shard missing
// would leave tests unrun without a word, and a piece beside its shards
// would run them twice.
func checkShards(project *pluginv1.Project) error {
	type cut struct{ of, said int }
	cuts := map[string]*cut{}
	whole := map[string]bool{}
	for _, action := range project.GetActions() {
		kind, piece, pieced := strings.Cut(action.GetName(), "/")
		if kind != "test" || !pieced || IsShared(action) {
			continue
		}
		parts := shardName.FindStringSubmatch(piece)
		if parts == nil {
			whole["test/"+piece] = true
			continue
		}
		name := "test/" + piece[:strings.LastIndex(piece, "@")]
		of, _ := strconv.Atoi(parts[2])
		held, seen := cuts[name]
		switch {
		case !seen:
			cuts[name] = &cut{of: of, said: 1}
		case held.of != of:
			return fmt.Errorf("the shards of %q say they are %d and %d: a piece is cut one way", name, held.of, of)
		default:
			held.said++
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cuts)) {
		switch held := cuts[name]; {
		case whole[name]:
			return fmt.Errorf("it declares %q and shards of it: a piece is one action, or its shards, never both", name)
		case held.said != held.of:
			return fmt.Errorf("it declares %d of the %d shards of %q: every shard of a piece is said, or its tests are not all run", held.said, held.of, name)
		}
	}
	return nil
}

// checkIdle holds a test that says where its runner reports the run to
// what such a test says (checkTestReport); and an action that says it
// has nothing to do without what it reads to reading, by itself, an
// output of its project that its action may pass without leaving, since
// nothing else can be lacking; and to being a step of a build, which a
// program to run is not.
func checkIdle(project *pluginv1.Project, action *pluginv1.Action) error {
	if err := checkTestReport(action); err != nil {
		return err
	}
	if !action.GetTest().GetIdleWithoutInputs() {
		return nil
	}
	// An action that may not run leaves nothing another can count on:
	// what read its output would find nothing there, and run.
	if len(action.GetOutputs()) > 0 {
		return fmt.Errorf("the action %q says it has nothing to do without what it reads, and says it leaves something: an action that may not run leaves nothing", action.GetName())
	}
	// What may not be left is an output its action says it may pass
	// without: one such, read by itself, is what the action can lack.
	for _, input := range action.GetInputs() {
		if _, isOutput := input.GetKind().(*pluginv1.Input_Output); !isOutput {
			continue
		}
		for _, other := range project.GetActions() {
			if other.GetSharedBuild() != nil {
				// What a shared build leaves is read by its name alone.
				continue
			}
			for _, output := range other.GetOutputs() {
				if output.GetOptional() && input.GetOutput() == output.GetPath() {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("the action %q says it has nothing to do without what it reads, and reads no output another action may pass without leaving", action.GetName())
}

// checkDirectory holds where an action's command runs to its project: a
// plain path beneath it, written one way. Only a project's own command
// says one: what a shared action, a fix or a program to run says of
// one is refused by name, since nothing serves it.
func checkDirectory(action *pluginv1.Action) error {
	n := action.GetName()
	if action.GetCheck().GetFix().GetDirectory() != "" {
		return fmt.Errorf("the fix of the action %q says where it runs, which is not served yet", n)
	}
	directory := action.GetCommand().GetDirectory()
	switch {
	case directory == "":
		return nil
	case action.GetProgram() != nil:
		return fmt.Errorf("the action %q is a program to run, and says where it runs, which is not served yet", n)
	case IsShared(action):
		return fmt.Errorf("the shared action %q says where it runs: it runs in a directory of its own", n)
	case !plainDirectory(directory):
		return fmt.Errorf("the action %q runs in %q, which is not a plain path beneath the project", n, directory)
	}
	return nil
}

// plainDirectory reports whether a directory a command runs in, or a
// generated source goes to, is written as an output beneath the project
// is, and is no place of the action's home: a directory by one spelling,
// with no slash at its end and nothing in it a path is not written with.
func plainDirectory(directory string) bool {
	if !plainOutput(directory) || strings.HasPrefix(directory, "~") || strings.HasSuffix(directory, "/") {
		return false
	}
	for _, r := range directory {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return strings.TrimSpace(directory) == directory
}

// VersionAtMost is the longest version a requirement may say it
// resolves to.
const VersionAtMost = 256

// sharedName is a shared action's name: a kind, as a project's action is
// named, a slash, and what it is of.
var sharedName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*/[A-Za-z0-9._~+@/-]+$`)

// IsShared reports whether an action belongs to no project: a shared
// fetch or a shared build, each the repository's, made once for every
// project that declares it alike.
func IsShared(action *pluginv1.Action) bool {
	return action.GetSharedFetch() != nil || action.GetSharedBuild() != nil
}

// A shared action has no declaring project's context. Only builds can
// take repository inputs. checkReferences checks each named producer.
func checkShared(action *pluginv1.Action) error {
	n := action.GetName()
	shared := action.GetSharedFetch()
	kind, of, _ := strings.Cut(n, "/")
	switch {
	case len(n) > pattern.SharedNameAtMost:
		return fmt.Errorf("the shared action name %.40q... is %d bytes, more than the %d allowed", n, len(n), pattern.SharedNameAtMost)
	case !sharedName.MatchString(n) || !pattern.Local(of) || path.Clean(of) != of:
		return fmt.Errorf("the shared action name %q is not a kind, a slash and what it is of", n)
	case kind == "test":
		return fmt.Errorf("the shared action %q is named as a piece of a project's tests, which only a test is", n)
	case shared != nil && len(action.GetInputs()) > 0:
		return fmt.Errorf("the shared action %q reads source, which no project gives it", n)
	case action.GetSharedBuild() != nil && len(action.GetCommand().GetArguments()) == 0:
		return fmt.Errorf("the shared build %q runs nothing: a shared build runs its command", n)
	case len(shared.GetDownloads()) > 0 && len(action.GetCommand().GetArguments()) > 0:
		return fmt.Errorf("the shared action %q downloads and runs a command; one that downloads runs nothing of its own", n)
	case len(shared.GetDownloads()) > 0 && len(action.GetTools()) > 0:
		return fmt.Errorf("the shared action %q downloads and names tools; one that downloads runs nothing of its own", n)
	}
	for _, input := range action.GetInputs() {
		if input.GetOutput() != "" {
			continue
		}
		file := input.GetSource()
		if !PlainFile(file) || strings.HasPrefix(file, "!") || pattern.Literal(file) != file {
			return fmt.Errorf("the shared build %q requires a literal repository file or a shared action name", n)
		}
	}
	for _, output := range action.GetOutputs() {
		rest, home := strings.CutPrefix(output.GetPath(), "~/")
		if !home || !pattern.Local(rest) || path.Clean(rest) == "." {
			return fmt.Errorf("the shared action %q writes %q, which is not beneath its home", n, output.GetPath())
		}
	}
	for _, tool := range slices.Sorted(maps.Keys(shared.GetToolFiles())) {
		files := shared.GetToolFiles()[tool].GetPaths()
		if !slices.Contains(action.GetTools(), tool) || len(files) == 0 {
			return fmt.Errorf("shared fetch %q must select files from a declared tool, got %q", n, tool)
		}
		seen := make(map[string]bool, len(files))
		for _, file := range files {
			if !pattern.Local(file) || file == "." || path.Clean(file) != file || strings.ContainsAny(file, "\\\x00") || seen[file] {
				return fmt.Errorf("shared fetch %q selects invalid or repeated file %q of tool %q", n, file, tool)
			}
			seen[file] = true
		}
	}
	if err := checkDownloads(n, shared.GetDownloads(), action.GetOutputs()); err != nil {
		return err
	}
	// A shared fetch with neither a command nor downloads is of what its
	// lock holds whole: its files, of its home, are all it leaves, so
	// each output is one of them or holds one, and it names no tool,
	// having nothing to run one with.
	if len(action.GetCommand().GetArguments()) == 0 && len(shared.GetDownloads()) == 0 {
		if len(action.GetTools()) > 0 {
			return fmt.Errorf("the shared action %q names tools and runs nothing", n)
		}
		for _, file := range action.GetFiles() {
			if !strings.HasPrefix(file.GetPath(), "~/") {
				return fmt.Errorf("the shared action %q runs nothing, and is given %s in its own directory, which it cannot leave", n, file.GetPath())
			}
		}
		for _, output := range action.GetOutputs() {
			left := false
			for _, file := range action.GetFiles() {
				left = left || leaves(output.GetPath(), file.GetPath())
			}
			if !left {
				return fmt.Errorf("the shared action %q runs nothing, and none of its files is left as %s", n, output.GetPath())
			}
		}
	}
	seen, err := checkFiles(action)
	if err != nil {
		return err
	}
	// A part of a download is kept where nothing the action is given is.
	if seen == nil && len(shared.GetDownloads()) > 0 {
		seen = map[string]bool{}
	}
	for _, download := range shared.GetDownloads() {
		if download.GetFile() != "" && (len(action.GetFiles()) != 0 || action.GetCommand() != nil) {
			return fmt.Errorf("the verified archive %q cannot include other files or a command", n)
		}
		for _, part := range download.GetParts() {
			if rest, _ := strings.CutPrefix(part.GetPath(), "~/"); !seen["~/"+path.Clean(rest)] {
				seen["~/"+path.Clean(rest)] = true
				continue
			}
			return fmt.Errorf("the shared action %q keeps a part of %s as %s, which it is also given as a file", n, download.GetUrl(), part.GetPath())
		}
	}
	return nested(action, seen)
}

// FilesAtMost is the most bytes an action's own files (Action.files)
// may hold together: what a plugin computed for its tool to read, as a
// compiler's import configuration, or what a shared fetch is told of
// one entry of a lock.
const FilesAtMost = 1 << 20

// who is how a mistake names an action: a shared one is no project's.
func who(action *pluginv1.Action) string {
	if IsShared(action) {
		return fmt.Sprintf("the shared action %q", action.GetName())
	}
	return fmt.Sprintf("the action %q", action.GetName())
}

// checkFiles holds an action's own files (Action.files) to the
// contract: only a build, a package, a check with no fix, a fresh fetch, a shared fetch
// and what publishes are given any; each is a file of the action's own
// directory or of its home (what publishes has none: its own directory
// is {frontseat.files}), never above it nor where the host places what
// it hands (.frontseat), named once however it is spelled, and all of
// them hold at most FilesAtMost bytes. It answers each place, cleaned, a file of
// its home written "~/…": none, where it is given none.
func checkFiles(action *pluginv1.Action) (map[string]bool, error) {
	files := action.GetFiles()
	if len(files) == 0 {
		// None, which most actions are given: nothing to answer.
		return nil, nil
	}
	named := who(action)
	switch action.GetKind().(type) {
	case *pluginv1.Action_Build, *pluginv1.Action_Package, *pluginv1.Action_SharedFetch, *pluginv1.Action_Publish:
	case *pluginv1.Action_Check:
		if action.GetCheck().GetFix() != nil {
			return nil, fmt.Errorf("%s is given files and has a fix, which runs where the checkout is, where none of them is written: only a check with no fix is given files", named)
		}
	case *pluginv1.Action_Fetch:
		if !action.GetFetch().GetFresh() {
			return nil, fmt.Errorf("%s is given files, and is a cacheable fetch", named)
		}
	default:
		return nil, fmt.Errorf("%s is given files, and is %s: only a build, a package, a check with no fix, a fresh fetch, a shared fetch and what publishes are given files", named, kindOf(action))
	}
	seen := make(map[string]bool, len(files))
	size := 0
	for i, file := range files {
		at := path.Clean(file.GetPath())
		// A file of its own directory, or of its home.
		if rest, home := strings.CutPrefix(file.GetPath(), "~/"); home {
			if action.GetPublish() != nil {
				return nil, fmt.Errorf("%s publishes and is given a file of its home (entry %d of its files), which it has none of: its files are in its own directory, %s", named, i+1, Files)
			}
			if !pattern.Local(rest) || path.Clean(rest) == "." {
				return nil, fmt.Errorf("%s is given %q, which is not a file of its home", named, file.GetPath())
			}
			at = "~/" + path.Clean(rest)
		} else if !pattern.Local(file.GetPath()) || at == "." || at == "~" || strings.HasPrefix(at, "~/") || at == ".frontseat" || strings.HasPrefix(at, ".frontseat/") {
			// A directory named ~ of its own would be spelled as its
			// home is, once cleaned: it is refused, so that one place
			// is written one way.
			return nil, fmt.Errorf("%s is given %q, which is not a file of its own directory", named, file.GetPath())
		}
		if seen[at] {
			return nil, fmt.Errorf("%s is given %s twice", named, at)
		}
		seen[at] = true
		size += len(file.GetContent())
	}
	if size > FilesAtMost {
		return nil, fmt.Errorf("%s is given %d bytes of files, more than the %d allowed", named, size, FilesAtMost)
	}
	// What an observed action is told is never where it leaves anything,
	// nor above nor beneath it: a result is matched by what was read of
	// what is given now, and a file told once and no longer, which was
	// not read, would still be in what a kept result left. A shared
	// fetch, kept by all it is given, leaves what its lock holds whole.
	if action.GetSharedFetch() == nil {
		// Every place it leaves: its outputs, its exports' and what its
		// tool reports into.
		for _, leaves := range Leaves(action) {
			left := leaves
			if rest, home := strings.CutPrefix(left, "~/"); home {
				left = "~/" + path.Clean(rest)
			} else {
				left = path.Clean(left)
			}
			for at := range seen {
				if at == left || strings.HasPrefix(at, left+"/") || strings.HasPrefix(left, at+"/") {
					return nil, fmt.Errorf("%s is given %s, where it leaves %s: what it is told is no part of what it leaves", named, at, leaves)
				}
			}
		}
	}
	return seen, nil
}

// CheckFiles holds an action's own files (Action.files) to the
// contract (checkFiles), none of them beneath another: what a project's
// action is told, as its plugin declared it or as builds plugins
// declared as one action are told together.
func CheckFiles(action *pluginv1.Action) error {
	seen, err := checkFiles(action)
	if err != nil {
		return err
	}
	return nested(action, seen)
}

// nested refuses a place an action is given as a file that is also a
// directory of another it is given.
func nested(action *pluginv1.Action, seen map[string]bool) error {
	for at := range seen {
		for dir := path.Dir(at); dir != "." && dir != "~"; dir = path.Dir(dir) {
			if seen[dir] {
				return fmt.Errorf("%s is given %s, and %s beneath it as though it were a directory", who(action), dir, at)
			}
		}
	}
	return nil
}

// kindOf is an action's kind, as a mistake says it.
func kindOf(action *pluginv1.Action) string {
	switch action.GetKind().(type) {
	case *pluginv1.Action_Build:
		return "a build"
	case *pluginv1.Action_Test:
		return "a test"
	case *pluginv1.Action_Check:
		return "a check"
	case *pluginv1.Action_Fetch:
		return "a fetch"
	case *pluginv1.Action_SharedFetch:
		return "a shared fetch"
	case *pluginv1.Action_SharedBuild:
		return "a shared build"
	case *pluginv1.Action_Program:
		return "a program to run"
	case *pluginv1.Action_Package:
		return "a package"
	case *pluginv1.Action_Publish:
		return "what publishes"
	case *pluginv1.Action_Evaluate:
		return "an evaluation"
	}
	return "of no kind"
}

// checkDownloads holds a shared action's downloads to the contract: each
// a plain public https address, and what the lock holds of what it
// serves: the hex sha256 of the whole and a directory of the action's
// home to unpack into, or parts of it, each a run of bytes, its checksum
// and the file of the home it is kept as; no address twice, and an
// action's downloads all of one form, since one command places them. A
// plain address has a host and a clean path, and no query, fragment,
// escape or user: what is sent on to the proxy is what the deployment's
// rewrites were written for, and nothing passes them by.
func checkDownloads(n string, downloads []*pluginv1.Download, outputs []*pluginv1.Output) error {
	seen := map[string]bool{}
	kept := map[string]bool{}
	cut := 0
	for _, download := range downloads {
		address, err := url.Parse(download.GetUrl())
		// What is refused for a user, a query or a fragment, or for
		// being no address, may hold a value, and is not repeated.
		switch {
		case err != nil:
			return fmt.Errorf("the shared action %q downloads what is no address", n)
		case address.User != nil:
			return fmt.Errorf("the shared action %q downloads from %s with a user written in its address, which is not a plain public https address", n, address.Host)
		case address.Fragment != "" || address.RawQuery != "" || address.ForceQuery:
			return fmt.Errorf("the shared action %q downloads from %s with a query or a fragment, which is not a plain public https address", n, address.Host)
		case address.Scheme != "https" || address.Host == "":
			return fmt.Errorf("the shared action %q downloads %q, which is not a plain public https address", n, download.GetUrl())
		case strings.ContainsAny(download.GetUrl(), "%?#\\") || address.Path == "" || address.Path != path.Clean(address.Path) || strings.Contains(address.Path+"/", "/../") || strings.Contains(address.Path+"/", "/./"):
			return fmt.Errorf("the shared action %q downloads %q, whose path is not plain: no escape, no \".\" or \"..\" step, no slash twice", n, download.GetUrl())
		case seen[download.GetUrl()]:
			return fmt.Errorf("the shared action %q downloads %s twice", n, download.GetUrl())
		}
		seen[download.GetUrl()] = true
		if download.GetSha512() != "" || download.GetFile() != "" {
			file := download.GetFile()
			rest, home := strings.CutPrefix(file, "~/")
			if !sha512Hex.MatchString(download.GetSha512()) || len(downloads) != 1 || download.GetSha256() != "" || download.GetInto() != "" || len(download.GetParts()) != 0 ||
				!home || !pattern.Local(rest) || path.Clean(rest) != rest || rest == "." || len(outputs) != 1 || outputs[0].GetPath() != file {
				return fmt.Errorf("the shared action %q must keep a single SHA-512 verified archive as its only home file", n)
			}
			continue
		}
		if len(download.GetParts()) > 0 {
			cut++
			if err := checkParts(n, download, outputs, kept); err != nil {
				return err
			}
			continue
		}
		if !sha256Hex.MatchString(download.GetSha256()) {
			return fmt.Errorf("the shared action %q downloads %s with the checksum %q, which is no hex sha256", n, download.GetUrl(), download.GetSha256())
		}
		rest, home := strings.CutPrefix(download.GetInto(), "~/")
		if !home || rest != "" && !pattern.Local(rest) {
			return fmt.Errorf("the shared action %q unpacks %s into %q, which is not a directory of its home", n, download.GetUrl(), download.GetInto())
		}
	}
	if cut != 0 && cut != len(downloads) {
		return fmt.Errorf("the shared action %q unpacks some of what it downloads and cuts parts of the rest; an action's downloads are all of one form", n)
	}
	return nil
}

// PartsAtMost is how many parts one download may be cut into.
const PartsAtMost = 16

// partEndsAtMost is the furthest a part may reach into a download: far
// past any file, and near enough that a worker's shell adds an offset
// and a length without wrapping.
const partEndsAtMost = 1 << 40

// checkParts holds a download that is cut into parts to the contract: no
// checksum or directory of the whole, and each part a run of at least
// one byte, the hex sha1 or sha256 of it, one and not both, and a file
// of the action's home that no other part of the action is kept as,
// written plainly as an output is, and left by the action: an output of
// its, or beneath one, or it would be cut, checked and thrown away.
func checkParts(n string, download *pluginv1.Download, outputs []*pluginv1.Output, kept map[string]bool) error {
	switch {
	case download.GetSha256() != "" || download.GetInto() != "":
		return fmt.Errorf("the shared action %q downloads %s whole and in parts; it is unpacked or cut, not both", n, download.GetUrl())
	case len(download.GetParts()) > PartsAtMost:
		return fmt.Errorf("the shared action %q cuts %s into %d parts, more than the %d allowed", n, download.GetUrl(), len(download.GetParts()), PartsAtMost)
	}
	for _, part := range download.GetParts() {
		rest, home := strings.CutPrefix(part.GetPath(), "~/")
		at := "~/" + path.Clean(rest)
		switch {
		case part.GetLength() == 0 || part.GetOffset() > partEndsAtMost || part.GetLength() > partEndsAtMost-part.GetOffset():
			return fmt.Errorf("the shared action %q cuts %d bytes at %d from %s, which is no run of bytes of a download", n, part.GetLength(), part.GetOffset(), download.GetUrl())
		case (part.GetSha1() == "") == (part.GetSha256() == ""):
			return fmt.Errorf("the shared action %q cuts a part from %s with a sha1 and a sha256 both, or neither; a part has one checksum", n, download.GetUrl())
		case part.GetSha1() != "" && !sha1Hex.MatchString(part.GetSha1()):
			return fmt.Errorf("the shared action %q cuts a part from %s with the checksum %q, which is no hex sha1", n, download.GetUrl(), part.GetSha1())
		case part.GetSha256() != "" && !sha256Hex.MatchString(part.GetSha256()):
			return fmt.Errorf("the shared action %q cuts a part from %s with the checksum %q, which is no hex sha256", n, download.GetUrl(), part.GetSha256())
		case !home || strings.HasSuffix(rest, "/") || !plainOutput(part.GetPath()):
			return fmt.Errorf("the shared action %q keeps a part of %s as %q, which is not a file of its home, written plainly", n, download.GetUrl(), part.GetPath())
		case !slices.ContainsFunc(outputs, func(output *pluginv1.Output) bool { return leaves(output.GetPath(), part.GetPath()) }):
			return fmt.Errorf("the shared action %q keeps a part of %s as %s, which is no output of its and beneath none", n, download.GetUrl(), part.GetPath())
		case kept[at]:
			return fmt.Errorf("the shared action %q keeps two parts as %s", n, at)
		}
		kept[at] = true
	}
	return nil
}

// leaves reports whether an output is a file, or holds it: the file
// itself, or a directory it is beneath.
func leaves(output, file string) bool {
	directory := strings.TrimSuffix(output, "/")
	return output == file || strings.HasPrefix(file, directory+"/")
}

// sha256Hex is a sha256 as a lock writes one: 64 lower-case hex digits.
var sha512Hex = regexp.MustCompile(`^[0-9a-f]{128}$`)
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// sha1Hex is a sha1 in hex: 40 lower-case digits.
var sha1Hex = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Placed returns where something an action is handed is placed, relative
// to the action's project: the dependency input's into with the name of
// what is handed put in, or, for "{root}", the way from the project to
// the handed project's own root. A name comes from the plugin of the
// project that hands it over, and one that would lead out of the project
// that is handed it is refused. A root is a place in one repository: a
// project of another is not placed by it, and a project is never placed
// over itself.
func Placed(into, coordinate, handedRepository, actionRepository, project, handedRoot string) (string, error) {
	if into == "{root}" {
		switch {
		case handedRepository != actionRepository:
			return "", fmt.Errorf("%q is of another repository, and is not placed at its root in this one", coordinate)
		case path.Clean(handedRoot) == path.Clean(project):
			return "", fmt.Errorf("%q is the project itself, and is not placed over it", coordinate)
		}
		rel, err := filepath.Rel(filepath.FromSlash("/"+project), filepath.FromSlash("/"+handedRoot))
		if err != nil {
			return "", err
		}
		return filepath.ToSlash(rel), nil
	}
	placed := strings.ReplaceAll(into, "{name}", coordinate)
	if !pattern.Local(placed) {
		return "", fmt.Errorf("%q, placed as %q says, would not be beneath the project it is handed to", coordinate, into)
	}
	return placed, nil
}

// CheckArrangement holds an Arrange answer to the contract: each file a
// plugin writes for its tool is a file of the project it was asked
// about, or one directly in a directory above the project, for the
// workspace the project is in: never the project itself, and never a
// file of a directory beside it, which may be another project's.
// Staging refuses one above the project in place of a workspace file
// the project reads. Each file is written once: one path said twice,
// however it is spelled, would leave the last without a word.
func CheckArrangement(plugin, root string, a *pluginv1.ArrangeResponse) error {
	written := make(map[string]bool, len(a.GetFiles()))
	for _, file := range a.GetFiles() {
		at := path.Clean(file.GetPath())
		if !pattern.Local(file.GetPath()) || at == "." || at == root || !(beneath(root, at) || ancestor(root, path.Dir(at))) {
			return fmt.Errorf("plugin %s: project %s: it writes %q, which is neither a file of the project nor one directly above it", plugin, root, file.GetPath())
		}
		if written[at] {
			return fmt.Errorf("plugin %s: project %s: it writes %s twice", plugin, root, at)
		}
		written[at] = true
	}
	return nil
}

// ancestor reports whether a directory is the project's own ancestor:
// the repository's root, or a directory the project is beneath.
func ancestor(project, directory string) bool {
	directory = path.Clean(directory)
	return directory == "." || directory == "" || (directory != project && beneath(directory, project))
}

// CheckRewrites holds an action's rewrite patterns to its project: each
// is a pattern of files beneath the project, and names no input set.
func CheckRewrites(what string, patterns []string) error {
	for _, each := range patterns {
		if strings.HasPrefix(each, "=") || !pattern.Valid(each) {
			return fmt.Errorf("%s rewrites %q, which is not a pattern of files beneath the project", what, each)
		}
	}
	return nil
}

// FindingsAtMost is the most findings a check may report.
const FindingsAtMost = 10000

// CheckReport holds what a plugin says a check found: each finding names
// a rule the plugin qualifies, says something, and names a file of the
// repository or none. The host binds the repository; a plugin that names
// one is wrong.
func CheckReport(plugin string, request *pluginv1.ReportRequest, response *pluginv1.ReportResponse) error {
	switch request.GetOf().(type) {
	case *pluginv1.ReportRequest_Check:
		if response.GetTest() != nil || len(response.GetExported()) > 0 {
			return fmt.Errorf("asked what a check found, it answers of another part: an answer says what it was asked")
		}
	case *pluginv1.ReportRequest_Test:
		if response.GetTest() == nil {
			return fmt.Errorf("asked whether tests ran, it says nothing of them")
		}
		if len(response.GetDiagnostics()) > 0 || len(response.GetExported()) > 0 {
			return fmt.Errorf("asked whether tests ran, it answers of another part: an answer says what it was asked")
		}
	case *pluginv1.ReportRequest_Export:
		if response.GetTest() != nil || len(response.GetDiagnostics()) > 0 {
			return fmt.Errorf("asked what an export holds, it answers of another part: an answer says what it was asked")
		}
	}
	if len(response.GetDiagnostics()) > FindingsAtMost {
		return fmt.Errorf("the report holds %d findings, more than the %d a check may have", len(response.GetDiagnostics()), FindingsAtMost)
	}
	for i, found := range response.GetDiagnostics() {
		what := fmt.Sprintf("the finding %d", i+1)
		if rule, qualified := strings.CutPrefix(found.GetRuleId(), plugin+"/"); !qualified || rule == "" {
			return fmt.Errorf("%s names the rule %q, which is not %s/<rule>", what, found.GetRuleId(), plugin)
		}
		if strings.TrimSpace(found.GetMessage()) == "" {
			return fmt.Errorf("%s says nothing", what)
		}
		if location := found.GetSourceLocation(); location != nil {
			if location.GetRepository() != "" {
				return fmt.Errorf("%s names the repository %q, which is the host's to name", what, location.GetRepository())
			}
			if !pattern.Local(location.GetPath()) {
				return fmt.Errorf("%s names %q, which is not a file of the repository", what, location.GetPath())
			}
			if location.GetLine() < 0 {
				return fmt.Errorf("%s names line %d", what, location.GetLine())
			}
		}
	}
	return nil
}

// programName is what an action that is a program is named: "run", a
// slash and what it runs.
var programName = regexp.MustCompile(`^run/[A-Za-z0-9._-]+$`)

// checkProgram holds an action that is a program to run to what one is:
// named for what it runs, a command with declared inputs or tools
// and no build outputs. What a program may say that is not served yet is
// refused by name, so that nothing said is taken and ignored.
func checkProgram(action *pluginv1.Action) error {
	n := action.GetName()
	switch {
	case len(n) > pattern.SharedNameAtMost:
		return fmt.Errorf("the program name %.40q... is %d bytes, more than the %d allowed", n, len(n), pattern.SharedNameAtMost)
	case !programName.MatchString(n) || strings.HasSuffix(n, "/.") || strings.HasSuffix(n, "/.."):
		return fmt.Errorf("the action %q is a program to run, and is not named run, a slash and what it runs", n)
	}
	return programBody(action, false)
}

// programBody holds a program to what a program is, whatever it is
// named: a plugin's program is named run/<what>, and an entity's own as
// it is written.
func programBody(action *pluginv1.Action, catalogInputs bool) error {
	n := action.GetName()
	arguments := action.GetCommand().GetArguments()
	switch {
	case len(action.GetOutputs()) > 0:
		return fmt.Errorf("the action %q is a program to run, and says it leaves something: nothing reads what a program leaves", n)
	case len(Dependencies(action.GetInputs())) > 0:
		return fmt.Errorf("the action %q is a program to run, and is handed what its project requires, which is not served yet", n)
	case len(arguments) == 0:
		return fmt.Errorf("the action %q is a program to run, and names no program", n)
	case !catalogInputs && len(action.GetInputs()) == 0 && len(action.GetTools()) == 0:
		return fmt.Errorf("the action %q is a program to run, and reads nothing: declare its executable input or tool", n)
	}
	// A path is relative to the project or the action's home. A bare
	// name must come from a declared tool.
	program := arguments[0]
	rest := strings.TrimPrefix(program, "~/")
	tool := len(action.GetTools()) > 0 && !strings.Contains(program, "/") && pattern.Local(program) && program != "."
	if !tool && (!strings.Contains(program, "/") || !pattern.Local(rest) || path.Clean(rest) != rest) {
		return fmt.Errorf("the action %q runs %q, which is not a plain path beneath the project or the action's home: declare a tool for a bare command", n, program)
	}
	// A name is one a shell can export, so that it is one name and
	// nothing else: "HOME=/x" as a name would set HOME after the host.
	for name := range action.GetCommand().GetEnvironment() {
		switch {
		case !testservice.Exportable(name):
			return fmt.Errorf("the action %q is a program to run that sets what is no name of a variable", n)
		case hostSets(name):
			return fmt.Errorf("the action %q is a program to run that sets %s, which the host sets", n, name)
		}
	}
	return nil
}

// hostSets reports whether a variable is one the host sets for whatever
// it runs: where programs are found, the home and the temporary
// directory. No command a plugin declares sets one.
func hostSets(name string) bool { return name == "PATH" || name == "HOME" || name == "TMPDIR" }

// CheckProgram applies the program contract, but for its name, to an
// entity's own programs, after their ordinary input and output
// validation: an entity's own action is named as it is written.
func CheckProgram(action *pluginv1.Action, catalogInputs bool) error {
	return programBody(action, catalogInputs)
}

// CheckFix holds a check's fix to it: a fix runs something and says
// what it may change; what may be changed is of a fix.
func CheckFix(what string, action *pluginv1.Action) error {
	check := action.GetCheck()
	switch {
	case check.GetFix() != nil && len(check.GetFix().GetArguments()) == 0:
		return fmt.Errorf("%s has a fix that runs nothing", what)
	case check.GetFix() != nil && len(check.GetRewrites()) == 0:
		return fmt.Errorf("%s has a fix, and says nothing it may change", what)
	case check.GetFix() == nil && len(check.GetRewrites()) > 0:
		return fmt.Errorf("%s says what it may change, and has no fix", what)
	}
	// The host sets where a fix's programs are found and what mise reads:
	// a fix that set them would find a program the host did not give it.
	for name := range check.GetFix().GetEnvironment() {
		if hostSets(name) || strings.HasPrefix(name, "MISE_") {
			return fmt.Errorf("%s has a fix that sets %s, which the host sets", what, name)
		}
	}
	return nil
}

// EditsAtMost is the most edits a reconciliation may answer with, and
// ValuesAtMost the most strings one edit may set.
const (
	EditsAtMost  = 1000
	ValuesAtMost = 10000
)

// CheckReconciliation holds a Reconcile answer to the contract: each
// edit is of a file the request named, of a document counted from zero,
// at a path of plain keys, with plain strings; and no two edits name one
// place. What the keys mean is the plugin's; the host writes them.
func CheckReconciliation(plugin string, request *pluginv1.ReconcileRequest, response *pluginv1.ReconcileResponse) error {
	wrong := func(format string, args ...any) error {
		return fmt.Errorf("plugin %s: reconcile: %s", plugin, fmt.Sprintf(format, args...))
	}
	manifests := map[string]bool{}
	for _, entity := range request.GetEntities() {
		manifests[entity.GetManifest()] = true
	}
	if len(response.GetEdits()) > EditsAtMost {
		return wrong("it answers %d edits, more than the %d allowed", len(response.GetEdits()), EditsAtMost)
	}
	seen := map[string]bool{}
	for _, edit := range response.GetEdits() {
		if !manifests[edit.GetPath()] {
			return wrong("it edits %q, which is no file of the entities asked about", edit.GetPath())
		}
		if edit.GetDocument() < 0 {
			return wrong("it edits document %d of %s", edit.GetDocument(), edit.GetPath())
		}
		if len(edit.GetKeys()) == 0 || len(edit.GetKeys()) > 16 {
			return wrong("it edits %s at a path of %d keys; one to sixteen are allowed", edit.GetPath(), len(edit.GetKeys()))
		}
		for _, key := range edit.GetKeys() {
			if !printable(key) || len(key) > 256 {
				return wrong("it edits %s at a key %q, which is not a plain key", edit.GetPath(), key)
			}
		}
		if len(edit.GetValues()) > ValuesAtMost {
			return wrong("it sets %d values at %s, more than the %d allowed", len(edit.GetValues()), edit.GetPath(), ValuesAtMost)
		}
		for _, value := range edit.GetValues() {
			if !printable(value) || len(value) > 4096 {
				return wrong("it sets %q at %s, which is not a plain string", value, edit.GetPath())
			}
		}
		place := fmt.Sprintf("%s\x00%d\x00%s", edit.GetPath(), edit.GetDocument(), strings.Join(edit.GetKeys(), "\x00"))
		if seen[place] {
			return wrong("it edits %s at %v twice", edit.GetPath(), edit.GetKeys())
		}
		seen[place] = true
	}
	return nil
}

// printable reports whether a string is one line of printable text.
func printable(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// CheckService holds what a plugin answered of a service to what it was
// asked: a service, with each thing the entity wrote as it was written,
// whole. A person's word is not a plugin's to change, and a plugin that
// dropped or altered one would start something its entity did not say.
// What a service must be beyond that is held by whoever starts it.
func CheckService(plugin string, request *pluginv1.ServiceRequest, response *pluginv1.ServiceResponse) error {
	answered, written := response.GetService(), request.GetWritten()
	if answered == nil {
		return fmt.Errorf("plugin %s was asked how %s is started, and answered nothing", plugin, request.GetName())
	}
	changed := func(what string) error {
		return fmt.Errorf("plugin %s changed the %s that was written for a service of %s: what an entity writes is kept as it is", plugin, what, request.GetName())
	}
	switch {
	case written.GetImage() != "" && answered.GetImage() != written.GetImage():
		return changed("image")
	case len(written.GetArguments()) > 0 && !slices.Equal(answered.GetArguments(), written.GetArguments()):
		return changed("arguments")
	case len(written.GetPorts()) > 0 && !maps.Equal(answered.GetPorts(), written.GetPorts()):
		return changed("ports")
	case len(written.GetEnvironment()) > 0 && !maps.Equal(answered.GetEnvironment(), written.GetEnvironment()):
		return changed("environment")
	case written.GetTimeout() != nil && !proto.Equal(answered.GetTimeout(), written.GetTimeout()):
		return changed("ready-timeout")
	case len(written.GetExports()) > 0 && !maps.Equal(answered.GetExports(), written.GetExports()):
		return changed("exports")
	case len(written.GetEndpoints()) > 0 && !maps.Equal(answered.GetEndpoints(), written.GetEndpoints()):
		return changed("endpoints")
	case len(written.GetApis()) > 0 && !maps.EqualFunc(answered.GetApis(), written.GetApis(), func(a, b *typev1.ServiceApi) bool { return proto.Equal(a, b) }):
		return changed("apis")
	case len(written.GetReady()) > 0 && !slices.EqualFunc(answered.GetReady(), written.GetReady(), func(a, b *typev1.ServiceReady) bool { return proto.Equal(a, b) }):
		return changed("ready")
	case written.GetUser() != "" && answered.GetUser() != written.GetUser():
		return changed("user")
	case len(written.GetWritable()) > 0 && !slices.Equal(answered.GetWritable(), written.GetWritable()):
		return changed("writable")
	}
	return nil
}

// CheckExcerpt holds an Excerpt answer to the contract: an excerpt for
// each file asked about, in the same order and by the same path.
func CheckExcerpt(plugin string, asked *pluginv1.ExcerptRequest, answer *pluginv1.ExcerptResponse) error {
	if len(answer.GetFiles()) != len(asked.GetFiles()) {
		return fmt.Errorf("plugin %s excerpted %d files, asked %d", plugin, len(answer.GetFiles()), len(asked.GetFiles()))
	}
	for i, file := range answer.GetFiles() {
		if file.GetValue() == nil {
			return fmt.Errorf("plugin %s omitted excerpt for %q", plugin, asked.Files[i].GetPath())
		}
		if file.GetPath() != asked.GetFiles()[i].GetPath() {
			return fmt.Errorf("plugin %s answered an excerpt out of the order it was asked: the %dth is of another file", plugin, i+1)
		}
	}
	return nil
}
