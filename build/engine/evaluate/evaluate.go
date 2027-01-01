package evaluate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"path"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/catalog"
	"github.com/frontseat-dev/frontseat/build/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/internal/yamlnode"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/pins"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/wire"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Evaluation is what there is to build in a workspace.
type Evaluation struct {
	// Actions are its actions, in the order the repositories, their
	// plugins and the plugins' projects gave them, and after those the
	// host's own.
	Actions []plan.Action
	// Evaluations are the actions that ask a project's own tool what the
	// project is made of (pluginv1.Evaluate): no step of a build, but what
	// runs, with what it reads of Actions, before its project is planned
	// (planner.planned).
	Evaluations []plan.Action
	// Root is the one root every action of the grid runs at, as Plan is
	// told it (Context.root).
	Root              string
	ExecutionPlatform string
	// Unplanned are the projects whose evaluation failed, or what it read
	// before it ran, each with why: each project of a directory apart,
	// whatever plugin it is of.
	Unplanned map[model.ProjectRef]string
	// reaching are the projects that reach one of Unplanned, and reaches
	// the actions that read what the Plan of one would have declared,
	// each with why (reachingUnplanned); servicesUnplanned are the tests
	// a service's program of one is kept from.
	reaching          map[model.ProjectRef]string
	reaches           map[model.Label]string
	servicesUnplanned map[model.Label]string
	// refusedGenerators are, by repository, why a generator of it is
	// refused, which fails what selects anything of it
	// (refusedRepositories).
	refusedGenerators map[string]string
	// Projects are its projects, each with the options it is built with.
	Projects []graph.Project
	// Generated sources are discovered before consumer analysis.
	Generated []plan.GeneratedSource
	// withheld are the claims of the generators the host refused for a
	// mistake in what they claim, each with why (withhold): none of them
	// is in Generated.
	withheld      []withheld
	producerReads []observedGeneration
	// said is what each repository's Components say of their generated
	// directories (spec.frontseat.generated): which of its files are
	// generated, and whether the checkout keeps a copy, which every claim
	// of the directory is given as it is admitted (ownedBy).
	said map[string][]config.Generated
	// Found are the generator configurations the plugins' patterns
	// select, each with the actions that generate from it, in the order
	// of their repositories and files.
	Found []plan.Found
	// configurations are the files the plugins' patterns of generator
	// configurations selected, by repository, for Found.
	configurations []selectedConfiguration
	// Entities are the entities the workspace holds, each with where it
	// lives.
	Entities []record.Located
	// missingParents are retained for queries and diagnosed on build selection.
	missingParents []config.MissingParent
	// Catalog is the graph of catalog facts, separate from source ownership.
	Catalog     *catalog.Graph
	descriptors []catalog.Descriptor
	// Graph says which project provides what each requires.
	Graph *graph.Graph
	// Releases are what entities say of how they are released, and
	// Listed the plugins each repository lists.
	Releases []config.Release
	Listed   map[string][]string
	// DependsOn is what each entity depends on, as the source says.
	DependsOn map[entity.Ref][]entity.Ref
	// Asked is how many times a plugin was asked, and Again how many
	// times what one had answered before was given again in place of
	// asking it.
	Asked, Again int
	// shared are the shared actions taken so far, by label: where each
	// is in Actions and which project declared it first.
	shared map[model.Label]sharedAt
	// sharing is where a shared action is encoded to be compared with
	// the one taken (share), kept to be written over by the next.
	sharing []byte
	// planning is what is kept where an action is given the whole of its
	// repository, or a project has evaluations; nil where none does.
	planning *basis
}

// sharedAt is a shared action as it was first declared: the
// declaration, the project that declared it, and its encoding, by which
// another declaration of it is known to be alike. It is kept itself, and
// not by where it is among the actions, which planning moves as it
// takes a project's own actions out and admits them again.
type sharedAt struct {
	declared *pluginv1.Action
	root     string
	wire     []byte
}

// encoded is a shared action's encoding, the same for two declarations
// that are alike but where a field the host does not know is kept in
// another order: every project of a repository declares the same shared
// actions, and comparing them as messages costs far more than comparing
// their bytes, which is done first. It is appended to buffer.
func encoded(buffer []byte, declared *pluginv1.Action) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.MarshalAppend(buffer, declared)
}

// actionInputs resolves sources and producer names relative to the action root.
func actionInputs(repository, root, name string, inputs []*pluginv1.Input) ([]string, []plan.Reference, error) {
	patterns, named := pluginhost.SplitInputs(inputs)
	var references []plan.Reference
	if len(named) > 0 {
		references = make([]plan.Reference, 0, len(named))
	}
	for _, input := range named {
		reference, err := model.ParseReference(repository, root, input)
		if err != nil {
			return nil, nil, err
		}
		references = append(references, plan.Reference{Reference: reference, Plugin: name, Shared: repository})
	}
	return patterns, references, nil
}

// share takes a shared action a project declared. The first project to
// declare it gives it to the run; another that declares it alike shares
// it, and one that declares it differently is refused, naming both: the
// two lock one thing differently, and one action cannot be both. It is
// given no project's context: it belongs to none.
func (out *Evaluation) share(repository, plugin, root string, declared *pluginv1.Action) error {
	label := model.Label{Path: repository, Plugin: plugin, Name: declared.GetName()}
	// Its directory is its repository's, where the repository's tool
	// pins are staged: a file of its own there would stand in their place.
	for _, file := range declared.GetFiles() {
		if slices.Contains(pins.Files, path.Clean(file.GetPath())) {
			return &model.Mistake{Message: fmt.Sprintf("plugin %s: %s is given %s, which is where the repository's tool pins are", plugin, label, path.Clean(file.GetPath()))}
		}
	}
	wire, err := encoded(out.sharing[:0], declared)
	if err != nil {
		return err
	}
	out.sharing = wire
	if first, taken := out.shared[label]; taken {
		// Alike by its encoding, as every project's almost always is;
		// and alike as a message, which an encoding of fields the host
		// does not know, kept in another order, may be still.
		if bytes.Equal(first.wire, wire) || proto.Equal(first.declared, declared) {
			return nil
		}
		roots := []string{path.Join(repository, first.root), path.Join(repository, root)}
		sort.Strings(roots)
		if declared.GetSharedBuild() != nil {
			return &model.Mistake{Message: fmt.Sprintf("%s is declared differently by the projects at %q and %q, and one shared build cannot be both", label, roots[0], roots[1])}
		}
		return &model.Mistake{Message: fmt.Sprintf("%s is declared differently by the projects at %q and %q: they lock it differently, and one fetch cannot be both", label, roots[0], roots[1])}
	}
	action := plan.Action{Label: label, Repository: repository, Declared: declared}
	if len(declared.GetInputs()) > 0 {
		patterns, refs, err := actionInputs(repository, "", plugin, declared.GetInputs())
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		action.References = refs
		if len(patterns) > 0 {
			action.Sources = []pattern.Group{{Patterns: patterns, Committed: true}}
		}
	}
	if out.shared == nil {
		out.shared = map[model.Label]sharedAt{}
	}
	out.shared[label] = sharedAt{declared: declared, root: root, wire: slices.Clone(wire)}
	out.Actions = append(out.Actions, action)
	return nil
}

// count counts a plugin's answer: one it gave now, or one given again.
func (e *Evaluation) count(again bool) {
	if again {
		e.Again++
		return
	}
	e.Asked++
}

// Evaluate asks, of each repository, the plugins it lists what there is
// to build in it. A plugin is asked about each directory where a file
// matches its interests, with the options that hold for that directory.
//
// Each repository is read on its own: what one says of how it is built
// does not reach another. The profile is the way the source is to be
// built; a plugin declares the commands of that profile.
//
// The entities are those the workspace holds. What each depends on is
// folded from what the plugins found, and an entity's catalog file is
// held to it.
//
// A mistake in what a repository or an entity says, two projects of one
// repository that provide one coordinate, or a requirement that two
// repositories provide and its own does not, is a *model.Mistake.
func Evaluate(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, profile typev1.Profile, entities []record.Located) (Evaluation, error) {
	return evaluate(ctx, src, plugins, answers, profile, entities, "", "")
}

// evaluate is Evaluate, with every plugin told the one root every action
// of the grid runs at (Context.root), from Analyze on: what a plugin
// declares names the root where its tool needs where it runs.
func evaluate(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root, platform string) (Evaluation, error) {
	return evaluateWithMetadata(ctx, src, plugins, answers, profile, entities, root, platform, nil)
}

func evaluateWithMetadata(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root, platform string, metadata *metadataPhase) (Evaluation, error) {
	out := Evaluation{Entities: entities, Listed: map[string][]string{}, Root: root, ExecutionPlatform: platform}
	started := map[entity.Ref]config.Service{}
	tests := map[string][]config.TestRuntime{}
	// What each repository's Components say others generate of them.
	consents := map[string][]config.Generated{}
	answers.begin()
	// The tools each repository pins, as a plugin is told of them.
	pinnedBy := map[string]pinned{}
	// The labels of the actions catalog files declare: a label is one
	// action's.
	declared := map[model.Label]bool{}
	names := src.Repositories()
	configurations := make([]*config.Repository, 0, len(names))
	for _, repository := range names {
		read, pins, err := answers.said(ctx, repositoryView{source: src, repository: repository})
		if err != nil {
			return out, catalogError(err)
		}
		configurations = append(configurations, read)
		pinnedBy[repository] = pins
	}
	installed := map[string][]*pluginv1.OptionDeclaration{}
	for _, plugin := range plugins {
		installed[plugin.Description.GetName()] = plugin.Description.GetOptions()
	}
	for _, configured := range configurations {
		if err := configured.CheckScopes(installed); err != nil {
			return out, err
		}
	}
	providers := map[string]bool{}
	selectedBy := make([][]*pluginhost.Plugin, len(names))
	for i, repository := range names {
		for _, name := range configurations[i].Plugins() {
			plugin := pluginhost.Named(plugins, name)
			if plugin == nil {
				return out, &model.Mistake{Repository: repository, File: config.File, Message: fmt.Sprintf("there is no plugin %s", name)}
			}
			if err := configurations[i].Check(name, plugin.Description.GetOptions()); err != nil {
				return out, err
			}
			selectedBy[i] = append(selectedBy[i], plugin)
			if len(plugin.Description.GetCatalogInterests()) != 0 {
				providers[repository] = true
				if err := discover(ctx, repositoryView{source: src, repository: repository}, plugin, answers, &out); err != nil {
					return out, err
				}
			}
		}
	}
	known := make([]catalog.Entity, 0, len(entities))
	for _, entity := range entities {
		known = append(known, catalog.Entity{Ref: entity.Ref, Repository: entity.Repository, Roots: []string{entity.Root}})
	}
	catalogGraph, err := catalog.Assemble(known, out.descriptors)
	if err != nil {
		return out, catalogError(err)
	}
	configurations, out.missingParents, err = config.Workspace(configurations, catalogGraph.Nodes(nil), providers)
	if err != nil {
		return out, catalogError(err)
	}
	byRepository := make(map[string][]int)
	for i, d := range out.descriptors {
		byRepository[d.Repository] = append(byRepository[d.Repository], i)
	}
	for i, repository := range names {
		view := repositoryView{source: src, repository: repository}
		configured := configurations[i]
		for _, idx := range byRepository[repository] {
			d := &out.descriptors[idx]
			plugin := pluginhost.Named(plugins, d.Plugin)
			options, err := configured.Options(d.Plugin, plugin.Description.GetOptions(), d.Root)
			if err != nil {
				return out, err
			}
			d.Context = projectContext(options, configured.Platforms(d.Root), profile, pinnedBy[repository], &out)
		}
		if runtime := configured.TestRuntimes(); len(runtime) > 0 {
			tests[repository] = runtime
		}
		if said := configured.Generated(); len(said) > 0 {
			consents[repository] = said
			if out.said == nil {
				out.said = map[string][]config.Generated{}
			}
			out.said[repository] = said
		}
		selected := selectedBy[i]
		for _, plugin := range selected {
			if !plugin.Description.GetGeneratesSources() {
				continue
			}
			if err := analyze(ctx, metadata, view, plugin, answers, configured, profile, pinnedBy[repository], &out); err != nil {
				return out, err
			}
		}
		// What an entity's own action says it generates is generated
		// source as a plugin's is, known before any project reads it.
		for _, own := range configured.Actions() {
			claims, err := ownGenerated(repository, own)
			if err != nil {
				return out, err
			}
			for _, claim := range claims {
				if err := out.claim(claim); err != nil {
					return out, err
				}
			}
		}
		if err := out.selectConfigurations(ctx, view, selected); err != nil {
			return out, err
		}
		if err := checkGenerationDiscovery(ctx, src, &out); err != nil {
			return out, err
		}
		consumer := repositoryView{source: generatedView{Source: src, generated: out.Generated}, repository: repository}
		for _, plugin := range selected {
			if plugin.Description.GetGeneratesSources() {
				continue
			}
			if err := analyze(ctx, metadata, consumer, plugin, answers, configured, profile, pinnedBy[repository], &out); err != nil {
				return out, err
			}
		}
		for _, own := range configured.Actions() {
			action, err := custom(repository, own)
			if err != nil {
				return out, err
			}
			// Two documents that declare one action are refused before
			// anything is resolved: a need would be met by whichever was
			// read last, and one of the two never run.
			if declared[action.Label] {
				return out, &model.Mistake{Repository: own.Repository, File: own.File, Message: fmt.Sprintf("%s is declared by more than one document: an action has one declaration", action.Label)}
			}
			declared[action.Label] = true
			out.Actions = append(out.Actions, action)
		}
		// What an action given the whole repository is given of it is
		// known once every action of the repository is.
		if out.planning != nil && out.planning.wholeIn[repository] {
			givenWhole(repository, &out)
		}
		var whole *wholeRepository
		if out.planning != nil {
			whole = out.planning.wholes[repository]
		}
		leftOut(repository, &out, whole)
		out.Releases = append(out.Releases, configured.Releases()...)
		out.Listed[repository] = configured.Plugins()
		claimed, err := claimants(repository, selected)
		if err != nil {
			return out, err
		}
		for _, written := range configured.Services() {
			written.Repository = repository
			ref := written.Entity
			if other, twice := started[ref]; twice {
				return out, &model.Mistake{Repository: written.Repository, File: written.File, Message: fmt.Sprintf("%s is started twice: here and in %s", ref, path.Join(other.Repository, other.File))}
			}
			// How it is started is what the plugin it names says.
			l := written
			if written.Program == "" {
				l, err = startedAs(ctx, answers, claimed, written, &out)
				if err != nil {
					return out, err
				}
			}
			started[ref] = l
		}
	}
	labels := make(map[model.Label]bool, len(out.Actions))
	if err := distinct(labels, out.Actions); err != nil {
		return out, err
	}
	if len(out.Evaluations) > 0 {
		if err := distinct(labels, out.Evaluations); err != nil {
			return out, err
		}
		if err := covered(out); err != nil {
			return out, err
		}
	}
	out.Entities = nil
	for _, entity := range catalogGraph.Entities() {
		for _, root := range entity.Roots {
			out.Entities = append(out.Entities, record.Located{Ref: entity.Ref, Repository: entity.Repository, Root: root})
		}
	}
	// A generator writes outside its project only where the Component
	// there says it may, and before anything is handed or bound.
	if err := consented(&out, consents); err != nil {
		return out, err
	}
	if err := ownedGenerators(out, configurations, names); err != nil {
		return out, err
	}
	if err := out.found(); err != nil {
		return out, err
	}
	// An evaluation reads no checkout copy of what a producer generates,
	// as no action does: what its tool says of a project is of the source
	// written by hand.
	for i := range out.Evaluations {
		out.Evaluations[i].GeneratedSources = out.Generated
	}
	policies := map[string]map[string]buildv1.RulePolicy{}
	for i, name := range names {
		if rules := configurations[i].Rules; len(rules) > 0 {
			policies[name] = rules
		}
	}
	built := assembly{rules: policies, profile: profile, pinned: pinnedBy, tests: tests, started: started, catalog: catalogGraph}
	if metadata != nil {
		built.metadata = metadata.current
	}
	// What a project's evaluations leave plans it (planner.planned): the
	// evaluation as analysis left it is kept to be planned again from.
	if out.planning != nil {
		analyzed, kept := out.copied(), built
		kept.analyzed = analyzed.Projects
		out.planning.analyzed, out.planning.assembly, out.planning.plugins = &analyzed, &kept, slices.Clone(plugins)
	}
	if err := assemble(ctx, src, plugins, answers, &built, labels, &out); err != nil {
		return out, err
	}
	return out, nil
}

// assembly is what an evaluation is assembled with, once its projects
// and actions are known: what each repository pins and says of its tests
// and services, and the catalog's graph.
type assembly struct {
	metadata metadataIndex
	deferred *deferredTests
	rules    map[string]map[string]buildv1.RulePolicy
	profile  typev1.Profile
	pinned   map[string]pinned
	tests    map[string][]config.TestRuntime
	started  map[entity.Ref]config.Service
	catalog  *catalog.Graph
	// analyzed are the projects as analysis found them, where a project
	// has evaluations: what an evaluation is handed is what its
	// project's Analyze requires.
	analyzed []graph.Project
}

// BindVersions resolves version requests once the workspace graph is complete.
// Catalog actions can refer to the requirements of projects at their location.
func (e *Evaluation) BindVersions() error {
	var projects map[string][]graph.Project
	for i := range e.Actions {
		action := &e.Actions[i]
		if !action.Declared.GetVersioned() {
			continue
		}
		action.VersionProviders = nil
		var missing string
		pluginhost.ProjectVersions(action.Declared, func(_ string, key string) {
			if projects == nil {
				projects = map[string][]graph.Project{}
				for _, p := range e.Projects {
					at := p.Path()
					projects[at] = append(projects[at], p)
				}
			}
			ecosystem, name, _ := strings.Cut(key, ":")
			coordinate := model.Coordinate{Ecosystem: ecosystem, Name: name}
			for _, project := range projects[action.Label.Path] {
				if action.Label.Plugin != customPlugin && project.Plugin != action.Label.Plugin {
					continue
				}
				for _, req := range project.Requires {
					if req.Outside || req.Coordinate != coordinate {
						continue
					}
					if provider, ok := e.Graph.ProvidedBy(project.Repository, req.Coordinate); ok {
						if action.VersionProviders == nil {
							action.VersionProviders = map[string]model.ProjectRef{}
						}
						action.VersionProviders[key] = provider.Ref()
						return
					}
				}
			}
			missing = key
		})
		if missing != "" {
			return &model.Mistake{Repository: action.Repository, Message: fmt.Sprintf("%s requests the version of %s without a workspace requirement and provider", action.Label, missing)}
		}
	}
	return nil
}

// assemble makes of an evaluation's projects and actions what is built:
// what each action is handed and arranged, what it reads of the others
// and waits for, what each entity depends on, the services of tests, and
// the host's own actions over catalog files. labels holds the labels
// taken so far, and is given those of what is added.
func assemble(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, a *assembly, labels map[model.Label]bool, out *Evaluation) error {
	var err error
	if out.Graph, err = hand(ctx, generatedView{Source: src, generated: out.Generated}, plugins, answers, a, out); err != nil {
		return err
	}
	if a.analyzed != nil || len(out.Evaluations) == 0 {
		if err := out.BindVersions(); err != nil {
			return err
		}
	}
	// A command several plugins declared for one project runs once.
	if err := merged(out); err != nil {
		return err
	}
	// Consumer manifests and catalog configuration are protected too, including
	// declarations synthesized without a direct read of their manifest.
	if err := checkGenerationDiscovery(ctx, src, out); err != nil {
		return err
	}
	// What each action reads of others is what it needs: resolved among
	// all of them, before generated source adds what its inputs select.
	if err := testRuntimes(out, a.tests, a.pinned); err != nil {
		return err
	}
	// A generator refused for what it claims binds nothing, and is
	// refused at its action.
	out.overlapping()
	out.refuseWithheld()
	// Until each project is planned, what reads an action of a project an
	// evaluation covers waits for its Plan, which declares that action;
	// and so does what reads one of a project a query lists unplanned,
	// whose evaluation failed, for a Plan that was never made.
	waits := func(ref plan.Reference) []string {
		var planning []string
		if a.analyzed == nil {
			planning = evaluatedAt(out.Evaluations, ref)
		}
		return append(planning, unplannedAt(out.Projects, ref)...)
	}
	if err := resolve(out, waits, a.deferred); err != nil {
		return err
	}
	if err := bindProvided(out); err != nil {
		return err
	}
	if err := plan.BindGenerated(out.Actions, out.Generated); err != nil {
		return err
	}
	if err := inPlace(out); err != nil {
		return err
	}
	if err := out.readersOfInPlace(ctx, src); err != nil {
		return err
	}
	out.refusedRepositories()
	if err := handedBeforePlanning(out); err != nil {
		return err
	}
	if err := generatedBeforePlanning(out); err != nil {
		return err
	}
	out.DependsOn = dependsOn(out.Graph, out.Projects, out.Entities, out.Actions)
	out.Catalog = a.catalog
	if err := services(out, a.started, waits); err != nil {
		return err
	}
	inStep, err := kept(ctx, src, plugins, answers, *out)
	if err != nil {
		return err
	}
	if err := distinct(labels, inStep); err != nil {
		return err
	}
	out.Actions = append(out.Actions, inStep...)
	for i := range out.Actions {
		action := &out.Actions[i]
		if rules := a.rules[action.Repository]; len(rules) > 0 {
			if rule := action.Rule(); rule != nil {
				action.Policy = rules[rule.Id]
			}
		}
	}
	return nil
}

// resolve resolves what each action reads of the others (plan.Resolve),
// and what each evaluation reads of them, which is what a fetch left.
// What a catalog file names at a project whose Plan, of the plugins
// planning says, has not declared its actions is left to be resolved,
// where it is what that Plan could declare (waitsForPlan).
func resolve(out *Evaluation, planning func(plan.Reference) []string, deferred *deferredTests) error {
	if len(out.Evaluations) == 0 {
		return plan.Resolve(out.Actions)
	}
	all := slices.Concat(out.Actions, out.Evaluations)
	waits := waitsForPlan(all, planning)
	var later func(plan.Reference) bool
	if deferred != nil {
		later = waitsForPlan(all, func(ref plan.Reference) []string { return evaluatedAt(deferred.evaluations, ref) })
	}
	waiting := map[int][]plan.Reference{}
	for i := range all {
		kept := all[i].References[:0:0]
		for _, ref := range all[i].References {
			if later != nil && plainTest(all[i]) && later(ref) {
				deferred.pending[all[i].Label] = true
				waiting[i] = append(waiting[i], ref)
			} else if waits(ref) {
				waiting[i] = append(waiting[i], ref)
			} else {
				kept = append(kept, ref)
			}
		}
		if len(waiting[i]) > 0 {
			all[i].References = kept
		}
	}
	if err := plan.Resolve(all); err != nil {
		return err
	}
	for i, refs := range waiting {
		all[i].References = append(all[i].References, refs...)
	}
	out.Actions, out.Evaluations = all[:len(out.Actions):len(out.Actions)], all[len(out.Actions):]
	return nil
}

// waitsForPlan says whether a reference a catalog file wrote waits for
// a Plan of the plugins planning says at its project: where nothing of
// actions declares or leaves what it names, as plan.Resolve looks a
// catalog's reference up, and it names an action of one of those plugins
// ("evaluating.compile") or a place an action leaves ("dist"). An
// action of another plugin of the workspace's ("go.compile") is no
// Plan's to declare, and is resolved, or refused, as it is.
func waitsForPlan(actions []plan.Action, planning func(plan.Reference) []string) func(plan.Reference) bool {
	type at struct{ path, name string }
	answered := map[at]bool{}
	declaring := map[string]bool{}
	for _, action := range actions {
		label := action.Label
		declaring[label.Plugin] = true
		answered[at{label.Path, label.Plugin + "." + label.Name}] = true
		if action.IsSharedBuild() {
			// What a shared build leaves is read by its name alone.
			continue
		}
		for _, output := range action.Declared.GetOutputs() {
			answered[at{label.Path, strings.TrimSuffix(output.GetPath(), "/")}] = true
		}
	}
	return func(ref plan.Reference) bool {
		if ref.Plugin != "" {
			return false
		}
		plugins := planning(ref)
		place := strings.TrimSuffix(ref.Rest, "/")
		if len(plugins) == 0 || answered[at{ref.Path, place}] {
			return false
		}
		if plugin, _, named := strings.Cut(place, "."); named && declaring[plugin] {
			return slices.Contains(plugins, plugin)
		}
		return true
	}
}

// evaluatedAt is the plugins whose evaluation covers the project ref,
// written in a catalog file, names: whose Plan may declare what it names.
func evaluatedAt(evaluations []plan.Action, ref plan.Reference) []string {
	var plugins []string
	if ref.Plugin != "" {
		return nil
	}
	for _, evaluation := range evaluations {
		covers := evaluation.Label.Path == ref.Path || slices.ContainsFunc(evaluation.Declared.GetEvaluate().GetCovers(), func(cover *pluginv1.Coverage) bool {
			return path.Join(evaluation.Repository, cover.GetRoot()) == ref.Path
		})
		if covers && !slices.Contains(plugins, evaluation.Label.Plugin) {
			plugins = append(plugins, evaluation.Label.Plugin)
		}
	}
	return plugins
}

// unplannedAt is the plugins of the project ref, written in a catalog
// file, names that a query lists unplanned, whose evaluation failed:
// whose Plan, never made, would have declared what it names.
func unplannedAt(projects []graph.Project, ref plan.Reference) []string {
	if ref.Plugin != "" {
		return nil
	}
	var plugins []string
	for _, project := range failedAt(projects, ref.Path) {
		plugins = append(plugins, project.Plugin)
	}
	return plugins
}

// failedAt is the projects at a path of the workspace that could not be
// planned, each with its Failure.
func failedAt(projects []graph.Project, at string) []graph.Project {
	var out []graph.Project
	for _, project := range projects {
		if project.Failure != "" && project.Path() == at {
			out = append(out, project)
		}
	}
	return out
}

// bindProvided schedules what each action and each evaluation is handed
// (plan.BindProvided), among all of them.
func bindProvided(out *Evaluation) error {
	if len(out.Evaluations) == 0 {
		return plan.BindProvided(out.Actions)
	}
	all := slices.Concat(out.Actions, out.Evaluations)
	if err := plan.BindProvided(all); err != nil {
		return err
	}
	out.Actions, out.Evaluations = all[:len(out.Actions):len(out.Actions)], all[len(out.Actions):]
	return nil
}

// distinct holds a label to one action, whatever declared each: a
// plugin's project, a catalog file, the host. Two of one label are
// refused before anything is resolved by label: a need would be met by
// whichever was read last, and the other never run. A plugin is named
// as it names itself, and may take the name the host gives the actions
// of a catalog file (customPlugin) or its own (catalogPlugin). seen holds the labels
// already taken, and is given those of actions.
func distinct(seen map[model.Label]bool, actions []plan.Action) error {
	for _, action := range actions {
		if seen[action.Label] {
			return &model.Mistake{Message: fmt.Sprintf("%s is declared more than once: a label is one action's", action.Label)}
		}
		seen[action.Label] = true
	}
	return nil
}

// catalogPlugin is the plugin the host's own actions over catalog files
// are named after.
const catalogPlugin = "catalog"

// kept returns the host's own actions: one for each catalog file that
// describes an entity of the workspace, holding what the file says each
// of its entities depends on to what the source says. What the file
// says is what its plugin answered; what it should say instead, the
// plugin is asked (Reconcile), and the host writes the edits it answers,
// keeping the file's comments and other fields, and refuses them where
// the plugin's own reading of the result still disagrees with the source.
func kept(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out Evaluation) ([]plan.Action, error) {
	inverse := map[entity.Ref][]entity.Ref{}
	for from, targets := range out.DependsOn {
		if from.Kind != entity.KindComponent {
			continue
		}
		for _, target := range targets {
			inverse[target] = append(inverse[target], from)
		}
	}
	for _, refs := range inverse {
		sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	}
	described := map[entity.Ref]catalog.Descriptor{}
	for _, descriptor := range out.descriptors {
		described[descriptor.Ref] = descriptor
	}
	byName := map[string]*pluginhost.Plugin{}
	for _, plugin := range plugins {
		byName[plugin.Description.GetName()] = plugin
	}
	// A file that describes several entities is read once and is one
	// action, whose fix is the file as every one of them should have it.
	type file struct {
		descriptor catalog.Descriptor
		raw        []byte
		resolved   []*pluginv1.EntityDependencies
		outOfStep  bool
	}
	var actions []plan.Action
	var files []*file
	at := map[string]int{}
	for _, entry := range out.Entities {
		descriptor, found := described[entry.Ref]
		if !found {
			continue
		}
		shown := path.Join(descriptor.Repository, descriptor.Manifest)
		n, seen := at[shown]
		if !seen {
			raw, found, err := src.Read(ctx, descriptor.Repository, descriptor.Manifest)
			if err != nil {
				return nil, err
			}
			if !found {
				continue
			}
			sum := sha256.Sum256(raw)
			n = len(actions)
			at[shown] = n
			actions = append(actions, plan.Action{
				Label:       model.Label{Path: entry.Path(), Plugin: catalogPlugin, Name: "depends-on"},
				Repository:  descriptor.Repository,
				ProjectRoot: entry.Root,
				Declared:    &pluginv1.Action{Name: "depends-on"},
				InStep:      &plan.InStep{File: descriptor.Manifest, From: hex.EncodeToString(sum[:])},
			})
			files = append(files, &file{descriptor: descriptor, raw: raw})
		}
		step, held := actions[n].InStep, files[n]
		says := related(descriptor.Relations, "dependsOn")
		var should []entity.Ref
		for _, other := range out.DependsOn[entry.Ref] {
			if other.Kind == entity.KindComponent {
				should = append(should, other)
			}
		}
		sort.Slice(should, func(i, j int) bool { return should[i].String() < should[j].String() })
		step.Entities = append(step.Entities, plan.Described{Entity: entry.Ref, Says: says, Should: should})
		resolved := &pluginv1.EntityDependencies{Ref: entity.Proto(entry.Ref), Manifest: descriptor.Manifest, DependsOn: entity.Protos(should)}
		held.outOfStep = held.outOfStep || !slices.Equal(says, should)
		// The inverse is held only where the file states it.
		if states(descriptor.Relations, "dependencyOf") {
			dependents, shouldInverse := related(descriptor.Relations, "dependencyOf"), inverse[entry.Ref]
			step.Entities = append(step.Entities, plan.Described{Entity: entry.Ref, Inverse: true, Says: dependents, Should: shouldInverse})
			resolved.DependencyOf = entity.Protos(shouldInverse)
			held.outOfStep = held.outOfStep || !slices.Equal(dependents, shouldInverse)
		}
		held.resolved = append(held.resolved, resolved)
	}
	// What a plugin's catalog interests select of a repository is listed
	// once, when a file of its out of step is first read again as
	// rewritten, and serves every other: a rewrite changes what a file
	// holds and not what is listed.
	type listedBy struct{ repository, plugin string }
	matched := map[listedBy]func() (map[string][]string, error){}
	var outOfStep []int
	for n, held := range files {
		if !held.outOfStep {
			continue
		}
		outOfStep = append(outOfStep, n)
		key := listedBy{held.descriptor.Repository, held.descriptor.Plugin}
		plugin := byName[held.descriptor.Plugin]
		if _, listed := matched[key]; listed || plugin == nil {
			continue
		}
		view := repositoryView{source: src, repository: held.descriptor.Repository}
		matched[key] = sync.OnceValues(func() (map[string][]string, error) {
			listing, err := view.Glob(ctx, "", plugin.Description.GetCatalogInterests())
			return pluginhost.ByDirectory(listing), err
		})
	}
	// Each file is reconciled on its own, several at once; the first
	// mistake, in the files' order, is the one said.
	err := each(len(outOfStep), func(i int) error {
		n := outOfStep[i]
		held := files[n]
		at := manifest{held.descriptor.Repository, held.descriptor.Manifest}
		plugin := byName[held.descriptor.Plugin]
		if plugin == nil {
			return at.mistake("the plugin %s that found its entities is not loaded", held.descriptor.Plugin)
		}
		request := &pluginv1.ReconcileRequest{Context: held.descriptor.Context, Root: held.descriptor.Root, Entities: held.resolved}
		response := new(pluginv1.ReconcileResponse)
		view := repositoryView{source: src, repository: held.descriptor.Repository}
		if _, err := answers.ask(ctx, plugin, view, "Reconcile", request, response); err != nil {
			return mistaken(held.descriptor.Repository, err)
		}
		if err := pluginhost.CheckReconciliation(held.descriptor.Plugin, request, response); err != nil {
			return at.mistake("%v", err)
		}
		fixed := held.raw
		for _, edit := range response.GetEdits() {
			if edit.GetPath() != held.descriptor.Manifest {
				continue
			}
			var err error
			if fixed, err = yamlnode.SetStrings(fixed, int(edit.GetDocument()), edit.GetKeys(), edit.GetValues()); err != nil {
				return at.mistake("%v", err)
			}
		}
		if bytes.Equal(fixed, held.raw) {
			return at.mistake("the plugin %s proposes no change, though the file does not say what the source says", held.descriptor.Plugin)
		}
		// The plugin's own reading of what it proposed must say what the
		// source says: the graph and the rewrite agree, or neither is used.
		again := new(pluginv1.CatalogResponse)
		overlay := repositoryView{source: overlaid{Source: src, repository: held.descriptor.Repository, path: held.descriptor.Manifest, content: fixed}, repository: held.descriptor.Repository}
		listing, err := matched[listedBy{held.descriptor.Repository, held.descriptor.Plugin}]()
		if err != nil {
			return err
		}
		listed := listing[held.descriptor.Root]
		if _, err := answers.ask(ctx, plugin, overlay, "Catalog", &pluginv1.CatalogRequest{Root: held.descriptor.Root, Matched: listed}, again); err != nil {
			return mistaken(held.descriptor.Repository, err)
		}
		for _, resolved := range held.resolved {
			if err := agrees(again, resolved); err != nil {
				return at.mistake("the plugin %s's rewrite does not say what the source says: %v", held.descriptor.Plugin, err)
			}
		}
		actions[n].InStep.Fixed = fixed
		return nil
	})
	if err != nil {
		return nil, err
	}
	// A file that describes no entity that says what it depends on is
	// held to nothing.
	held := actions[:0]
	for _, action := range actions {
		if len(action.InStep.Entities) > 0 {
			held = append(held, action)
		}
	}
	return held, nil
}

// related returns the components a descriptor's relations of one type
// name, sorted as references are written.
func related(relations []catalog.DeclaredRelation, kind string) []entity.Ref {
	var out []entity.Ref
	for _, relation := range relations {
		if relation.Type == kind && relation.Target.Kind == entity.KindComponent {
			out = append(out, relation.Target)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// states reports whether a descriptor has any relation of a type: the
// file states the field, whatever it names.
func states(relations []catalog.DeclaredRelation, kind string) bool {
	for _, relation := range relations {
		if relation.Type == kind {
			return true
		}
	}
	return false
}

// agrees checks a plugin's reading of a rewritten file against what the
// source says of one entity: its components depended on, and depended
// on by where the file states it.
func agrees(answer *pluginv1.CatalogResponse, want *pluginv1.EntityDependencies) error {
	for _, entry := range answer.GetEntities() {
		if !proto.Equal(entry.GetRef(), want.GetRef()) {
			continue
		}
		var declared []catalog.DeclaredRelation
		for _, relation := range entry.GetRelations() {
			declared = append(declared, catalog.DeclaredRelation{Type: relation.GetType(), Target: entity.FromProto(relation.GetTarget())})
		}
		if got, should := related(declared, "dependsOn"), sorted(want.GetDependsOn()); !slices.Equal(got, should) {
			return fmt.Errorf("%s would depend on %v, not %v", entity.FromProto(want.GetRef()), got, should)
		}
		if want.DependencyOf != nil {
			if got, should := related(declared, "dependencyOf"), sorted(want.GetDependencyOf()); !slices.Equal(got, should) {
				return fmt.Errorf("%s would be a dependency of %v, not %v", entity.FromProto(want.GetRef()), got, should)
			}
		}
		return nil
	}
	return fmt.Errorf("%s is no longer described", entity.FromProto(want.GetRef()))
}

// sorted is references as the host sorts them.
func sorted(refs []*typev1.EntityRef) []entity.Ref {
	out := make([]entity.Ref, 0, len(refs))
	for _, ref := range refs {
		out = append(out, entity.FromProto(ref))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// overlaid is a source with one file as a rewrite would leave it: what
// a plugin is asked to read back, before anything is written.
type overlaid struct {
	Source
	repository, path string
	content          []byte
}

func (o overlaid) Read(ctx context.Context, repository, path string) ([]byte, bool, error) {
	if repository == o.repository && path == o.path {
		return o.content, true, nil
	}
	return o.Source.Read(ctx, repository, path)
}

func (o overlaid) Digest(ctx context.Context, repository, path string) (string, bool, error) {
	if repository == o.repository && path == o.path {
		sum := sha256.Sum256(o.content)
		return hex.EncodeToString(sum[:]), true, nil
	}
	return o.Source.Digest(ctx, repository, path)
}

// pinned is what a repository pins its tools at, as a plugin is told of
// it: each tool as its mise.toml selects it, and as its mise.lock
// resolves it.
type pinned struct {
	tools, locked map[string]string
}

// tools returns what a repository pins its tools at, as a plugin is told
// of it. Both files are read through files, so that what is told is
// told again only once either has changed.
func tools(ctx context.Context, repository string, files config.Reader) (pinned, error) {
	var out pinned
	for _, each := range []struct {
		file string
		read func([]byte) (map[string]string, error)
		into *map[string]string
	}{{pins.Files[0], pins.Versions, &out.tools}, {pins.Files[1], pins.Resolved, &out.locked}} {
		raw, found, err := files.Read(ctx, each.file)
		if err != nil {
			return pinned{}, err
		}
		if !found {
			continue
		}
		if *each.into, err = each.read(raw); err != nil {
			return pinned{}, &model.Mistake{Repository: repository, File: each.file, Message: err.Error()}
		}
	}
	return out, nil
}

// hand gives each action that asks for it what its project requires of
// the workspace's other projects, where the action said. It then
// asks the action's plugin to arrange it: to write what its tool must be
// told so that it finds what was handed. Two projects of one repository
// that provide one coordinate, a requirement that two repositories
// provide and its own does not, and a project that would be handed one
// coordinate twice or what it provides itself are a *model.Mistake. It
// returns what provides what.
func hand(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, a *assembly, out *Evaluation) (*graph.Graph, error) {
	return handFrom(ctx, src, plugins, answers, a, out, nil)
}

// handEvaluations arranges a planning round's evaluations and the generators
// that supply them before the round runs.
func handEvaluations(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, a *assembly, out *Evaluation) error {
	view := generatedView{Source: src, generated: out.Generated}
	var err error
	out.Graph, err = handFrom(ctx, view, plugins, answers, a, out, func(i int) bool { return i >= len(out.Actions) })
	if err != nil {
		return err
	}
	if err := bindEvaluations(out); err != nil {
		return err
	}
	var needs []model.Label
	for _, evaluation := range out.Evaluations {
		for _, bound := range evaluation.Artifacts {
			needs = append(needs, bound.Source.Producer)
		}
	}
	if len(needs) > 0 {
		byLabel, _ := declared(out)
		producers := map[model.Label]bool{}
		for len(needs) > 0 {
			label := needs[len(needs)-1]
			needs = needs[:len(needs)-1]
			if !producers[label] {
				producers[label] = true
				needs = append(needs, byLabel[label].Needs...)
			}
		}
		if _, err := handFrom(ctx, view, plugins, answers, a, out, func(i int) bool {
			return i < len(out.Actions) && producers[out.Actions[i].Label]
		}); err != nil {
			return err
		}
	}
	if err := bindProvided(out); err != nil {
		return err
	}
	if err := handedBeforePlanning(out); err != nil {
		return err
	}
	return checkBoundGenerators(out)
}

// handFrom arranges the actions and evaluations that include selects. A nil
// selection includes every action during final assembly. An evaluation is
// handed what its project's Analyze requires, of the projects as
// analysis found them (assembly.analyzed), whatever its Plan says since.
func handFrom(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, a *assembly, out *Evaluation, include func(int) bool) (*graph.Graph, error) {
	profile, pinned := a.profile, a.pinned
	resolved, err := graph.Resolve(out.Projects)
	if err != nil {
		return nil, err
	}
	projects := map[model.ProjectRef]graph.Project{}
	for _, project := range out.Projects {
		projects[project.Ref()] = project
	}
	analyzedGraph, analyzedProjects := resolved, projects
	if a.analyzed != nil {
		if analyzedGraph, err = graph.Resolve(a.analyzed); err != nil {
			return nil, err
		}
		analyzedProjects = map[model.ProjectRef]graph.Project{}
		for _, project := range a.analyzed {
			analyzedProjects[project.Ref()] = project
		}
	}
	// What each action that may provide an artifact declared, by its
	// label: hand runs before merged, so no action answers to another's
	// label yet.
	declared := declaredBy(out.Actions)
	// Actions of a project that were handed the same things are arranged
	// together: the plugin is asked once for them.
	type arranging struct {
		project graph.Project
		handed  []*pluginv1.Handoff
		actions []int
	}
	type arrangementKey struct {
		project model.ProjectRef
		handed  string
	}
	var order []arrangementKey
	together := map[arrangementKey]*arranging{}
	// An evaluation is handed what its project's Analyze requires, as an
	// action is (handedBeforePlanning holds what it is handed): it is
	// numbered after the actions.
	at := func(i int) *plan.Action {
		if i < len(out.Actions) {
			return &out.Actions[i]
		}
		return &out.Evaluations[i-len(out.Actions)]
	}
	for i := 0; i < len(out.Actions)+len(out.Evaluations); i++ {
		if include != nil && !include(i) {
			continue
		}
		action := *at(i)
		inGraph, of := resolved, projects
		if i >= len(out.Actions) {
			inGraph, of = analyzedGraph, analyzedProjects
		}
		project := of[model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)]
		dependencies := pluginhost.Dependencies(action.Declared.GetInputs())
		if len(dependencies) == 0 {
			continue
		}
		var handed []*pluginv1.Handoff
		// Where an export it is handed sits (handedPlaces).
		var guarded []string
		selections, err := selectedHandoffs(inGraph, project, dependencies)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", action.Label, err)
		}
		for _, selection := range selections {
			each := selection.handoff
			if len(each.Provide.Sources) == 0 && len(each.Provide.Artifacts) == 0 {
				continue
			}
			into, err := handoffPlacement(project, each, selection.into)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", action.Label, err)
			}
			var artifacts []plan.Read
			var exported []string
			for _, produced := range each.Provide.Artifacts {
				from := model.Label{Path: each.From.Path(), Plugin: each.From.Plugin, Name: produced.Action}
				artifacts = append(artifacts, plan.Read{From: from, Repository: each.From.Repository, ProjectRoot: each.From.Root, Output: produced.Output, Optional: produced.Optional})
				if pluginhost.ExportAt(declared[from], produced.Output) != nil {
					exported = append(exported, path.Clean(produced.Output))
					guarded = append(guarded, handedAt(action.ProjectRoot, into, produced.Output))
				}
			}
			// What it is handed of the provider's source holds nothing
			// at the place of an export it is handed: the checkout's copy
			// there would pose as what the export's run left.
			at(i).Handed = append(at(i).Handed, plan.Handed{
				Repository: each.From.Repository,
				Root:       each.From.Root,
				Patterns:   withoutPlaces(pattern.Group{Patterns: each.Provide.Sources}, exported),
				Excerpted:  selection.excerpted,
				Generated:  each.Provide.Generated,
				Artifacts:  artifacts,
				Into:       into,
			})
			handed = append(handed, &pluginv1.Handoff{Coordinate: wire.Coordinate(each.Provide.Coordinate), Into: into})
		}
		filter(at(i), guarded, nil)
		// A project with nothing handed is left as it is, unless its
		// plugin asks to arrange it for every run: its tool needs files
		// written for the workspace the project is in, which may hold
		// the project alone.
		if len(handed) == 0 && !project.AlwaysArranged {
			continue
		}
		if err := plan.CheckHanded(*at(i)); err != nil {
			return nil, err
		}
		encoded, err := proto.Marshal(&pluginv1.ArrangeRequest{Handed: handed})
		if err != nil {
			return nil, err
		}
		key := arrangementKey{project: project.Ref(), handed: string(encoded)}
		if together[key] == nil {
			together[key] = &arranging{project: project, handed: handed}
			order = append(order, key)
		}
		together[key].actions = append(together[key].actions, i)
	}
	// Each is asked on its own, several at once, and what was answered is
	// taken in the order the groups come in.
	asked := make([]*pluginhost.Plugin, len(order))
	requests := make([]*pluginv1.ArrangeRequest, len(order))
	answered := make([]*pluginv1.ArrangeResponse, len(order))
	given := make([]bool, len(order))
	for n, key := range order {
		group := together[key]
		if asked[n] = pluginhost.Named(plugins, group.project.Plugin); asked[n] == nil {
			continue
		}
		options := map[string]*typev1.OptionValue{}
		for _, option := range group.project.Options {
			options[option.Name] = option.Value
		}
		requests[n] = &pluginv1.ArrangeRequest{
			Context: &pluginv1.Context{Profile: profile, Options: options, Tools: pinned[group.project.Repository].tools, Locked: pinned[group.project.Repository].locked, Platforms: group.project.Platforms, Root: out.Root, ExecutionPlatform: out.ExecutionPlatform},
			Root:    group.project.Root,
			Handed:  group.handed,
		}
		for _, i := range group.actions {
			requests[n].Actions = append(requests[n].Actions, at(i).Name())
		}
	}
	failed := make([]error, len(order))
	_ = each(len(order), func(n int) error {
		if asked[n] == nil {
			return nil
		}
		group := together[order[n]]
		answered[n] = &pluginv1.ArrangeResponse{}
		var err error
		if given[n], err = answers.ask(ctx, asked[n], repositoryView{metadata: a.metadata, source: src, repository: group.project.Repository}, "Arrange", requests[n], answered[n]); err != nil {
			failed[n] = mistaken(group.project.Repository, err)
		}
		return nil
	})
	for n, key := range order {
		if asked[n] == nil {
			continue
		}
		if failed[n] != nil {
			return nil, failed[n]
		}
		group := together[key]
		out.count(given[n])
		if err := pluginhost.CheckArrangement(asked[n].Description.GetName(), requests[n].GetRoot(), answered[n]); err != nil {
			return nil, err
		}
		for _, i := range group.actions {
			for _, file := range answered[n].GetFiles() {
				at(i).Arranged = append(at(i).Arranged, plan.Arranged{Path: file.GetPath(), Content: file.GetContent(), Executable: file.GetExecutable()})
			}
		}
	}
	return resolved, nil
}

// customPlugin is the plugin an entity's own actions are named after.
const customPlugin = "custom"

// custom is an entity's own action, as the host addresses it.
func custom(repository string, own config.Action) (plan.Action, error) {
	at := path.Join(repository, own.Directory)
	what := "the action " + own.Name
	reading, err := readCatalogInputs(repository, own.Directory, own.File, what, own.Inputs)
	if err != nil {
		return plan.Action{}, err
	}
	action := plan.Action{
		Label:       model.Label{Path: at, Plugin: customPlugin, Name: own.Name},
		Repository:  repository,
		ProjectRoot: own.Directory,
		Sources:     reading.ofOwn(),
		References:  reading.references,
		Declared: &pluginv1.Action{
			Name:      own.Name,
			Command:   &pluginv1.Command{Arguments: own.Command},
			Tools:     own.Tools,
			Versioned: own.Versioned,
			Kind:      &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		},
	}
	// It is of the one kind it says; what only a check says, the
	// configuration refused of any other where it was written.
	switch own.Kind {
	case config.KindCheck:
		check := &pluginv1.Check{Rewrites: own.Rewrites}
		if len(own.Fix) > 0 {
			check.Fix = &pluginv1.Command{Arguments: own.Fix}
		}
		action.Declared.Kind = &pluginv1.Action_Check{Check: check}
	case config.KindPackage:
		action.Declared.Kind = &pluginv1.Action_Package{Package: &pluginv1.Package{}}
	}
	if err := pluginhost.CheckRewrites(what, own.Rewrites); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	// One that says what it changes generates source in place.
	if own.Changes != nil {
		action.Declared.Changes = &pluginv1.Changes{Patterns: own.Changes}
	}
	if err := pluginhost.CheckFix(what, action.Declared); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	if err := pluginhost.CheckOutputs(what, own.Outputs); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	for _, output := range own.Outputs {
		action.Declared.Outputs = append(action.Declared.Outputs, &pluginv1.Output{Path: output})
	}
	// It is named as it is written, whatever its kind: the name in the
	// file is the name on the command line.
	if own.Kind == config.KindProgram {
		action.Declared.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
		if err := pluginhost.CheckProgram(action.Declared, len(own.Inputs) != 0); err != nil {
			return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
		}
	}
	if own.Kind == config.KindPublish {
		// What it reads is nothing: it is given its unit's artifacts.
		if len(own.Inputs) > 0 {
			return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: what + " publishes and says what it reads: it is given its unit's artifacts, and reads nothing else"}
		}
		action.Declared.Kind = &pluginv1.Action_Publish{Publish: &pluginv1.Publish{Environment: own.InheritEnvironment}}
		if err := pluginhost.CheckPublish(what, action.Declared); err != nil {
			return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
		}
	}
	if err := pluginhost.CheckVersion(what, action.Declared); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	if err := pluginhost.CheckPackage(what, action.Declared); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	if err := pluginhost.CheckChanges(what, action.Declared); err != nil {
		return plan.Action{}, &model.Mistake{Repository: own.Repository, File: own.File, Message: err.Error()}
	}
	return action, nil
}

// mistaken turns what a plugin says is wrong with a file of a repository
// into its author's mistake: the build fails, as it does for a mistake
// in the source, and says where. What a plugin says of no file is the
// plugin's own failure and stays one.
func mistaken(repository string, err error) error {
	var said *pluginhost.Error
	if !errors.As(err, &said) {
		return err
	}
	bound, bindErr := said.InRepository(repository)
	if bindErr != nil {
		return bindErr
	}
	if bound.Detail.GetSourceLocation() == nil {
		return bound
	}
	return &model.Mistake{Message: bound.Error(), Cause: bound}
}

func projectContext(options []config.Option, platforms []string, profile typev1.Profile, pins pinned, out *Evaluation) *pluginv1.Context {
	held := map[string]*typev1.OptionValue{}
	for _, option := range options {
		held[option.Name] = option.Value
	}
	return &pluginv1.Context{Profile: profile, Options: held, Platforms: platforms, Tools: pins.tools, Locked: pins.locked, Root: out.Root, ExecutionPlatform: out.ExecutionPlatform}
}

// discover records the catalog provider's answer for each matched root before any project is analyzed.
func discover(ctx context.Context, view repositoryView, plugin *pluginhost.Plugin, answers asking, out *Evaluation) error {
	files, err := view.Glob(ctx, "", plugin.Description.GetCatalogInterests())
	if err != nil {
		return err
	}
	matched := pluginhost.ByDirectory(files)
	// The plugin is asked about each directory on its own, several at
	// once, and what it found is taken in the order the directories come
	// in, as analyze takes what it is answered.
	roots := directories(files)
	responses := make([]*pluginv1.CatalogResponse, len(roots))
	reused := make([]bool, len(roots))
	observed := make([][]pluginhost.Read, len(roots))
	failed := make([]error, len(roots))
	_ = each(len(roots), func(i int) error {
		responses[i] = new(pluginv1.CatalogResponse)
		reused[i], observed[i], failed[i] = answers.askObserved(ctx, plugin, view, "Catalog", &pluginv1.CatalogRequest{Root: roots[i], Matched: matched[roots[i]]}, responses[i])
		return nil
	})
	for i, root := range roots {
		// Each answer is taken in turn, so that a root's failure is said
		// before any after it, whatever that failure is.
		if failed[i] != nil {
			return mistaken(view.repository, failed[i])
		}
		response := responses[i]
		out.count(reused[i])
		name := plugin.Description.GetName()
		out.producerReads = append(out.producerReads, observedGeneration{repository: view.repository, plugin: name, reads: observed[i], matched: matched[root]})
		if err := pluginhost.CheckCatalog(name, root, response); err != nil {
			return err
		}
		for _, entry := range response.GetEntities() {
			d := catalog.Descriptor{Entity: catalog.Entity{Ref: entity.FromProto(entry.GetRef()), Repository: view.repository, Manifest: entry.GetManifest(), Roots: entry.GetRoots()}, Plugin: name, Root: root}
			for _, rel := range entry.GetRelations() {
				d.Relations = append(d.Relations, catalog.DeclaredRelation{Type: rel.GetType(), InverseType: rel.GetInverseType(), Target: entity.FromProto(rel.GetTarget())})
			}
			out.descriptors = append(out.descriptors, d)
		}
	}
	return nil
}

// analyze asks one plugin about one repository: about each directory
// that holds a file the plugin looks for, on its own.
//
// A plugin given generator configurations Components declared is asked
// about the directory each is run in too, with them (generators).
func analyze(ctx context.Context, metadata *metadataPhase, view repositoryView, plugin *pluginhost.Plugin, answers asking, configured *config.Repository, profile typev1.Profile, pins pinned, out *Evaluation) error {
	name := plugin.Description.GetName()
	declared := plugin.Description.GetOptions()
	// Discover roots against the original snapshot, so a claimed manifest cannot
	// silently hide a whole project. Reads of claimed paths are refused below.
	discovery := view
	if generated, ok := view.source.(generatedView); ok {
		discovery.source = generated.Source
	}
	files, err := discovery.Glob(ctx, "", plugin.Description.GetInterests())
	if err != nil {
		return err
	}
	// The plugin is asked about each directory on its own, so that what
	// it answered for one holds whatever becomes of another: a change in
	// one module has it asked about that module and no other. It is
	// asked about several at once, and what it found is taken in the
	// order the directories come in, whichever answer came first.
	roots := directories(files)
	matched := pluginhost.ByDirectory(files)
	sort.Strings(roots)
	requests := make([]*pluginv1.AnalyzeRequest, len(roots))
	for i, root := range roots {
		options, err := configured.Options(name, declared, directory(root))
		if err != nil {
			return err
		}
		requests[i] = &pluginv1.AnalyzeRequest{Context: projectContext(options, configured.Platforms(directory(root)), profile, pins, out), Roots: []string{root}, Matched: matched[root]}
	}
	if err := metadata.prepare(ctx, view, plugin, requests); err != nil {
		return fmt.Errorf("plugin %s metadata: %w", name, err)
	}
	if metadata != nil {
		view.metadata = metadata.current
	}
	view.scope = &sharedScope{ctx: ctx}
	defer view.scope.close()
	answered := make([]*pluginv1.AnalyzeResponse, len(roots))
	again := make([]bool, len(roots))
	observed := make([][]pluginhost.Read, len(roots))
	err = each(len(roots), func(i int) (err error) {
		answered[i] = &pluginv1.AnalyzeResponse{}
		again[i], observed[i], err = answers.askObserved(ctx, plugin, view, "Analyze", requests[i], answered[i])
		return err
	})
	if err != nil {
		return mistaken(view.repository, err)
	}
	evaluations := len(out.Evaluations)
	defer func() {
		// A plugin that declared an evaluation here has each project it
		// found kept as it found it, to be planned from (Plan).
		if len(out.Evaluations) > evaluations {
			out.planningState().found(plugin, view.repository, requests, answered)
		}
	}()
	for i, answer := range answered {
		out.count(again[i])
		if err := pluginhost.CheckAnalysis(name, requests[i].GetRoots(), answer); err != nil {
			return err
		}
		if plugin.Description.GetGeneratesSources() {
			out.producerReads = append(out.producerReads, observedGeneration{repository: view.repository, plugin: name, reads: observed[i]})
		}
		for _, analysis := range answer.GetAnalyses() {
			for _, project := range analysis.GetProjects() {
				options, err := configured.Options(name, declared, directory(project.GetRoot()))
				if err != nil {
					return err
				}
				found := graph.Project{
					Repository: view.repository,
					Root:       project.GetRoot(),
					Plugin:     name,
					Kind:       project.GetKind(),
					Name:       project.GetName(),
					Manifest:   project.GetManifest(),
					Options:    options,
					Platforms:  configured.Platforms(directory(project.GetRoot())),

					AlwaysArranged: project.GetAlwaysArranged(),
				}
				if err := admit(found, project, plugin.Description.GetGeneratesSources(), requests[i].GetContext(), out, 0); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// admit takes a project a plugin found, or planned (Plan), into an
// evaluation: what it provides and requires, its generated sources, and
// its actions, each as the host addresses it. found is the project as
// the host holds it, but for what it provides and requires; context is
// what its plugin was told of where it is. An evaluation is taken apart
// from the build's actions (Evaluations): it is what runs before its
// project is planned, and it is always observed.
//
// CheckPlan puts Analyze's actions first. Their shared declarations are
// already in the copy of analysis. Admit only the new ones each round.
func admit(found graph.Project, project *pluginv1.Project, generatesSources bool, context *pluginv1.Context, out *Evaluation, analyzed int) error {
	name, repository := found.Plugin, found.Repository
	project = pluginhost.Lowered(project)
	sets := map[string][]*pluginv1.Input{}
	declaredSets := map[string]*pluginv1.InputSet{}
	for _, set := range project.GetInputSets() {
		sets[set.GetName()] = set.GetInputs()
		declaredSets[set.GetName()] = set
	}
	// A generator whose files neither its plugin nor the Component that
	// owns where it writes says, writing into a directory of its project
	// as it is in the checkout, is run there in place (inPlaceOf).
	project = out.inPlaceOf(repository, project)
	for _, generated := range project.GetGeneratedSources() {
		if !generatesSources {
			return fmt.Errorf("plugin %s declares generated sources without its capability", name)
		}
		// Where it goes: beneath its project, or a destination
		// outside it, which only the Component there lets it
		// go to (consented).
		at := generated.GetDestination()
		if at == "" {
			at = path.Join(project.GetRoot(), generated.GetDirectory())
		}
		claim := plan.GeneratedSource{
			Repository: repository, ProjectRoot: project.GetRoot(),
			Directory: at, Output: generated.GetOutput(), Patterns: slices.Clone(generated.GetPatterns()),
			Producer:      model.Label{Path: path.Join(repository, project.GetRoot()), Plugin: name, Name: generated.GetAction()},
			Configuration: generated.GetConfiguration(),
		}
		if err := out.claim(claim); err != nil {
			return err
		}
	}
	optional := map[string]map[string]bool{}
	byName := map[string]*pluginv1.Action{}
	if slices.ContainsFunc(project.GetProvides(), func(p *pluginv1.Provision) bool { return len(p.GetArtifacts()) > 0 }) {
		for _, declared := range project.GetActions() {
			byName[declared.GetName()] = declared
			for _, output := range declared.GetOutputs() {
				if output.GetOptional() {
					if optional[declared.GetName()] == nil {
						optional[declared.GetName()] = map[string]bool{}
					}
					optional[declared.GetName()][output.GetPath()] = true
				}
			}
		}
	}
	for _, provide := range project.GetProvides() {
		provided := graph.Provide{Coordinate: wire.ReadCoordinate(provide.GetCoordinate())}
		for _, artifact := range provide.GetArtifacts() {
			// A reported export whose report named nothing is an empty
			// export, as it is to an action of its project that reads it.
			empty := optional[artifact.GetAction()][artifact.GetOutput()] || pluginhost.Reported(byName[artifact.GetAction()], artifact.GetOutput())
			provided.Artifacts = append(provided.Artifacts, graph.Produced{Action: artifact.GetAction(), Output: artifact.GetOutput(), Optional: empty})
		}
		if set := provide.GetSources(); set != "" {
			resolved, generated, err := pluginhost.ResolveSelections([]*pluginv1.Input{pluginhost.SetInput(set)}, declaredSets, sets)
			if err != nil {
				return fmt.Errorf("plugin %s: %s: what it hands: %w", name, project.GetRoot(), err)
			}
			provided.Sources, _ = pluginhost.SplitInputs(resolved)
			provided.Generated = generated
		}
		// Each file its Plan names is handed as itself, beneath a
		// directory whose name begins with a dot too (pattern.All), and
		// as its producer left it where it is generated.
		for _, file := range provide.GetFiles() {
			provided.Sources = append(provided.Sources, pattern.All(pattern.Escaped(file)))
			provided.Generated = append(provided.Generated, pattern.Selection{{pattern.Escaped(file)}})
		}
		found.Provides = append(found.Provides, provided)
	}
	for _, requirement := range project.GetRequires() {
		found.Requires = append(found.Requires, graph.Requirement{
			Coordinate: wire.ReadCoordinate(requirement.GetCoordinate()),
			File:       requirement.GetOrigin().GetPath(),
			Line:       requirement.GetOrigin().GetLine(),
			Version:    requirement.GetVersion(),
			Outside:    requirement.GetOutside(),
		})
	}
	out.Projects = append(out.Projects, found)
	at := path.Join(repository, project.GetRoot())
	for index, declared := range project.GetActions() {
		// A platform an action runs on is one its project is shipped for,
		// as its plugin was told; a shared action says none.
		if err := pluginhost.CheckPlatform("the action "+declared.GetName(), declared, context.GetPlatforms()); err != nil {
			return fmt.Errorf("plugin %s: %s: %w", name, project.GetRoot(), err)
		}
		if pluginhost.IsShared(declared) {
			if index < analyzed {
				continue
			}
			if err := out.share(repository, name, project.GetRoot(), declared); err != nil {
				return err
			}
			continue
		}
		// What a plugin refuses is said of the workspace's repository,
		// as any of its failures is.
		if refusal := declared.GetRefusal(); refusal != nil {
			bound, err := pluginhost.Refusal(name, repository, refusal)
			if err != nil {
				return fmt.Errorf("plugin %s: %s: action %s: %w", name, project.GetRoot(), declared.GetName(), err)
			}
			declared = proto.CloneOf(declared)
			declared.Refusal = bound
		}
		inputs, generatedInputs, err := pluginhost.ResolveSelections(declared.GetInputs(), declaredSets, sets)
		if err != nil {
			return fmt.Errorf("plugin %s: %s: action %s: %w", name, project.GetRoot(), declared.GetName(), err)
		}
		// What it names of other actions, ":what", is the
		// plugin's own: an action of the project, or a shared
		// one, which is the repository's whichever project
		// declared it. It is resolved among the workspace's
		// actions (plan.Resolve); the patterns stay inputs.
		patterns, references, err := actionInputs(repository, project.GetRoot(), name, inputs)
		if err != nil {
			return fmt.Errorf("plugin %s: %s: action %s: %w", name, project.GetRoot(), declared.GetName(), err)
		}
		// What it reads of an export is of the action that exports it,
		// where the export sits (pluginhost.ExportedAt).
		for _, input := range inputs {
			if ref := input.GetExport(); ref != nil {
				references = append(references, plan.Reference{
					Reference: model.Reference{Path: at, Rest: pluginhost.ExportedAt(project, ref), Written: fmt.Sprintf("the export %s of %s", ref.GetExport(), ref.GetAction())},
					Plugin:    name, Shared: repository, Action: ref.GetAction(),
				})
			}
		}
		takings, err := pluginhost.Takings(declared.GetInputs(), declaredSets, sets)
		if err != nil {
			return err
		}
		sources := []pattern.Group{{Directory: project.GetRoot(), Patterns: patterns, Generated: generatedInputs, Takings: takings}}
		// What a Plan's action reads above its project is a group of
		// where it leads (pluginhost.Above), as CheckPlan held it.
		for i := 0; i < len(sources[0].Patterns); i++ {
			if selection := sources[0].Patterns[i]; strings.HasPrefix(selection, "../") {
				if directory, rest, ok := pluginhost.Above(project.GetRoot(), selection); ok {
					sources = append(sources, pattern.Group{Directory: directory, Patterns: []string{rest}})
					sources[0].Patterns = slices.Delete(slices.Clone(sources[0].Patterns), i, i+1)
					i--
				}
			}
		}
		action := plan.Action{
			Sources:        sources,
			References:     references,
			WorkspaceFiles: project.GetWorkspaceFiles(),
			Label:          model.Label{Path: at, Plugin: name, Name: declared.GetName()},
			Repository:     repository,
			ProjectRoot:    project.GetRoot(),
			Declared:       declared,
			Context:        context,
		}
		// What an action given the whole repository is given of it is
		// known once every action of the repository is (givenWhole).
		if pluginhost.WholeRepositoryOf(declared) != nil {
			action.Whole = true
			out.planningState().wholeIn[repository] = true
		}
		if declared.GetEvaluate() != nil {
			out.Evaluations = append(out.Evaluations, action)
			continue
		}
		out.Actions = append(out.Actions, action)
	}
	return nil
}

// directory is a directory of a repository as configuration names it:
// the root is the empty path.
func directory(root string) string {
	if root == "." {
		return ""
	}
	return root
}

// directories returns the directories that hold files, each once, sorted.
func directories(files []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		dir := path.Dir(f)
		if dir == "." {
			dir = ""
		}
		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// repositoryView is one repository of a source, as a plugin reads it.
type repositoryView struct {
	metadata   metadataIndex
	scope      *sharedScope
	source     Source
	repository string
}

var (
	_ pluginhost.Source = repositoryView{}
	_ pluginhost.Known  = repositoryView{}
)

func (v repositoryView) Read(ctx context.Context, p string) ([]byte, bool, error) {
	return v.source.Read(ctx, v.repository, p)
}

func (v repositoryView) Digest(ctx context.Context, p string) (string, bool, error) {
	return v.source.Digest(ctx, v.repository, p)
}

func (v repositoryView) Glob(ctx context.Context, directory string, patterns []string) ([]string, error) {
	return v.source.Within(ctx, v.repository, directory, patterns)
}

// each does something for each of a number of things, several at once,
// and returns the error of the first of them, in their order, that had
// one. None is given up for another's error: which error is reported
// does not depend on which was first to fail.
func each(n int, do func(i int) error) error {
	errs := make([]error, n)
	var wait sync.WaitGroup
	at := make(chan int)
	for range min(n, runtime.GOMAXPROCS(0)) {
		wait.Go(func() {
			for i := range at {
				errs[i] = do(i)
			}
		})
	}
	for i := range n {
		at <- i
	}
	close(at)
	wait.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// catalogError preserves the wire diagnostic for conflicts detected before or after plugin analysis.
func catalogError(err error) error {
	var conflict *catalog.Conflict
	if !errors.As(err, &conflict) {
		return err
	}
	rule, reason, help := "catalog/conflicting-ownership", "CONFLICTING_OWNERSHIP", "Place components in distinct source directories and keep each identity in one repository."
	if conflict.Duplicate {
		rule, reason, help = "catalog/duplicate-entity", "DUPLICATE_ENTITY", "Give each catalog entity one descriptor; use distinct namespaces for different entities with the same name."
	}
	return &model.Mistake{Repository: conflict.Repository, File: conflict.Manifest, Rule: rule, Reason: reason, Message: conflict.Message, Help: help}
}
