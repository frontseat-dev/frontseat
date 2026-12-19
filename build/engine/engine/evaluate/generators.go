package evaluate

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/catalog"
	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// notFixtures leaves out what is beneath a testdata directory: a
// fixture, to every plugin, and no configuration of the repository.
const notFixtures = "!**/testdata/**"

// declaredGenerators gives each plugin the generator configurations
// the repository's Components declare (spec.frontseat.generators) that
// its patterns select. A declaration of a file that is not there, or
// that no plugin the repository lists generates from, is refused at its
// line; so is one two plugins' patterns select.
func declaredGenerators(ctx context.Context, view repositoryView, configured *config.Repository, selected []*pluginhost.Plugin) (map[string][]config.Generator, error) {
	declared := configured.Generators()
	if len(declared) == 0 {
		return nil, nil
	}
	out := map[string][]config.Generator{}
	for _, generator := range declared {
		wrong := func(format string, args ...any) error {
			return &model.Mistake{Repository: generator.Repository, File: generator.Catalog, Line: generator.Line, Rule: "catalog/generators", Message: fmt.Sprintf(format, args...)}
		}
		_, there, err := view.Digest(ctx, generator.File)
		if err != nil {
			return nil, err
		}
		if !there {
			return nil, wrong("spec.frontseat.generators names %s, which is not there", generator.File)
		}
		var by []string
		for _, plugin := range selected {
			if patterns := plugin.Description.GetGeneratorConfigurations(); len(patterns) > 0 && pattern.Select(patterns, generator.File) {
				by = append(by, plugin.Description.GetName())
			}
		}
		switch len(by) {
		case 0:
			return nil, wrong("spec.frontseat.generators names %s, which no plugin the repository lists generates from", generator.File)
		case 1:
		default:
			return nil, wrong("spec.frontseat.generators names %s, which the plugins %s each generate from: a configuration is one plugin's", generator.File, strings.Join(by, " and "))
		}
		out[by[0]] = append(out[by[0]], generator)
	}
	return out, nil
}

// generatedFrom holds every generator configuration a Component declared
// to be generated from: a producer of the plugin it was given to, in the
// project of the directory it is run in, names it. One that none names
// the plugin did not serve, and it is refused at its line: a declared
// configuration is never passed over.
func generatedFrom(repository string, declared map[string][]config.Generator, claims []plan.GeneratedSource, actions []plan.Action) error {
	for _, plugin := range sortedKeys(declared) {
		for _, generator := range declared[plugin] {
			named := slices.ContainsFunc(claims, func(claim plan.GeneratedSource) bool {
				return claim.Repository == repository && claim.Producer.Plugin == plugin && claim.Configuration == generator.File && claim.Producer.Path == path.Join(repository, generator.Directory)
			}) || slices.ContainsFunc(actions, func(action plan.Action) bool {
				return action.Repository == repository && action.Label.Plugin == plugin && action.Declared.GetChanges().GetConfiguration() == generator.File && action.Label.Path == path.Join(repository, generator.Directory)
			})
			if named {
				continue
			}
			where := "the directory that holds it"
			if generator.Directory != path.Dir(generator.File) {
				where = "/" + generator.Directory
				if generator.Directory == "" {
					where = "the repository's root"
				}
			}
			return &model.Mistake{Repository: generator.Repository, File: generator.Catalog, Line: generator.Line, Rule: "catalog/generators", Message: fmt.Sprintf("the %s plugin generates nothing from %s, run in %s: it does not serve it", plugin, generator.File, where)}
		}
	}
	return nil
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
// from it, or, where nothing does, what would make it take part: once
// the workspace's entities are known.
func (out *Evaluation) found() {
	owners := graph.Owning(out.Entities)
	out.Found = make([]plan.Found, 0, len(out.configurations))
	for _, selected := range out.configurations {
		found := plan.Found{Repository: selected.repository, File: selected.file, Plugin: selected.plugin}
		for _, claim := range out.Generated {
			if claim.Repository == selected.repository && claim.Configuration == selected.file && !slices.Contains(found.Producers, claim.Producer) {
				found.Producers = append(found.Producers, claim.Producer)
			}
		}
		// One that generates in place names its configuration itself.
		for _, action := range out.Actions {
			if action.Repository == selected.repository && action.InPlace() && action.Declared.GetChanges().GetConfiguration() == selected.file && !slices.Contains(found.Producers, action.Label) {
				found.Producers = append(found.Producers, action.Label)
			}
		}
		if len(found.Producers) == 0 {
			found.Enable = out.enabling(owners, selected.repository, selected.file)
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
}

// enabling is the line that makes a generator configuration take part,
// run in the directory that holds it, and the catalog file it is
// written in: the one of the Component that owns its directory.
func (out *Evaluation) enabling(owners graph.Owners, repository, file string) string {
	directory := path.Dir(file)
	owner, owned := owners.Of(path.Join(repository, directory))
	if !owned || owner.Repository != repository || owner.Ref.Kind != entity.KindComponent {
		return fmt.Sprintf("no Component owns %s to declare it: the catalog file of a Component whose directory holds it says spec.frontseat.generators: [<the file, relative to it>]", path.Join(repository, directory))
	}
	written := file
	if owner.Root != "" {
		written = strings.TrimPrefix(file, owner.Root+"/")
	}
	manifest := path.Join(owner.Root, catalog.File)
	for _, d := range out.descriptors {
		if d.Repository == repository && d.Ref == owner.Ref && d.Manifest != "" {
			manifest = d.Manifest
			break
		}
	}
	return fmt.Sprintf("spec.frontseat.generators: [%s] in %s", written, path.Join(repository, manifest))
}

// ownedGenerators holds what Components say of generation to what is
// theirs to say: a generator configuration is declared by the Component
// that owns its directory, and what is said of a generated directory's
// files or copy is said of one something generates, so that nothing said
// is passed over.
func ownedGenerators(out Evaluation, configurations []*config.Repository, names []string) error {
	owners := graph.Owning(out.Entities)
	for i, repository := range names {
		for _, generator := range configurations[i].Generators() {
			directory := path.Join(repository, path.Dir(generator.File))
			owner, owned := owners.Of(directory)
			if !owned || owner.Repository != repository || owner.Ref != generator.Entity {
				whose := "no Component's"
				if owned {
					whose = owner.Ref.String() + "'s"
				}
				return &model.Mistake{Repository: generator.Repository, File: generator.Catalog, Line: generator.Line, Rule: "catalog/generators", Message: fmt.Sprintf("%s declares %s, whose directory is not its own but %s", generator.Entity, path.Join(repository, generator.File), whose)}
			}
		}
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
