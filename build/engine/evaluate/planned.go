package evaluate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// EvaluationRounds is the most rounds evaluations run in, the first of
// them Analyze's and each after it of what Plans declared: a fifth is
// refused by name, as a Plan that declares evaluations for ever would
// never end.
const EvaluationRounds = 4

// Evaluated is what an evaluation left: the bytes of its one file, whole,
// and their sha256, as the grid holds the file by; or why it failed.
type Evaluated struct {
	Content []byte
	SHA256  string
	Failed  error
	// Unrun says it failed for want of the grid, not of its tool: it did
	// not run, or the grid kept no record of what it touched. That is no
	// mistake of the plugin's, and fails the build as the grid's.
	Unrun bool
	// Shards are what it left for each project it covers, by the
	// project's directory.
	Shards map[string]Evaluated
	// Touched are the files of the repository the worker saw it read.
	Touched []string
	// Blocked are the actions it needs that did not pass, where it did
	// not run for want of them.
	Blocked []model.Label
	// Files are what its tool left beneath its directory
	// (Evaluate.directory) for its own project's Plan, sorted by path.
	Files []EvaluatedFile
}

// EvaluatedFile is a file an evaluation's tool left beneath its
// directory: its path relative to the evaluation's project, its bytes,
// whole, and their sha256.
type EvaluatedFile struct {
	Path    string
	Content []byte
	SHA256  string
}

// Evaluator runs evaluations on the grid, with what they read of other
// actions, and says what each left, by label. One the grid failed to
// run, rather than its tool, says so in Failed as one its tool failed
// does: neither is kept.
type Evaluator func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated

// planning is what an evaluation keeps where an action of it is given
// the whole of its repository, or a project of it has evaluations: what
// each repository holds for the actions given the whole of it, and,
// where there are evaluations, the evaluation as analysis left it and
// what it was assembled with, to be planned again from, and each project
// of a plugin that declared one as the plugin found it. Nothing of it is
// changed once evaluate has returned: what plans works on a copy.
type basis struct {
	wholeIn  map[string]bool
	wholes   map[string]*wholeRepository
	projects map[model.ProjectRef]foundProject
	// order is the order the projects of projects were found in.
	order    []model.ProjectRef
	plugins  []*pluginhost.Plugin
	analyzed *Evaluation
	assembly *assembly
}

// foundProject is a project as its plugin found it, and what the plugin
// was told of where it is.
type foundProject struct {
	project   *pluginv1.Project
	context   *pluginv1.Context
	generates bool
}

// planningState is the evaluation's planning, made where there is none.
func (e *Evaluation) planningState() *basis {
	if e.planning == nil {
		e.planning = &basis{wholeIn: map[string]bool{}, wholes: map[string]*wholeRepository{}, projects: map[model.ProjectRef]foundProject{}}
	}
	return e.planning
}

// found keeps each project a plugin found of a repository, as it found
// it.
func (p *basis) found(plugin *pluginhost.Plugin, repository string, requests []*pluginv1.AnalyzeRequest, answered []*pluginv1.AnalyzeResponse) {
	name := plugin.Description.GetName()
	for i, answer := range answered {
		for _, analysis := range answer.GetAnalyses() {
			for _, project := range analysis.GetProjects() {
				ref := model.NewProjectRef(repository, project.GetRoot(), name)
				if _, had := p.projects[ref]; !had {
					p.order = append(p.order, ref)
				}
				p.projects[ref] = foundProject{project: project, context: requests[i].GetContext(), generates: plugin.Description.GetGeneratesSources()}
			}
		}
	}
}

// covered holds each evaluation to the projects it says it covers: each
// is a project the same plugin found in the repository.
func covered(out Evaluation) error {
	for _, evaluation := range out.Evaluations {
		for _, cover := range evaluation.Declared.GetEvaluate().GetCovers() {
			ref := model.NewProjectRef(evaluation.Repository, cover.GetRoot(), evaluation.Label.Plugin)
			if _, found := out.planning.projects[ref]; !found {
				return &model.Mistake{Repository: evaluation.Repository, Message: fmt.Sprintf("%s covers %s, where plugin %s found no project", evaluation.Label, cover.GetRoot(), evaluation.Label.Plugin)}
			}
		}
	}
	return nil
}

// plannedReads evaluates every project with an evaluation, for a build,
// a run of a program or a release, plans each from what its evaluations
// left (Plan), and adds what each Plan answers to out: its actions,
// resolved among the others, and what its project requires and provides,
// in place of what Analyze said. A file the tool says it read that its
// evaluation was not given, a path of the worker's in the answer, an
// evaluation that left more than plan.ReportAtMost, and a fifth round of
// evaluations, each fail the plan by name. A workspace with no
// evaluation is left as it is, at no cost. A project whose evaluation
// failed, or what it reads before it runs (a producer of what is
// generated into it), is kept in out.Unplanned, by its path, with why,
// and the rest are planned: what is then built, run or released is
// refused where it reaches that project (ReachesUnplanned,
// NeedsUnplanned), and a query of the whole graph lists it. It says what
// each Plan read of the repository, by which what was planned is held to
// a later source.
func plannedReads(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, universe *[]plan.Action) (map[model.ProjectRef]*askedPlan, error) {
	if len(out.Evaluations) == 0 {
		return nil, nil
	}
	p := newPlanner(src, plugins, answers, out, evaluate)
	p.universe = universe
	return p.planned(ctx)
}

func (p *planner) planned(ctx context.Context) (map[model.ProjectRef]*askedPlan, error) {
	err := p.run(ctx)
	// An evaluation stopped because the request was given up failed for
	// that, and not for anything of the workspace's: it is no mistake.
	if ctx.Err() != nil {
		return p.reads, ctx.Err()
	}
	return p.reads, err
}

// planner plans the projects of one evaluation, round by round.
type planner struct {
	scopes map[string]*sharedScope
	// nil requests the whole workspace. A scoped request can only grow.
	demand  map[model.ProjectRef]bool
	targets []string
	// A later Plan cannot change a fetch an evaluation already read.
	rootFetches map[model.Label]*pluginv1.Action
	fetches     map[model.Label][]model.Label
	src         Source
	plugins     []*pluginhost.Plugin
	answers     asking
	out         *Evaluation
	evaluate    Evaluator
	st          *basis

	plans  map[model.ProjectRef]*planAnswer
	failed map[model.ProjectRef]string
	// ran is what each evaluation left, by label, with what it was given
	// when it ran.
	ran map[model.Label]*ran
	// furtherRan are the evaluations Plans declared that ran, as they
	// ran: each
	// covers what it covers whether or not a later Plan declares it.
	furtherRan map[model.Label]plan.Action
	// reads are each project's Plan as it was last asked, with what it
	// read of the repository.
	reads map[model.ProjectRef]*askedPlan
	// universe, where it is given, is told the actions of each round
	// before its evaluations run: what they may need.
	universe *[]plan.Action
	// encodings are the declarations of evaluations encoded, by where
	// each is (encoded).
	encodings map[*pluginv1.Action][]byte
	// roots are the directories of the projects each plugin found in a
	// repository, sorted, by the repository and plugin (nestedIn).
	roots map[model.ProjectRef][]string
	// contexts are what each project's Plan is told of where it is
	// (told).
	contexts map[model.ProjectRef]*toldContext
}

// askedPlan is a project's Plan as it was asked: what it was asked, and
// the bytes that request is kept by, what it answered, and what it read
// of the repository to answer.
type askedPlan struct {
	// manifests lists the direct reads used to prove local dependencies
	// when the worker supplied no access record.
	manifests []string
	request   *pluginv1.PlanRequest
	key       []byte
	answer    *pluginv1.PlanResponse
	reads     []pluginhost.Read
	slot      int // position of this call in keptPlanning.rested
	// Reads that determined which further evaluations were requested.
	earlier []pluginhost.Read
}

// planAnswer is a project's Plan, as it was last asked and answered.
type planAnswer struct {
	request []byte
	answer  *pluginv1.PlanResponse
	merged  *pluginv1.Project
	touched map[string]bool
}

// ran is an evaluation as it ran: what it was declared as, encoded
// (planner.encoded), and the sources it was given, and what it left.
type ran struct {
	needs    []model.Label
	fetches  map[model.Label][]model.Label
	declared []byte
	sources  []pattern.Group
	left     Evaluated
}

func newPlanner(src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) *planner {
	return &planner{
		src: src, plugins: plugins, answers: answers, out: out, evaluate: evaluate, st: out.planning,
		plans: map[model.ProjectRef]*planAnswer{}, failed: map[model.ProjectRef]string{},
		ran: map[model.Label]*ran{}, reads: map[model.ProjectRef]*askedPlan{},
		furtherRan: map[model.Label]plan.Action{}, encodings: map[*pluginv1.Action][]byte{}, roots: map[model.ProjectRef][]string{},
		contexts: map[model.ProjectRef]*toldContext{},
	}
}

// covers is an evaluation that covers a project, and the file it leaves
// for it: its own (shard empty) or a shard of it.
type covers struct {
	retired    bool
	evaluation plan.Action
	shard      string
}

// covering are the evaluations that cover each project, as of e, each
// project's sorted by their labels: those its plugin declared of it, and
// those of other projects of its plugin that say they cover it,
// Analyze's, those Plans declare now and those Plans declared that ran.
// They are found once for every project, and hold the evaluations as e
// holds them now.
func (p *planner) covering(e *Evaluation) func(model.ProjectRef) []covers {
	candidates := e.Evaluations
	if len(p.furtherRan) > 0 {
		declared := make(map[model.Label]bool, len(e.Evaluations))
		for _, evaluation := range e.Evaluations {
			declared[evaluation.Label] = true
		}
		for label, had := range p.furtherRan {
			if !declared[label] {
				candidates = append(slices.Clip(candidates), had)
			}
		}
	}
	by := map[model.ProjectRef][]covers{}
	for i, evaluation := range candidates {
		retired := i >= len(e.Evaluations)
		own := model.NewProjectRef(evaluation.Repository, evaluation.ProjectRoot, evaluation.Label.Plugin)
		by[own] = append(by[own], covers{retired: retired, evaluation: evaluation})
		// A project it says it covers, other than its own, by the root
		// as it is written there; each once.
		var shards []string
		for _, cover := range evaluation.Declared.GetEvaluate().GetCovers() {
			if root := cover.GetRoot(); root != own.Root && !slices.Contains(shards, root) {
				shards = append(shards, root)
				ref := model.ProjectRef{Repository: evaluation.Repository, Root: root, Plugin: evaluation.Label.Plugin}
				by[ref] = append(by[ref], covers{retired: retired, evaluation: evaluation, shard: root})
			}
		}
	}
	for _, each := range by {
		slices.SortFunc(each, func(a, b covers) int {
			return strings.Compare(a.evaluation.Label.String(), b.evaluation.Label.String())
		})
	}
	return func(ref model.ProjectRef) []covers { return by[ref] }
}

// run plans every project an evaluation covers, round by round: each
// round runs the evaluations that have not run with what they are given
// now, and asks Plan of each project whose evaluations have all run
// where what they left is not what its Plan was asked with; until a
// round runs nothing and plans nothing anew. A fifth round that would
// run evaluations is refused by name.
func (p *planner) run(ctx context.Context) error {
	p.scopes = make(map[string]*sharedScope)
	defer closeScopes(p.scopes)
	for ref := range p.st.projects {
		if p.scopes[ref.Repository] == nil {
			p.scopes[ref.Repository] = &sharedScope{ctx: ctx}
		}
	}
	// Expansion starts a separate round budget for newly admitted
	// projects. Previously requested projects retain their original limit.
	initial := p.demand
	var round, later int
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fresh, err := p.fresh(nil)
		if err != nil {
			return err
		}
		if p.demand != nil && needsWorkspace(fresh) {
			p.demand = nil
		}
		if err := handEvaluations(ctx, p.src, p.plugins, p.answers, p.st.assembly, fresh); err != nil {
			return err
		}
		p.fetches = nil
		for _, action := range fresh.Actions {
			if action.Declared.GetFetch() != nil {
				if p.fetches == nil {
					p.fetches = make(map[model.Label][]model.Label)
				}
				p.fetches[action.Label] = action.Needs
			}
		}
		var due []plan.Action
		dueAlready := map[model.Label]bool{}
		covering := p.covering(fresh)
		for _, ref := range p.st.order {
			if !p.needsPlan(ref) {
				continue
			}
			for _, each := range covering(ref) {
				if !dueAlready[each.evaluation.Label] && p.due(each) {
					dueAlready[each.evaluation.Label] = true
					due = append(due, each.evaluation)
				}
			}
		}
		if len(due) > 0 {
			if initial == nil || p.demand != nil {
				round++
			} else {
				var old, newly bool
				for _, a := range due {
					if initial[model.NewProjectRef(a.Repository, a.ProjectRoot, a.Label.Plugin)] {
						old = true
					} else {
						newly = true
					}
				}
				if old {
					round++
				}
				if newly {
					later++
				}
			}
			if round > EvaluationRounds || later > EvaluationRounds {
				return endless(due)
			}
			for _, evaluation := range due {
				if err := p.givenNoNested(evaluation); err != nil {
					return err
				}
			}
			if p.universe != nil {
				*p.universe = fresh.Actions
			}
			left := p.evaluate(ctx, due)
			if err := snapshotError(due, left); err != nil {
				return err
			}
			// One that did not run for want of a producer of what is
			// generated, given it whole for the whole repository alone,
			// runs again without it, as if it could not be built.
			if again := withoutFailedProducers(due, left); len(again) > 0 {
				retried := p.evaluate(ctx, again)
				if err := snapshotError(again, retried); err != nil {
					return err
				}
				for label, evaluated := range retried {
					left[label] = evaluated
				}
			}
			for _, evaluation := range due {
				p.ran[evaluation.Label] = &ran{needs: slices.Clone(evaluation.Needs), fetches: p.fetchInputs(evaluation.Needs), declared: p.encoded(evaluation.Declared), sources: pattern.CloneGroups(evaluation.Sources), left: left[evaluation.Label]}
				if !slices.ContainsFunc(p.st.analyzed.Evaluations, func(a plan.Action) bool { return a.Label == evaluation.Label }) {
					p.furtherRan[evaluation.Label] = evaluation
				}
			}
		}
		asked, err := p.plan(ctx, fresh)
		if err != nil {
			return err
		}
		if len(due) == 0 && !asked {
			// Intermediate plans can retain manifest requirements while
			// asking their tool which dependencies come from outside.
			if p.demand != nil && p.needsProviders(fresh) {
				p.demand = nil
				continue
			}
			err := p.finish(ctx)
			if err != errDeferredTest {
				return err
			}
			p.demand = nil
		}
	}
}

var errDeferredTest = errors.New("selected test needs a deferred project")

// givenNoNested holds an evaluation given its project's own directory,
// and not the whole repository, to selecting nothing of a project of its
// plugin nested in its own (Evaluate): each is excluded whole by the
// patterns it is given of its directory, whatever that project comes to
// hold, or it is refused by name, before anything runs.
func (p *planner) givenNoNested(evaluation plan.Action) error {
	if pluginhost.WholeRepositoryOf(evaluation.Declared) != nil {
		return nil
	}
	root := model.NewProjectRef(evaluation.Repository, evaluation.ProjectRoot, evaluation.Label.Plugin).Root
	for _, nested := range p.nestedIn(evaluation.Repository, evaluation.Label.Plugin, root) {
		beneath := nested
		if root != "" {
			beneath = nested[len(root)+1:]
		}
		for _, group := range evaluation.Sources {
			if directory(path.Clean(group.Directory)) != root || pattern.Excludes(group.Patterns, beneath) {
				continue
			}
			return &model.Mistake{Repository: evaluation.Repository, Message: fmt.Sprintf("the evaluation %s may be given files of %s, a project of plugin %s nested in its own: an evaluation given its project's own directory excludes each one nested in it, %q",
				evaluation.Label, path.Join(evaluation.Repository, nested), evaluation.Label.Plugin, "!"+pattern.Escaped(beneath)+"/**")}
		}
	}
	return nil
}

// nestedIn are the directories of the projects a plugin found in a
// repository beneath root, the repository's root being "".
func (p *planner) nestedIn(repository, plugin, root string) []string {
	key := model.NewProjectRef(repository, "", plugin)
	roots, known := p.roots[key]
	if !known {
		for _, ref := range p.st.order {
			if ref.Repository == repository && ref.Plugin == plugin {
				roots = append(roots, ref.Root)
			}
		}
		slices.Sort(roots)
		p.roots[key] = roots
	}
	if root == "" {
		from, _ := slices.BinarySearch(roots, "\x00")
		return roots[from:]
	}
	from, _ := slices.BinarySearch(roots, root+"/")
	to, _ := slices.BinarySearch(roots, root+"0")
	return roots[from:to]
}

// endless refuses evaluations that would run in a round past the last
// (EvaluationRounds), naming each and its project.
func endless(due []plan.Action) error {
	named := make([]string, 0, len(due))
	for _, evaluation := range due {
		named = append(named, fmt.Sprintf("%s, of %s", evaluation.Label, path.Join(evaluation.Repository, evaluation.ProjectRoot)))
	}
	return &model.Mistake{Repository: due[0].Repository, Message: fmt.Sprintf("Plans declared evaluations to run in a round past the %d there are, and are refused: %s", EvaluationRounds, strings.Join(named, "; "))}
}

// fetchInputs records resolved edges through project fetches. A name
// may resolve to a shared fetch in one round and a local one in another,
// even when the evaluation reads the same intermediate fetch both times.
// Shared fetches have no inputs and their declarations are fixed.
func (p *planner) fetchInputs(needs []model.Label) map[model.Label][]model.Label {
	var inputs map[model.Label][]model.Label
	var visit func([]model.Label)
	visit = func(labels []model.Label) {
		for _, label := range labels {
			edges, ok := p.fetches[label]
			if !ok {
				continue
			}
			if _, seen := inputs[label]; seen {
				continue
			}
			if inputs == nil {
				inputs = make(map[model.Label][]model.Label)
			}
			inputs[label] = slices.Clone(edges)
			visit(edges)
		}
	}
	visit(needs)
	return inputs
}

// due says whether an evaluation is to run: it has not, or not as it is
// declared and given now: another declaration or other sources are
// another run of it. It is asked of every evaluation each round, and
// makes nothing.
func (p *planner) due(c covers) bool {
	// A retired evaluation still supplies its result to Plan, even
	// when its fetches are no longer in the graph.
	if c.retired {
		return false
	}
	evaluation := c.evaluation
	had := p.ran[evaluation.Label]
	if had == nil {
		return true
	}
	for label, edges := range had.fetches {
		if now, ok := p.fetches[label]; !ok || !slices.Equal(edges, now) {
			return true
		}
	}
	return !slices.Equal(had.needs, evaluation.Needs) || !bytes.Equal(had.declared, p.encoded(evaluation.Declared)) ||
		!slices.EqualFunc(had.sources, evaluation.Sources, func(a, b pattern.Group) bool {
			return a.Directory == b.Directory && slices.Equal(a.Patterns, b.Patterns)
		})
}

// encoded is an action as it is declared, encoded deterministically,
// once for each declaration: nothing changes a declaration in place
// (plan.CopyActions), so one encoded is known by where it is.
func (p *planner) encoded(declared *pluginv1.Action) []byte {
	if encoded, known := p.encodings[declared]; known {
		return encoded
	}
	encoded, _ := proto.MarshalOptions{Deterministic: true}.Marshal(declared)
	p.encodings[declared] = encoded
	return encoded
}

// fresh is the evaluation as analysis left it, with each project planned
// so far as its Plan says: its actions, what it requires and provides,
// and what each action given the whole repository is given; with what
// each reads of the others resolved. A project an evaluation covers that
// is not planned provides and requires nothing: only its Plan says.
func (p *planner) fresh(withheld map[model.ProjectRef]bool) (*Evaluation, error) {
	e := p.st.analyzed.copied()
	// Each project planned so far is taken out where analysis found it,
	// with what analysis declared of it, and admitted again as its Plan
	// says, in the planner's order: what is left of analysis keeps its
	// order, and what each Plan says follows it, as if each were taken
	// out and admitted in turn. Shared fetches survive removal of a
	// project and are merged from the current answers below.
	at := make(map[model.ProjectRef]int, len(e.Projects))
	for i := len(e.Projects) - 1; i >= 0; i-- {
		at[e.Projects[i].Ref()] = i
	}
	var replanned []model.ProjectRef
	bases := map[model.ProjectRef]graph.Project{}
	for _, ref := range p.st.order {
		i, found := at[ref]
		if p.plans[ref] == nil || !found {
			continue
		}
		base := e.Projects[i]
		base.Provides, base.Requires = nil, nil
		bases[ref] = base
		replanned = append(replanned, ref)
	}
	if len(replanned) > 0 {
		out := 0
		for i, project := range e.Projects {
			if _, taken := bases[project.Ref()]; taken && at[project.Ref()] == i {
				continue
			}
			e.Projects[out] = project
			out++
		}
		clear(e.Projects[out:])
		e.Projects = e.Projects[:out]
		of := func(action plan.Action) bool {
			_, taken := bases[model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)]
			return taken && !action.IsShared()
		}
		e.Actions = slices.DeleteFunc(e.Actions, of)
		e.Evaluations = slices.DeleteFunc(e.Evaluations, of)
	}
	planned := map[string]*wholeRepository{}
	// A further evaluation given the whole repository is held once every
	// project planned so far is admitted again, so that what each leaves
	// is known whichever is admitted first.
	var held []int
	for _, ref := range replanned {
		answered, base := p.plans[ref], bases[ref]
		// What the project generates is admitted again with it, as
		// Analyze said it (CheckPlan): the claims analysis admitted go
		// first, so that the workspace claims each once.
		e.Generated = slices.DeleteFunc(slices.Clone(e.Generated), func(claim plan.GeneratedSource) bool {
			return claim.Repository == ref.Repository && claim.Producer.Plugin == ref.Plugin && model.NewProjectRef(claim.Repository, claim.ProjectRoot, ref.Plugin).Root == ref.Root
		})
		found := p.st.projects[ref]
		before, evaluations := len(e.Actions), len(e.Evaluations)
		if err := admit(base, answered.merged, found.generates, found.context, &e, len(found.project.GetActions())); err != nil {
			return nil, err
		}
		// A further evaluation reads no checkout copy of what a producer
		// generates, as the evaluations of analysis do (evaluate).
		for i := range e.Evaluations[evaluations:] {
			e.Evaluations[evaluations+i].GeneratedSources = e.Generated
		}
		// What a Plan added that is given the whole repository is given
		// it as Analyze's actions are (leftOut gives every action that is
		// no evaluation what it is given once every Plan has added what
		// it adds); and a further evaluation it no longer declares is not
		// run again.
		whole := planned[ref.Repository]
		if whole == nil {
			whole = p.st.wholes[ref.Repository]
		}
		for _, added := range [][]plan.Action{e.Actions[before:], e.Evaluations[evaluations:]} {
			for i := range added {
				action := &added[i]
				if !action.Whole {
					continue
				}
				// A manifest-only evaluation may be the first project
				// whose Plan asks for the repository. Keep this round's
				// selection separate from the shared analysis.
				if whole == nil {
					whole = wholeOf(ref.Repository, p.st.analyzed)
				}
				action.Sources = append(action.Sources, wholeFor(whole.group(), action.Declared))
			}
		}
		for i := evaluations; i < len(e.Evaluations); i++ {
			if e.Evaluations[i].Whole && e.Evaluations[i].Declared.GetEvaluate() != nil {
				held = append(held, i)
			}
		}
		planned[ref.Repository] = whole
		e.Projects[len(e.Projects)-1].Closed = true
	}
	if len(held) > 0 {
		left := placesLeftOf(e.Actions, e.Evaluations)
		for _, i := range held {
			planned[e.Evaluations[i].Repository].hold(&e.Evaluations[i], &e, left)
		}
	}
	for repository, whole := range planned {
		leftOut(repository, &e, whole)
	}
	covering := p.covering(&e)
	for i := range e.Projects {
		if ref := e.Projects[i].Ref(); p.plans[ref] == nil && len(covering(ref)) > 0 {
			e.Projects[i].Provides, e.Projects[i].Requires = nil, nil
			if withheld != nil {
				withheld[ref] = true
			}
		}
	}
	// Resolve indexes actions by label. Check before an evaluation
	// can use a shared fetch in place of a root project's own action.
	if len(e.shared) > 0 {
		labels := make(map[model.Label]bool, len(e.Actions)+len(e.Evaluations))
		if err := distinct(labels, e.Actions); err != nil {
			return nil, err
		}
		if err := distinct(labels, e.Evaluations); err != nil {
			return nil, err
		}
	}
	// At the root a project fetch and shared fetch resolve to the
	// same label. Changing between them must also invalidate the plan.
	for _, a := range e.Actions {
		if a.Label.Path != a.Repository || (a.Declared.GetSharedFetch() == nil && a.Declared.GetFetch() == nil) {
			continue
		}
		if p.rootFetches == nil {
			p.rootFetches = make(map[model.Label]*pluginv1.Action)
		}
		first := p.rootFetches[a.Label]
		if first != nil && (first.GetSharedFetch() != nil || a.Declared.GetSharedFetch() != nil) && !proto.Equal(first, a.Declared) {
			return nil, &model.Mistake{Message: fmt.Sprintf("%s is declared differently across planning rounds", a.Label)}
		}
		p.rootFetches[a.Label] = a.Declared
	}
	if err := resolve(&e, func(ref plan.Reference) []string { return evaluatedAt(e.Evaluations, ref) }, nil); err != nil {
		return nil, err
	}
	return &e, nil
}

// plan asks Plan of each project whose evaluations have all run
// where what they left is not what its Plan was last asked with, and
// says whether it asked any. The projects are asked several at once, and
// what each answered is taken in their order, so that the first mistake
// in that order is the one said.
func (p *planner) plan(ctx context.Context, fresh *Evaluation) (bool, error) {
	type asking struct {
		ref      model.ProjectRef
		covering []covers
		request  *pluginv1.PlanRequest
		encoded  []byte
		touched  map[string]bool
		answer   *pluginv1.PlanResponse
		again    bool
		reads    []pluginhost.Read
		err      error
	}
	var asks []*asking
	coverage := p.covering(fresh)
	for _, ref := range p.st.order {
		if !p.needsPlan(ref) {
			continue
		}
		covering := coverage(ref)
		if len(covering) == 0 || slices.ContainsFunc(covering, func(c covers) bool { return p.due(c) }) {
			continue
		}
		request, encoded, touched, err := p.request(ref, covering)
		if err != nil {
			if errors.As(err, new(*failedEvaluation)) {
				p.failed[ref] = err.Error()
				continue
			}
			// What was asked before it is said first, as it would have
			// been had each been asked in turn.
			asks = append(asks, &asking{ref: ref, err: err})
			break
		}
		if before := p.plans[ref]; before != nil && bytes.Equal(before.request, encoded) {
			continue
		}
		asks = append(asks, &asking{ref: ref, covering: covering, request: request, encoded: encoded, touched: touched})
	}
	_ = each(len(asks), func(i int) error {
		a := asks[i]
		if a.err == nil {
			a.answer, a.again, a.reads, a.err = p.ask(ctx, a.ref, a.request, a.encoded)
		}
		return nil
	})
	asked := false
	for _, a := range asks {
		if a.err != nil {
			return false, a.err
		}
		// Counted as Analyze's answers are: a run of a program or a
		// release says the plugins it asked to plan as a build does.
		p.out.count(a.again)
		call := &askedPlan{request: a.request, key: a.encoded, answer: a.answer, reads: a.reads}
		if prior := p.reads[a.ref]; prior != nil {
			call.earlier = append(prior.earlier, prior.reads...)
		}
		p.reads[a.ref] = call
		found := p.st.projects[a.ref]
		merged, err := pluginhost.CheckPlan(a.ref.Plugin, found.project, a.answer)
		if err != nil {
			return false, err
		}
		if err := p.declaredFurther(a.ref, a.covering, a.answer); err != nil {
			return false, err
		}
		if err := p.handsFiles(ctx, a.ref, merged); err != nil {
			return false, err
		}
		// A plain executor cannot report file access. Only an exact file
		// read recorded by the host for this Plan is evidence in that case.
		if p.out.Root == "" {
			for _, read := range a.reads {
				if read.Import == "read" && read.Found {
					a.touched[read.Argument] = true
				}
			}
		}
		p.plans[a.ref] = &planAnswer{request: a.encoded, answer: a.answer, merged: merged, touched: a.touched}
		asked = true
	}
	return asked, nil
}

// failedEvaluation is an evaluation that failed, or left what no Plan
// reads: the author's mistake, which fails the build.
type failedEvaluation struct{ *model.Mistake }

func (f *failedEvaluation) Unwrap() error { return f.Mistake }

// request is what Plan is asked of a project: the files the evaluations
// that cover it left for it, whole, with their digests, at most
// plan.ReportAtMost of them in all; the bytes it is kept by (keyOf):
// what was asked is kept by its digests, not its files, which may be
// plan.ReportAtMost; and the files they were seen to read.
func (p *planner) request(ref model.ProjectRef, covering []covers) (*pluginv1.PlanRequest, []byte, map[string]bool, error) {
	told, err := p.told(ref)
	if err != nil {
		return nil, nil, nil, err
	}
	request := &pluginv1.PlanRequest{Context: told.context, Root: ref.Root}
	left := 0
	touched := map[string]bool{}
	at := path.Join(ref.Repository, ref.Root)
	if at == "" {
		at = "the repository's root"
	}
	failing := func(format string, args ...any) error {
		return &failedEvaluation{&model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("the project at %s cannot be planned: ", at) + fmt.Sprintf(format, args...)}}
	}
	for _, each := range covering {
		had := p.ran[each.evaluation.Label].left
		if had.Failed != nil && had.Unrun {
			return nil, nil, nil, fmt.Errorf("the project at %s cannot be planned: its evaluation %s could not be run on the grid: %w", at, each.evaluation.Label, had.Failed)
		}
		if had.Failed != nil {
			return nil, nil, nil, failing("its evaluation %s failed: %v", each.evaluation.Label, had.Failed)
		}
		for _, file := range had.Touched {
			touched[file] = true
		}
		file := had
		if each.shard != "" {
			file = had.Shards[each.shard]
		}
		if file.SHA256 == "" {
			return nil, nil, nil, failing("its evaluation %s left nothing for it", each.evaluation.Label)
		}
		left += len(file.Content)
		request.Evaluations = append(request.Evaluations, &pluginv1.EvaluationResult{
			Root: each.evaluation.ProjectRoot, Action: each.evaluation.Name(), Sha256: file.SHA256, Size: uint64(len(file.Content)), Content: file.Content,
		})
		// What its tool left for its own project beside the result.
		if each.shard != "" {
			continue
		}
		for _, more := range had.Files {
			left += len(more.Content)
			request.Evaluations = append(request.Evaluations, &pluginv1.EvaluationResult{
				Root: each.evaluation.ProjectRoot, Action: each.evaluation.Name(), Sha256: more.SHA256, Size: uint64(len(more.Content)), Content: more.Content, Path: more.Path,
			})
		}
	}
	if left > plan.ReportAtMost {
		return nil, nil, nil, failing("its evaluations left %d bytes for it, more than the %d its Plan is given; nothing is cut", left, plan.ReportAtMost)
	}
	return request, planKey(told.encoded, request), touched, nil
}

// keyOf is a Plan request as it is kept and known by: each file an
// evaluation left by its digest alone, not its content, which the
// digest says. Any other request is itself.
func keyOf(request proto.Message) proto.Message {
	if reporting, ok := request.(*pluginv1.ReportRequest); ok {
		return reportKey(reporting)
	}
	planning, ok := request.(*pluginv1.PlanRequest)
	if !ok {
		return request
	}
	keyed := &pluginv1.PlanRequest{Context: planning.GetContext(), Root: planning.GetRoot()}
	for _, each := range planning.GetEvaluations() {
		keyed.Evaluations = append(keyed.Evaluations, &pluginv1.EvaluationResult{Root: each.GetRoot(), Action: each.GetAction(), Sha256: each.GetSha256(), Size: each.GetSize(), Path: each.GetPath()})
	}
	return keyed
}

// reportKey is a Report request about a tool's report as it is kept and
// known by: the report by its digest alone. Any other is itself.
func reportKey(request *pluginv1.ReportRequest) proto.Message {
	strip := func(report *pluginv1.ToolReport) *pluginv1.ToolReport {
		return &pluginv1.ToolReport{Sha256: report.GetSha256(), Size: report.GetSize()}
	}
	keyed := &pluginv1.ReportRequest{Context: request.GetContext(), Root: request.GetRoot(), Action: request.GetAction()}
	switch of := request.GetOf().(type) {
	case *pluginv1.ReportRequest_Test:
		keyed.Of = &pluginv1.ReportRequest_Test{Test: &pluginv1.TestRun{ExitCode: of.Test.GetExitCode(), Report: strip(of.Test.GetReport())}}
	case *pluginv1.ReportRequest_Export:
		keyed.Of = &pluginv1.ReportRequest_Export{Export: &pluginv1.ExportRun{Export: of.Export.GetExport(), Report: strip(of.Export.GetReport())}}
	default:
		return request
	}
	return keyed
}

// ask asks a project's plugin to plan it, and says whether the answer
// was one given before, and what the plugin read to give it. It is
// asked of several projects at once, and changes nothing of the planner.
func (p *planner) ask(ctx context.Context, ref model.ProjectRef, request *pluginv1.PlanRequest, key []byte) (*pluginv1.PlanResponse, bool, []pluginhost.Read, error) {
	plugin := pluginhost.Named(p.st.plugins, ref.Plugin)
	if plugin == nil {
		return nil, false, nil, fmt.Errorf("plugin %s, which found %s, is not loaded", ref.Plugin, ref)
	}
	view := repositoryView{metadata: p.st.assembly.metadata, source: listedView{Source: p.src, generated: p.out.Generated}, repository: ref.Repository, scope: p.scopes[ref.Repository]}
	answer := &pluginv1.PlanResponse{}
	again, reads, err := p.answers.askObserved(keyed(ctx, request, key), plugin, view, "Plan", request, answer)
	switch {
	case errors.Is(err, pluginhost.ErrUnsupported):
		return nil, false, nil, &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("plugin %s declares an evaluation of %s and serves no Plan: the project cannot be planned", ref.Plugin, ref)}
	case err != nil:
		return nil, false, nil, mistaken(ref.Repository, err)
	}
	return answer, again, reads, nil
}

// handsFiles holds the files a Plan says its project hands over
// (Provision.files) to what they may be: each a file of the project, or
// one its producer generates there, and of no project of the plugin
// nested in it.
func (p *planner) handsFiles(ctx context.Context, ref model.ProjectRef, merged *pluginv1.Project) error {
	nested := p.nestedIn(ref.Repository, ref.Plugin, ref.Root)
	for _, provide := range merged.GetProvides() {
		for _, file := range provide.GetFiles() {
			at := path.Join(ref.Root, file)
			refused := func(why string) error {
				return &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("the Plan of %s hands over %s with %s, which %s", ref, file, provide.GetCoordinate().GetName(), why)}
			}
			if i := slices.IndexFunc(nested, func(root string) bool { return strings.HasPrefix(at, root+"/") }); i >= 0 {
				return refused(fmt.Sprintf("is of the project at %s nested in it", nested[i]))
			}
			if slices.ContainsFunc(p.st.analyzed.Generated, func(claim plan.GeneratedSource) bool { return claim.Covers(ref.Repository, at) }) {
				continue
			}
			there, err := p.src.Within(ctx, ref.Repository, ref.Root, []string{pattern.All(pattern.Escaped(file))})
			if err != nil {
				return err
			}
			if !slices.Contains(there, at) {
				return refused("is no file of it")
			}
		}
	}
	return nil
}

// declaredFurther holds the evaluations a Plan declares to what it may:
// of its project, covering only projects the evaluations that led to it
// cover. Each new one runs in the next round.
func (p *planner) declaredFurther(ref model.ProjectRef, covering []covers, answer *pluginv1.PlanResponse) error {
	led := map[string]bool{}
	for _, each := range covering {
		for _, cover := range each.evaluation.Declared.GetEvaluate().GetCovers() {
			led[cover.GetRoot()] = true
		}
	}
	for _, action := range answer.GetActions() {
		for _, cover := range action.GetEvaluate().GetCovers() {
			if !led[cover.GetRoot()] {
				label := model.Label{Path: path.Join(ref.Repository, ref.Root), Plugin: ref.Plugin, Name: action.GetName()}
				return &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("the Plan of %s declares %s, which covers %s: no evaluation that led to it covers %s", ref, label, cover.GetRoot(), cover.GetRoot())}
			}
		}
	}
	return nil
}

// finish makes out of what was planned: each project planned as its Plan
// says, held to what its evaluations were seen to read; a project whose
// evaluation failed, where a query listed it, with why; and the whole
// assembled.
func (p *planner) finish(ctx context.Context) error {
	a := *p.st.assembly
	a.withheld = make(map[model.ProjectRef]bool)
	for ref := range p.failed {
		a.withheld[ref] = true
	}
	e, err := p.fresh(a.withheld)
	if err != nil {
		return err
	}
	if err := p.seen(e); err != nil {
		return err
	}
	p.unplanned(e)
	labels := make(map[model.Label]bool, len(e.Actions)+len(e.Evaluations))
	if err := distinct(labels, e.Actions); err != nil {
		return err
	}
	if err := distinct(labels, e.Evaluations); err != nil {
		return err
	}
	if p.demand != nil && len(a.tests) > 0 {
		d := &deferredTests{targets: p.targets, pending: map[model.Label]bool{}}
		for _, evaluation := range e.Evaluations {
			if !p.demand[model.NewProjectRef(evaluation.Repository, evaluation.ProjectRoot, evaluation.Label.Plugin)] {
				d.evaluations = append(d.evaluations, evaluation)
			}
		}
		a.deferred = d
	}
	if err := assemble(ctx, p.src, p.plugins, p.answers, &a, labels, e); err != nil {
		return err
	}
	if a.deferred != nil && a.deferred.reached(e, p.demand) {
		return errDeferredTest
	}
	e.ExecutionPlatform = p.out.ExecutionPlatform
	e.Root, e.Asked, e.Again, e.planning = p.out.Root, p.out.Asked, p.out.Again, p.out.planning
	e.reaching, e.reaches = reachingUnplanned(p.st.analyzed, e)
	if err := provided(e); err != nil {
		return err
	}
	*p.out = *e
	return nil
}

// provided refuses by name a file of its repository that a project
// requires (the ecosystem "file": what another project's action leaves,
// an image's layer of a jar or of a program) and no project of the
// workspace provides, where it was said, before anything runs: the
// action that reads it would be handed nothing and fail for want of the
// file. It is asked where planning ends (finish) and, of a workspace with
// no evaluation, where nothing is planned, of what Analyze said. Where a
// project could not be planned, what its Plan would have
// provided is not known, and nothing is refused for want of it.
func provided(e *Evaluation) error {
	if len(e.Unplanned) > 0 {
		return nil
	}
	for _, project := range e.Projects {
		for _, requirement := range project.Requires {
			if requirement.Outside || requirement.Coordinate.Ecosystem != "file" {
				continue
			}
			if _, held := e.Graph.ProvidedBy(project.Repository, requirement.Coordinate); held {
				continue
			}
			return &model.Mistake{Repository: project.Repository, File: requirement.File, Line: int(requirement.Line), Rule: "graph/file-provided-by-nothing",
				Message: fmt.Sprintf("%s reads %s, which the checkout does not hold and no project of the workspace provides", project.Path(), requirement.Coordinate.Name),
				Help:    "Name a file the checkout holds, or one a project's action leaves (a Go program's package, a Maven project's main artifact)."}
		}
	}
	return nil
}

// seen holds what each Plan that replaces its project's interface says
// it needs to the manifest reads recorded for that project. Plain workers
// use the plugin host’s tracked Plan reads. A Plan that keeps what Analyze said is
// not held to it: Analyze's checks held that.
func (p *planner) seen(e *Evaluation) error {
	resolved, err := graph.Resolve(e.Projects)
	if err != nil {
		return err
	}
	for _, project := range e.Projects {
		planned := p.plans[project.Ref()]
		if planned == nil || planned.answer.GetPlannedInterface().GetReplace() == nil {
			continue
		}
		for _, requirement := range project.Requires {
			if requirement.Outside {
				continue
			}
			provider, held := resolved.ProvidedBy(project.Repository, requirement.Coordinate)
			if !held || provider.Repository != project.Repository {
				continue
			}
			if planned.touched[provider.Manifest] {
				if p.out.Root == "" {
					call := p.reads[project.Ref()]
					call.manifests = append(call.manifests, provider.Manifest)
				}
				continue
			}
			return &model.Mistake{Repository: project.Repository, File: requirement.File, Line: int(requirement.Line),
				Message: fmt.Sprintf("the Plan of %s says it requires %s, which %s provides, whose manifest %s no evaluation of it was seen to read", project.Ref(), requirement.Coordinate, provider.Path(), provider.Manifest)}
		}
	}
	return nil
}

// unplanned lists each project whose evaluation failed with why, and as
// providing and requiring nothing, which only its tool could say.
func (p *planner) unplanned(e *Evaluation) {
	if len(p.failed) == 0 {
		return
	}
	e.Unplanned = map[model.ProjectRef]string{}
	for i := range e.Projects {
		project := &e.Projects[i]
		if why := p.failed[project.Ref()]; why != "" {
			project.Failure, project.Provides, project.Requires = why, nil, nil
			e.Unplanned[project.Ref()] = why
		}
	}
}

// Planned evaluates a workspace as Evaluate does, every plugin told the
// one root every action of the grid runs at (Context.root), and plans each project with an
// evaluation from what its evaluations left, run on the grid. What a run
// of a program and a release work on is planned as a build's is, so that
// a program, an action or a member a Plan declares is there. A project
// whose evaluation fails is kept unplanned (Unplanned), as a build keeps
// it: what reaches it is refused (ReachesUnplanned, NeedsUnplanned). A
// workspace with evaluations and no grid to run them on fails it by
// name, as it fails a build. A workspace with no evaluation is
// Evaluate's, at no cost more.
func Planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, profile typev1.Profile, entities []record.Located, root, platform string, grid Grid) (Evaluation, error) {
	return plannedWhole(ctx, src, plugins, answers, profile, entities, root, platform, grid)
}

// plannedWhole is Planned, of whatever answers.
func plannedWhole(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root, platform string, grid Grid) (Evaluation, error) {
	out, err := evaluateWithMetadata(ctx, src, plugins, answers, profile, entities, root, platform, &metadataPhase{src: src, grid: grid})
	if err != nil {
		return out, err
	}
	if len(out.Evaluations) == 0 {
		// Nothing is planned anew, so what Analyze said is held to what
		// the workspace provides here, as finish holds a Plan's.
		return out, provided(&out)
	}
	if grid == nil {
		return out, errNoGrid
	}
	var universe []plan.Action
	evaluator := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		_, left, _ := grid.run(ctx, src, universe, evaluations)
		return left
	}
	_, err = plannedReads(ctx, src, plugins, answers, &out, evaluator, &universe)
	return out, err
}

func (p *planner) needsPlan(ref model.ProjectRef) bool {
	return p.failed[ref] == "" && (p.demand == nil || p.demand[ref])
}

// A stale input invalidates the run's snapshot, even if the project whose
// tool discovered it is outside the final selection. Preserve the cause.
func snapshotError(actions []plan.Action, results map[model.Label]Evaluated) error {
	for i := range actions {
		if err := results[actions[i].Label].Failed; err != nil {
			var changed *source.Changed
			if errors.As(err, &changed) {
				return err
			}
		}
	}
	return nil
}
