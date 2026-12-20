package evaluate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// notFixtures leaves out what is beneath a testdata directory: a
// fixture, to every plugin, and no configuration of the repository.
const notFixtures = "!**/testdata/**"

// claims are what generators say they generate, those of generators
// refused for it among them.
func (out *Evaluation) claims() []plan.GeneratedSource {
	if len(out.withheld) == 0 {
		return out.Generated
	}
	all := slices.Clone(out.Generated)
	for _, each := range out.withheld {
		all = append(all, each.claim)
	}
	return all
}

// sortedKeys are a map's keys, in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ownGenerated is what an entity's own action says it generates
// (generates), as the host holds a plugin's generated source: the same
// check, of a project the host makes of the action.
func ownGenerated(repository string, own config.Action) ([]plan.GeneratedSource, error) {
	if len(own.Generates) == 0 {
		return nil, nil
	}
	declared := &pluginv1.Action{Name: own.Name}
	for _, output := range own.Outputs {
		declared.Outputs = append(declared.Outputs, &pluginv1.Output{Path: output})
	}
	project := &pluginv1.Project{Root: own.Directory, Actions: []*pluginv1.Action{declared}}
	if project.Root == "" {
		project.Root = "."
	}
	out := make([]plan.GeneratedSource, 0, len(own.Generates))
	for _, said := range own.Generates {
		wrong := func(err error) error {
			return &model.Mistake{Repository: own.Repository, File: own.File, Line: said.Line, Message: fmt.Sprintf("the action %s: %v", own.Name, err)}
		}
		one := &pluginv1.GeneratedSource{Action: own.Name, Output: said.Output, Directory: said.Into, Patterns: said.Files}
		project.GeneratedSources = []*pluginv1.GeneratedSource{one}
		if err := pluginhost.CheckGenerated(project); err != nil {
			return nil, wrong(err)
		}
		if err := pluginhost.CheckGeneratedPatterns("generates files", said.Files); err != nil {
			return nil, wrong(err)
		}
		for _, before := range out {
			if before.Output == said.Output {
				return nil, wrong(fmt.Errorf("it says %s goes into the source twice", said.Output))
			}
		}
		out = append(out, plan.GeneratedSource{
			Repository: repository, ProjectRoot: own.Directory, Directory: path.Join(own.Directory, said.Into),
			Output: said.Output, Patterns: slices.Clone(said.Files),
			Producer: model.Label{Path: path.Join(repository, own.Directory), Plugin: customPlugin, Name: own.Name},
		})
	}
	return out, nil
}

// withheld is a claim of a generator the host refused for a mistake in
// what it claims, and why.
type withheld struct {
	claim plan.GeneratedSource
	why   string
}

// claim takes what a generator says it generates into the evaluation,
// given what the Component that owns its directory says of it (ownedBy):
// a claim whose files no one says refuses its generator (withhold), and
// one of a generator refused already is withheld with it.
func (out *Evaluation) claim(claim plan.GeneratedSource) error {
	err := out.ownedBy(&claim)
	var mistake *model.Mistake
	switch {
	case err == nil && !out.withholds(claim.Producer):
		out.Generated = append(out.Generated, claim)
	case err == nil:
		out.withheld = append(out.withheld, withheld{claim: claim, why: out.whyWithheld(claim.Producer)})
	case errors.As(err, &mistake) && mistake.Rule == ownershipNotSaid:
		out.withhold(claim, mistake.Message)
	default:
		return err
	}
	return nil
}

// withhold refuses a generator for a mistake in what it claims, which
// fails what reaches it and nothing else: each claim of it is dropped,
// so that it binds and obstructs nothing, and kept, with why, to refuse
// its action and fail each project that holds a directory it says it
// writes (refuseWithheld).
func (out *Evaluation) withhold(claim plan.GeneratedSource, why string) {
	if prior := out.whyWithheld(claim.Producer); prior != "" {
		why = prior
	}
	keep := func(claim plan.GeneratedSource) {
		if !slices.ContainsFunc(out.withheld, func(each withheld) bool {
			return each.claim.Producer == claim.Producer && each.claim.Repository == claim.Repository && each.claim.Directory == claim.Directory && each.claim.Output == claim.Output
		}) {
			out.withheld = append(out.withheld, withheld{claim: claim, why: why})
		}
	}
	keep(claim)
	out.Generated = slices.DeleteFunc(out.Generated, func(other plan.GeneratedSource) bool {
		if other.Producer != claim.Producer {
			return false
		}
		keep(other)
		return true
	})
}

// withholds says whether a generator is refused for what it claims.
func (out *Evaluation) withholds(producer model.Label) bool {
	return out.whyWithheld(producer) != ""
}

// whyWithheld is why a generator is refused for what it claims, the
// first said; empty where it is not.
func (out *Evaluation) whyWithheld(producer model.Label) string {
	for _, each := range out.withheld {
		if each.claim.Producer == producer {
			return each.why
		}
	}
	return ""
}

// overlapping refuses each pair of generators whose claims meet: two
// regions that are one directory, or one within the other, which no
// binding can tell apart (plan.BindGenerated).
func (out *Evaluation) overlapping() {
	type met struct {
		claim plan.GeneratedSource
		why   string
	}
	var refused []met
	for i, claim := range out.Generated {
		for _, before := range out.Generated[:i] {
			if claim.Repository != before.Repository || !plan.Meet(claim.Directory, before.Directory) {
				continue
			}
			why := fmt.Sprintf("%s and %s claim overlapping generated source directories %s and %s", before.Producer, claim.Producer, before.Directory, claim.Directory)
			refused = append(refused, met{before, why}, met{claim, why})
		}
	}
	// Each producer of a pair is refused, the pairs found among every
	// claim as it was, so that no third escapes for the order they came in.
	for _, each := range refused {
		out.withhold(each.claim, each.why)
	}
}

// refuseWithheld refuses the action of each generator refused for what
// it claims, saying why, and fails each project that would read what it
// claimed: the project of each action that would be given it
// (plan.Takes), the deepest of its repository that holds its directory,
// and each within that directory, of every plugin there. What reaches
// one is refused with why (reachingUnplanned), as what reaches a project
// that could not be planned is, so that nothing compiles the checkout's
// copy of a region whose generator is wrong.
func (out *Evaluation) refuseWithheld(ctx context.Context, src Source) error {
	for _, each := range out.withheld {
		for i := range out.Actions {
			action := &out.Actions[i]
			if action.Label != each.claim.Producer || action.IsRefused() {
				continue
			}
			// Refused, it is still the generator of its configuration,
			// held where a build reaches its project and kept by a
			// generate (plan.Producers), as a plugin's refused generator is.
			declared := proto.CloneOf(action.Declared)
			declared.Refusal = &status.Status{Code: int32(codes.FailedPrecondition), Message: each.why}
			declared.Changes = &pluginv1.Changes{Configuration: each.claim.Configuration}
			action.Declared = declared
		}
		type at struct{ repository, root string }
		failing := map[at]bool{}
		directory := path.Clean(each.claim.Directory)
		deepest := ""
		for _, project := range out.Projects {
			root := path.Clean(project.Root)
			if project.Repository != each.claim.Repository {
				continue
			}
			if plan.Beneath(directory, root) && len(root) >= len(deepest) {
				deepest = root
			}
			if plan.Beneath(root, directory) {
				failing[at{project.Repository, root}] = true
			}
		}
		if deepest != "" {
			failing[at{each.claim.Repository, deepest}] = true
		}
		// The files of the checkout the claim would have hidden, which
		// what reads them is given now.
		listed := each.claim.Patterns
		if len(listed) == 0 {
			listed = []string{"**"}
		}
		held, err := src.Within(ctx, each.claim.Repository, directory, listed)
		if err != nil {
			return err
		}
		var covered []string
		for _, file := range held {
			if len(each.claim.Patterns) == 0 || each.claim.Covers(each.claim.Repository, file) {
				covered = append(covered, file)
			}
		}
		for _, action := range out.Actions {
			if action.IsShared() || action.Label == each.claim.Producer {
				continue
			}
			if plan.Takes(action, each.claim) {
				failing[at{action.Repository, path.Clean(action.ProjectRoot)}] = true
			}
			// One that reads the checkout's files there, its claim gone, is
			// refused itself, whatever project it is of or none.
			if plan.ReadsWithin(action, each.claim.Repository, covered) {
				if out.readersWithheld == nil {
					out.readersWithheld = map[model.Label]string{}
				}
				if _, said := out.readersWithheld[action.Label]; !said {
					out.readersWithheld[action.Label] = each.why
				}
				if out.Unplanned == nil {
					out.Unplanned = map[model.ProjectRef]string{}
				}
				ref := model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)
				if _, said := out.Unplanned[ref]; !said {
					out.Unplanned[ref] = each.why
				}
			}
		}
		for i := range out.Projects {
			project := &out.Projects[i]
			if !failing[at{project.Repository, path.Clean(project.Root)}] {
				continue
			}
			if project.Failure == "" {
				project.Failure = each.why
			}
			if out.Unplanned == nil {
				out.Unplanned = map[model.ProjectRef]string{}
			}
			out.Unplanned[project.Ref()] = project.Failure
		}
	}
	return nil
}

// ownershipNotSaid is the rule of a claim whose files neither its
// plugin nor the Component that owns its directory says.
const ownershipNotSaid = "catalog/ownership-not-said"

// ownedBy gives a claim what the Component that owns its directory says
// of it (spec.frontseat.generated): which of its files are generated,
// added to what the producer says, and whether the checkout keeps a
// copy. A claim whose files neither says is refused: what is hidden,
// compared, written and deleted there is known, never guessed.
func (out *Evaluation) ownedBy(claim *plan.GeneratedSource) error {
	for _, said := range out.said[claim.Repository] {
		if said.Directory != path.Clean(claim.Directory) {
			continue
		}
		for _, file := range said.Files {
			if !slices.Contains(claim.Patterns, file) {
				claim.Patterns = append(claim.Patterns, file)
			}
		}
		switch {
		case said.CheckedIn == nil:
		case *said.CheckedIn:
			claim.Kept = plan.KeptAlways
		default:
			claim.Kept = plan.KeptNever
		}
		if len(said.Files) > 0 {
			if err := pluginhost.CheckGeneratedPatterns("generated files", said.Files); err != nil {
				return &model.Mistake{Repository: said.Repository, File: said.File, Line: said.Line, Message: err.Error()}
			}
		}
	}
	if len(claim.Patterns) == 0 {
		return &model.Mistake{Repository: claim.Repository, Rule: ownershipNotSaid, Message: fmt.Sprintf("%s generates %s, and which of its files are generated is said by neither its plugin nor the Component that owns it", claim.Producer, path.Join(claim.Repository, claim.Directory)), Help: "Have the Component that owns the directory say which of its files are generated, in its catalog file: spec.frontseat.generated: [{directory: <relative to that file>, files: [<patterns>]}]."}
	}
	return nil
}

// selectedConfiguration is a file a plugin's patterns of generator
// configurations select.
type selectedConfiguration struct {
	repository, file, plugin string
}

// selectConfigurations lists, of one repository, the files the patterns
// of generator configurations of the plugins it lists select, beneath
// no testdata directory.
func (out *Evaluation) selectConfigurations(ctx context.Context, view repositoryView, selected []*pluginhost.Plugin) error {
	for _, plugin := range selected {
		patterns := plugin.Description.GetGeneratorConfigurations()
		if len(patterns) == 0 {
			continue
		}
		files, err := view.Glob(ctx, "", append(slices.Clone(patterns), notFixtures))
		if err != nil {
			return err
		}
		for _, file := range files {
			out.configurations = append(out.configurations, selectedConfiguration{repository: view.repository, file: file, plugin: plugin.Description.GetName()})
		}
	}
	return nil
}

// found says of each generator configuration selected what generates
// from it, once the workspace's actions are known: every one takes part,
// and one no action names is its plugin's mistake, which fails the
// evaluation, naming the plugin and the file.
func (out *Evaluation) found() error {
	out.Found = make([]plan.Found, 0, len(out.configurations))
	for _, selected := range out.configurations {
		found := plan.Found{Repository: selected.repository, File: selected.file, Plugin: selected.plugin}
		for _, claim := range out.claims() {
			if claim.Repository == selected.repository && claim.Configuration == selected.file && !slices.Contains(found.Producers, claim.Producer) {
				found.Producers = append(found.Producers, claim.Producer)
			}
		}
		// One that generates in place, or that its plugin refuses, names
		// its configuration itself.
		for _, action := range out.Actions {
			if action.Repository == selected.repository && action.InPlace() && action.Declared.GetChanges().GetConfiguration() == selected.file && !slices.Contains(found.Producers, action.Label) {
				found.Producers = append(found.Producers, action.Label)
			}
		}
		if len(found.Producers) == 0 {
			return &model.Mistake{Repository: selected.repository, File: selected.file, Rule: "plugin/generator-not-named", Message: fmt.Sprintf("the %s plugin's patterns of generator configurations select %s, and no action of it generates from it: every one it selects takes part, and it declares the action that generates from it, or refuses that action", selected.plugin, path.Join(selected.repository, selected.file))}
		}
		out.Found = append(out.Found, found)
	}
	sort.SliceStable(out.Found, func(i, j int) bool {
		a, b := out.Found[i], out.Found[j]
		if a.Repository != b.Repository {
			return a.Repository < b.Repository
		}
		return a.File < b.File
	})
	return nil
}

// ownedGenerators holds what Components say of generation to what is
// theirs to say: what is said of a generated directory's files or copy
// is said of one something generates, so that nothing said is passed
// over.
func ownedGenerators(out Evaluation, configurations []*config.Repository, names []string) error {
	// A template its plugin refuses claims nothing: what is said of a
	// directory beneath its project is said of what it would generate.
	refused := func(repository, directory string) bool {
		return slices.ContainsFunc(out.Actions, func(action plan.Action) bool {
			return action.Repository == repository && action.IsRefused() && action.InPlace() && plan.Beneath(directory, path.Clean(action.ProjectRoot))
		})
	}
	for i, repository := range names {
		for _, said := range configurations[i].Generated() {
			if len(said.Files) == 0 && said.CheckedIn == nil || refused(repository, said.Directory) {
				continue
			}
			if !slices.ContainsFunc(out.claims(), func(claim plan.GeneratedSource) bool {
				return claim.Repository == repository && path.Clean(claim.Directory) == said.Directory
			}) {
				return &model.Mistake{Repository: said.Repository, File: said.File, Line: said.Line, Rule: "catalog/generated", Message: fmt.Sprintf("%s says what is generated of %s, and nothing generates it", said.Entity, path.Join(repository, said.Directory))}
			}
		}
	}
	return nil
}
