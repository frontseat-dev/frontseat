package evaluate

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// notFixtures leaves out what is beneath a testdata directory: a
// fixture, to every plugin, and no configuration of the repository.
const notFixtures = "!**/testdata/**"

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
		return &model.Mistake{Repository: claim.Repository, Rule: "catalog/ownership-not-said", Message: fmt.Sprintf("%s generates %s, and which of its files are generated is said by neither its plugin nor the Component that owns it", claim.Producer, path.Join(claim.Repository, claim.Directory)), Help: "Have the Component that owns the directory say which of its files are generated, in its catalog file: spec.frontseat.generated: [{directory: <relative to that file>, files: [<patterns>]}]."}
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
		for _, claim := range out.Generated {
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
	for i, repository := range names {
		for _, said := range configurations[i].Generated() {
			if len(said.Files) == 0 && said.CheckedIn == nil {
				continue
			}
			if !slices.ContainsFunc(out.Generated, func(claim plan.GeneratedSource) bool {
				return claim.Repository == repository && path.Clean(claim.Directory) == said.Directory
			}) {
				return &model.Mistake{Repository: said.Repository, File: said.File, Line: said.Line, Rule: "catalog/generated", Message: fmt.Sprintf("%s says what is generated of %s, and nothing generates it", said.Entity, path.Join(repository, said.Directory))}
			}
		}
	}
	return nil
}
