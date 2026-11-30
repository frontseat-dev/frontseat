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

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/wire"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// EvaluatedAtMost is the most an evaluation may leave, which a plugin
// reads whole through the host: more fails the build by name, and
// nothing is cut.
const EvaluatedAtMost = pluginhost.EvaluationAtMost

// Evaluated is what an evaluation left: the bytes of its one file, whole,
// and their sha256, as the grid holds the file by; or why it failed.
type Evaluated struct {
	Content []byte
	SHA256  string
	Failed  error
	// Shards are what it left for each project it covers, by the
	// project's directory.
	Shards map[string]Evaluated
	// Touched are the files of the repository the worker saw it read.
	Touched []string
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
	order []model.ProjectRef
	// provides are the ecosystems each plugin says its Plan may provide
	// of (DescribeResponse.plan_provides), and plugins the plugins.
	provides map[string][]string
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
		e.planning = &basis{wholeIn: map[string]bool{}, wholes: map[string]*wholeRepository{}, projects: map[model.ProjectRef]foundProject{}, provides: map[string][]string{}}
	}
	return e.planning
}

// found keeps each project a plugin found of a repository, as it found
// it.
func (p *basis) found(plugin *pluginhost.Plugin, repository string, requests []*pluginv1.AnalyzeRequest, answered []*pluginv1.AnalyzeResponse) {
	name := plugin.Description.GetName()
	p.provides[name] = plugin.Description.GetPlanProvides()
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

// planned evaluates the projects of what a build was pointed at
// (targets), plans each from what its evaluations left (Plan), follows
// what each then needs, as Analyze and its Plan say, to the projects
// reached, and evaluates and plans those, until nothing new is reached.
// What a Plan answers is added to out: its actions, resolved among the
// others, and its requirements, which replace what Analyze said of the
// same coordinates. A file the tool says it read that its evaluation was
// not given, a path of the worker's in the answer, and an evaluation that
// failed or left more than EvaluatedAtMost, each fail the plan by name,
// where they were reached. A workspace with no evaluation is left as it
// is, at no cost.
func planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, targets []string, evaluate Evaluator) error {
	_, err := plannedReads(ctx, src, plugins, answers, out, targets, evaluate, nil)
	return err
}

// plannedReads is planned, and says what each Plan read of the
// repository, by which what was planned is held to a later source.
func plannedReads(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, targets []string, evaluate Evaluator, universe *[]plan.Action) (map[model.ProjectRef][]pluginhost.Read, error) {
	if len(out.Evaluations) == 0 {
		return nil, nil
	}
	p := newPlanner(src, plugins, answers, out, evaluate, false)
	p.universe = universe
	return p.reads, p.run(ctx, p.pointed(targets))
}

// listedAll evaluates every project with an evaluation, for a query of
// the whole graph, and plans each it can: a project whose evaluation
// failed is kept in out.Unplanned, by its path, with why, and the rest
// are answered.
func listedAll(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	_, err := listedReads(ctx, src, plugins, answers, out, evaluate, nil)
	return err
}

// listedReads is listedAll, and says what each Plan read of the
// repository.
func listedReads(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, universe *[]plan.Action) (map[model.ProjectRef][]pluginhost.Read, error) {
	if len(out.Evaluations) == 0 {
		return nil, nil
	}
	p := newPlanner(src, plugins, answers, out, evaluate, true)
	p.universe = universe
	return p.reads, p.run(ctx, p.everyCovered())
}

// planner plans the projects of one evaluation, round by round.
type planner struct {
	src      Source
	plugins  []*pluginhost.Plugin
	answers  asking
	out      *Evaluation
	evaluate Evaluator
	st       *basis
	// listing says it plans for a query of the whole graph, where an
	// evaluation that failed is listed and the rest answered.
	listing bool

	reached map[model.ProjectRef]bool
	plans   map[model.ProjectRef]*planAnswer
	failed  map[model.ProjectRef]string
	// ran is what each evaluation left, by label, with what it was given
	// and declared as when it ran.
	ran map[model.Label]*ran
	// further are the evaluations Plans declared, in the order of the
	// rounds they were declared in, and excluded what each evaluation is
	// to be given without, beyond what it excludes.
	further  []model.Label
	excluded map[model.Label][]string
	// furtherRan are the further evaluations that ran, as they ran: each
	// covers what it covers whether or not a later Plan declares it.
	furtherRan map[model.Label]plan.Action
	// reads are what each Plan read of the repository.
	reads map[model.ProjectRef][]pluginhost.Read
	// universe, where it is given, is told the actions of each round
	// before its evaluations run: what they may need.
	universe *[]plan.Action
}

// planAnswer is a project's Plan, as it was last asked and answered.
type planAnswer struct {
	request []byte
	answer  *pluginv1.PlanResponse
	merged  *pluginv1.Project
	touched map[string]bool
}

// ran is an evaluation as it ran: what it was declared as, what it was
// given (by the key of both), and what it left.
type ran struct {
	declared *pluginv1.Action
	given    string
	left     Evaluated
}

func newPlanner(src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, listing bool) *planner {
	return &planner{
		src: src, plugins: plugins, answers: answers, out: out, evaluate: evaluate, st: out.planning, listing: listing,
		reached: map[model.ProjectRef]bool{}, plans: map[model.ProjectRef]*planAnswer{}, failed: map[model.ProjectRef]string{},
		ran: map[model.Label]*ran{}, excluded: map[model.Label][]string{}, reads: map[model.ProjectRef][]pluginhost.Read{},
		furtherRan: map[model.Label]plan.Action{},
	}
}

// pointed are the projects what a build was pointed at is of: those at
// or beneath a directory, the deepest above a file, those of an entity,
// and that of an action; every project where it was pointed at nothing.
// What points at nothing is said so once planned (plan.Of).
func (p *planner) pointed(targets []string) []model.ProjectRef {
	projects := p.st.analyzed.Projects
	var out []model.ProjectRef
	add := func(match func(graph.Project) bool) bool {
		matched := false
		for _, project := range projects {
			if match(project) {
				out, matched = append(out, project.Ref()), true
			}
		}
		return matched
	}
	beneath := func(directory string) func(graph.Project) bool {
		return func(project graph.Project) bool {
			at := project.Path()
			return directory == "" || at == directory || strings.HasPrefix(at, directory+"/")
		}
	}
	if len(targets) == 0 {
		add(func(graph.Project) bool { return true })
		return out
	}
	for _, target := range targets {
		switch {
		case strings.HasPrefix(target, "//"):
			if label, err := model.ParseLabel(target); err == nil {
				add(func(project graph.Project) bool {
					return project.Path() == label.Path && project.Plugin == label.Plugin
				})
			}
		case isDirectory(target):
			at, _ := plan.Directory(target)
			if add(beneath(at)) {
				continue
			}
			deepest := ""
			for _, project := range projects {
				if strings.HasPrefix(at, project.Path()+"/") && len(project.Path()) > len(deepest) {
					deepest = project.Path()
				}
			}
			if deepest != "" {
				add(beneath(deepest))
			}
		default:
			for _, entity := range p.out.Entities {
				if entity.Ref.Name == target || entity.Ref.String() == target {
					add(beneath(entity.Path()))
				}
			}
		}
	}
	return out
}

// isDirectory says whether a target is a path (plan.Directory).
func isDirectory(target string) bool {
	_, is := plan.Directory(target)
	return is
}

// everyCovered is every project an evaluation covers.
func (p *planner) everyCovered() []model.ProjectRef {
	var out []model.ProjectRef
	for _, ref := range p.st.order {
		if len(p.covering(ref, p.st.analyzed)) > 0 {
			out = append(out, ref)
		}
	}
	return out
}

// covers is an evaluation that covers a project, and the file it leaves
// for it: its own (shard empty) or a shard of it.
type covers struct {
	evaluation plan.Action
	shard      string
}

// covering are the evaluations that cover a project, as of e: its own
// Analyze declared first, in their order; then those of other projects
// of its plugin that cover it, by their directories in order; then those
// Plans declared, in the order of the rounds they were declared in.
func (p *planner) covering(ref model.ProjectRef, e *Evaluation) []covers {
	var own, others, later []covers
	candidates := e.Evaluations
	for _, label := range p.further {
		if had, ran := p.furtherRan[label]; ran && !slices.ContainsFunc(e.Evaluations, func(a plan.Action) bool { return a.Label == label }) {
			candidates = append(slices.Clip(candidates), had)
		}
	}
	for _, evaluation := range candidates {
		if evaluation.Repository != ref.Repository || evaluation.Label.Plugin != ref.Plugin {
			continue
		}
		root := model.NewProjectRef(evaluation.Repository, evaluation.ProjectRoot, ref.Plugin).Root
		at := covers{evaluation: evaluation}
		if root != ref.Root {
			if !slices.ContainsFunc(evaluation.Declared.GetEvaluate().GetCovers(), func(c *pluginv1.Coverage) bool { return c.GetRoot() == ref.Root }) {
				continue
			}
			at.shard = ref.Root
		}
		switch {
		case slices.Contains(p.further, evaluation.Label):
			later = append(later, at)
		case root == ref.Root:
			own = append(own, at)
		default:
			others = append(others, at)
		}
	}
	slices.SortStableFunc(others, func(a, b covers) int { return strings.Compare(a.evaluation.ProjectRoot, b.evaluation.ProjectRoot) })
	slices.SortStableFunc(later, func(a, b covers) int {
		return slices.Index(p.further, a.evaluation.Label) - slices.Index(p.further, b.evaluation.Label)
	})
	return slices.Concat(own, others, later)
}

// run plans the projects reached from those given, round by round: each
// round runs the evaluations of the reached projects that have not run
// with what they are given now, asks Plan of each reached project whose
// evaluations have all run where what they left is not what its Plan
// was asked with, and follows what each then needs; until a round runs
// nothing, plans nothing anew and reaches nothing new.
func (p *planner) run(ctx context.Context, from []model.ProjectRef) error {
	for _, ref := range from {
		p.reached[ref] = true
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fresh, err := p.fresh()
		if err != nil {
			return err
		}
		var due []plan.Action
		for _, ref := range p.st.order {
			if !p.reached[ref] || p.failed[ref] != "" {
				continue
			}
			for _, each := range p.covering(ref, fresh) {
				if p.due(each.evaluation) && !slices.ContainsFunc(due, func(a plan.Action) bool { return a.Label == each.evaluation.Label }) {
					due = append(due, each.evaluation)
				}
			}
		}
		if len(due) > 0 {
			if p.universe != nil {
				*p.universe = fresh.Actions
			}
			left := p.evaluate(ctx, due)
			for _, evaluation := range due {
				p.ran[evaluation.Label] = &ran{declared: evaluation.Declared, given: givenKey(evaluation), left: left[evaluation.Label]}
				if slices.Contains(p.further, evaluation.Label) {
					p.furtherRan[evaluation.Label] = evaluation
				}
			}
		}
		asked, err := p.plan(ctx, fresh)
		if err != nil {
			return err
		}
		more := p.reach()
		if len(due) == 0 && !asked && !more {
			break
		}
	}
	return p.finish(ctx)
}

// due says whether an evaluation is to run: it has not, or not given
// what it is given now.
func (p *planner) due(evaluation plan.Action) bool {
	had := p.ran[evaluation.Label]
	return had == nil || had.given != givenKey(evaluation)
}

// givenKey is what an evaluation is declared as and given, as one key:
// another key is another run of it.
func givenKey(evaluation plan.Action) string {
	declared := proto.CloneOf(evaluation.Declared)
	declared.Name = ""
	encoded, _ := proto.MarshalOptions{Deterministic: true}.Marshal(declared)
	var b strings.Builder
	b.Write(encoded)
	for _, group := range evaluation.Sources {
		fmt.Fprintf(&b, "\x00%s\x00%s", group.Directory, strings.Join(group.Patterns, "\x00"))
	}
	return b.String()
}

// fresh is the evaluation as analysis left it, with each project planned
// so far as its Plan says: its actions, what it requires and provides,
// and what each action given the whole repository is given; with what
// each reads of the others resolved. A project an evaluation covers that
// is not planned provides what Analyze said as a guess.
func (p *planner) fresh() (*Evaluation, error) {
	e := p.st.analyzed.Clone()
	for _, ref := range p.st.order {
		planned := p.plans[ref]
		if planned == nil {
			continue
		}
		at := slices.IndexFunc(e.Projects, func(project graph.Project) bool { return project.Ref() == ref })
		if at < 0 {
			continue
		}
		base := e.Projects[at]
		base.Provides, base.Requires = nil, nil
		e.Projects = slices.Delete(e.Projects, at, at+1)
		of := func(action plan.Action) bool {
			return !action.IsShared() && action.Repository == ref.Repository && action.Label.Plugin == ref.Plugin && model.NewProjectRef(action.Repository, action.ProjectRoot, ref.Plugin).Root == ref.Root
		}
		e.Actions = slices.DeleteFunc(e.Actions, of)
		e.Evaluations = slices.DeleteFunc(e.Evaluations, of)
		found := p.st.projects[ref]
		before, evaluations := len(e.Actions), len(e.Evaluations)
		if err := admit(base, planned.merged, found.generates, found.context, &e); err != nil {
			return nil, err
		}
		// What a Plan added that is given the whole repository is given
		// it as Analyze's actions are; and a further evaluation it no
		// longer declares is not run again.
		if whole := p.st.wholes[ref.Repository]; whole != nil {
			for _, added := range [][]plan.Action{e.Actions[before:], e.Evaluations[evaluations:]} {
				for i := range added {
					if given := pluginhost.WholeRepositoryOf(added[i].Declared); given != nil {
						added[i].Sources = append(added[i].Sources, whole.group(given.GetExclude()))
					}
				}
			}
		}
		e.Projects[len(e.Projects)-1].Closed = planned.answer.GetRequires() != nil
	}
	// An evaluation given more to leave out is given what that leaves.
	for i := range e.Evaluations {
		evaluation := &e.Evaluations[i]
		more := p.excluded[evaluation.Label]
		whole := p.st.wholes[evaluation.Repository]
		given := pluginhost.WholeRepositoryOf(evaluation.Declared)
		if len(more) == 0 || whole == nil || given == nil || len(evaluation.Sources) == 0 {
			continue
		}
		evaluation.Sources[len(evaluation.Sources)-1] = whole.group(given.GetExclude(), more)
	}
	for i := range e.Projects {
		ref := e.Projects[i].Ref()
		e.Projects[i].Guessed = p.plans[ref] == nil && len(p.covering(ref, &e)) > 0
	}
	if err := resolve(&e); err != nil {
		return nil, err
	}
	return &e, nil
}

// plan asks Plan of each reached project whose evaluations have all run
// where what they left is not what its Plan was last asked with, and
// says whether it asked any.
func (p *planner) plan(ctx context.Context, fresh *Evaluation) (bool, error) {
	asked := false
	for _, ref := range p.st.order {
		if !p.reached[ref] || p.failed[ref] != "" {
			continue
		}
		covering := p.covering(ref, fresh)
		if len(covering) == 0 || slices.ContainsFunc(covering, func(c covers) bool { return p.due(c.evaluation) }) {
			continue
		}
		request, left, touched, err := p.request(ref, covering)
		if err != nil {
			if p.listing && errors.As(err, new(*failedEvaluation)) {
				p.failed[ref] = err.Error()
				continue
			}
			return false, err
		}
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
		if err != nil {
			return false, err
		}
		if before := p.plans[ref]; before != nil && bytes.Equal(before.request, encoded) {
			continue
		}
		answer, err := p.ask(ctx, ref, request, left)
		if err != nil {
			return false, err
		}
		found := p.st.projects[ref]
		merged, err := pluginhost.CheckPlan(ref.Plugin, p.st.provides[ref.Plugin], found.project, answer)
		if err != nil {
			return false, err
		}
		if err := p.declaredFurther(ref, covering, answer); err != nil {
			return false, err
		}
		p.plans[ref] = &planAnswer{request: encoded, answer: answer, merged: merged, touched: touched}
		p.leaveOut(ref, covering, answer)
		asked = true
	}
	return asked, nil
}

// failedEvaluation is an evaluation that failed, or left what no Plan
// reads, where a project it covers was reached: the author's mistake,
// which fails the build.
type failedEvaluation struct{ *model.Mistake }

func (f *failedEvaluation) Unwrap() error { return f.Mistake }

// request is what Plan is asked of a project: the files the evaluations
// that cover it left for it, by their digests, what each holds, and the
// files they were seen to read.
func (p *planner) request(ref model.ProjectRef, covering []covers) (*pluginv1.PlanRequest, map[string][]byte, map[string]bool, error) {
	found := p.st.projects[ref]
	context := proto.CloneOf(found.context)
	if context == nil {
		context = &pluginv1.Context{}
	}
	context.Root, context.Temporary = p.out.Root, p.out.Temporary
	request := &pluginv1.PlanRequest{Context: context, Root: ref.Root}
	left := map[string][]byte{}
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
		switch {
		case file.SHA256 == "":
			return nil, nil, nil, failing("its evaluation %s left nothing for it", each.evaluation.Label)
		case len(file.Content) > EvaluatedAtMost:
			return nil, nil, nil, failing("its evaluation %s left %d bytes for it, more than the 64 MiB a plugin reads; nothing is cut", each.evaluation.Label, len(file.Content))
		}
		left[file.SHA256] = file.Content
		request.Evaluations = append(request.Evaluations, &pluginv1.EvaluationResult{
			Root: each.evaluation.ProjectRoot, Action: each.evaluation.Name(), Sha256: file.SHA256, Size: uint64(len(file.Content)),
		})
	}
	return request, left, touched, nil
}

// ask asks a project's plugin to plan it.
func (p *planner) ask(ctx context.Context, ref model.ProjectRef, request *pluginv1.PlanRequest, left map[string][]byte) (*pluginv1.PlanResponse, error) {
	plugin := pluginhost.Named(p.st.plugins, ref.Plugin)
	if plugin == nil {
		return nil, fmt.Errorf("plugin %s, which found %s, is not loaded", ref.Plugin, ref)
	}
	view := repositoryView{source: evaluatedSource{Source: p.src, left: left}, repository: ref.Repository}
	answer := &pluginv1.PlanResponse{}
	_, reads, err := p.answers.askObserved(ctx, plugin, view, "Plan", request, answer)
	switch {
	case errors.Is(err, pluginhost.ErrUnsupported):
		return nil, &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("plugin %s declares an evaluation of %s and serves no Plan: the project cannot be planned", ref.Plugin, ref)}
	case err != nil:
		return nil, mistaken(ref.Repository, err)
	}
	p.reads[ref] = reads
	return answer, nil
}

// declaredFurther holds the evaluations a Plan declares to what it may:
// of its project, covering only projects the evaluations that led to it
// cover; and none of the name of one that ran and declared otherwise,
// which would ask for itself. Each new one runs in the next round.
func (p *planner) declaredFurther(ref model.ProjectRef, covering []covers, answer *pluginv1.PlanResponse) error {
	led := map[string]bool{}
	for _, each := range covering {
		for _, cover := range each.evaluation.Declared.GetEvaluate().GetCovers() {
			led[cover.GetRoot()] = true
		}
	}
	for _, action := range answer.GetActions() {
		if action.GetEvaluate() == nil {
			continue
		}
		label := model.Label{Path: path.Join(ref.Repository, ref.Root), Plugin: ref.Plugin, Name: action.GetName()}
		for _, cover := range action.GetEvaluate().GetCovers() {
			if !led[cover.GetRoot()] {
				return &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("the Plan of %s declares %s, which covers %s: no evaluation that led to it covers %s", ref, label, cover.GetRoot(), cover.GetRoot())}
			}
		}
		declared := proto.CloneOf(action)
		declared.Observed = true
		if had := p.ran[label]; had != nil && !proto.Equal(had.declared, declared) {
			return &model.Mistake{Repository: ref.Repository, Message: fmt.Sprintf("the Plan of %s declares %s otherwise than it ran: an evaluation that asks for itself again would never end", ref, label)}
		}
		if !slices.Contains(p.further, label) {
			p.further = append(p.further, label)
		}
	}
	return nil
}

// leaveOut has each evaluation of a project given the whole repository
// run again without what the project's actions, as its Plan says, leave,
// where that holds a file version control does not track that it was
// given: a tracked file there stays source. What the Plan of a project
// another's evaluation covers says is no evaluation's own project's, and
// leaves nothing out of it.
func (p *planner) leaveOut(ref model.ProjectRef, covering []covers, answer *pluginv1.PlanResponse) {
	whole := p.st.wholes[ref.Repository]
	if whole == nil {
		return
	}
	for _, action := range answer.GetActions() {
		if action.GetEvaluate() != nil {
			continue
		}
		for _, output := range action.GetOutputs() {
			if strings.HasPrefix(output.GetPath(), "~/") {
				continue
			}
			place := path.Join(ref.Root, strings.TrimSuffix(output.GetPath(), "/"))
			for _, each := range covering {
				evaluation := each.evaluation
				if each.shard != "" || pluginhost.WholeRepositoryOf(evaluation.Declared) == nil || len(evaluation.Sources) == 0 || slices.Contains(p.excluded[evaluation.Label], place) {
					continue
				}
				if whole.holdsUntracked(place, evaluation.Sources[len(evaluation.Sources)-1]) {
					p.excluded[evaluation.Label] = append(p.excluded[evaluation.Label], place)
				}
			}
		}
	}
}

// reach follows what each reached project needs to the projects that
// provide it, and says whether it reached any it had not: what a project
// a Plan answered needs is what that Plan says, and what a project an
// evaluation covers needs is not known until it is planned. What no
// planned project provides is taken to be of a project not planned whose
// Analyze says it provides it; and where none does, of every project not
// planned of a plugin whose Plan may provide of its ecosystem; and only
// where there is none of either, from outside.
func (p *planner) reach() bool {
	more := false
	for again := true; again; {
		again = false
		for _, project := range p.st.analyzed.Projects {
			ref := project.Ref()
			if !p.reached[ref] || p.failed[ref] != "" {
				continue
			}
			requires, known := p.requires(ref, project)
			if !known {
				continue
			}
			for _, requirement := range requires {
				if requirement.Outside {
					continue
				}
				for _, provider := range p.providers(requirement.Coordinate) {
					if !p.reached[provider] {
						p.reached[provider], again, more = true, true, true
					}
				}
			}
		}
	}
	return more
}

// requires is what a project needs as it is known now, and whether it is.
func (p *planner) requires(ref model.ProjectRef, project graph.Project) ([]graph.Requirement, bool) {
	if planned := p.plans[ref]; planned != nil {
		if planned.answer.GetRequires() == nil {
			return project.Requires, true
		}
		out := make([]graph.Requirement, 0, len(planned.answer.GetRequires().GetRequirements()))
		for _, requirement := range planned.answer.GetRequires().GetRequirements() {
			out = append(out, graph.Requirement{Coordinate: wire.ReadCoordinate(requirement.GetCoordinate()), Outside: requirement.GetOutside()})
		}
		return out, true
	}
	return project.Requires, len(p.covering(ref, p.st.analyzed)) == 0
}

// providers are the projects that provide a coordinate as far as is
// known: one that provides it for certain; or else those whose Analyze
// guesses they do; or else those whose Plan may provide of its
// ecosystem, not yet planned.
func (p *planner) providers(coordinate model.Coordinate) []model.ProjectRef {
	var guessed, scanned []model.ProjectRef
	for _, project := range p.st.analyzed.Projects {
		ref := project.Ref()
		evaluated := len(p.covering(ref, p.st.analyzed)) > 0
		planned := p.plans[ref]
		if planned != nil && planned.answer.GetProvides() != nil {
			if slices.ContainsFunc(planned.answer.GetProvides().GetProvisions(), func(provision *pluginv1.Provision) bool {
				return wire.ReadCoordinate(provision.GetCoordinate()) == coordinate
			}) {
				return []model.ProjectRef{ref}
			}
			continue
		}
		says := slices.ContainsFunc(project.Provides, func(provide graph.Provide) bool { return provide.Coordinate == coordinate })
		switch {
		case says && (!evaluated || planned != nil):
			return []model.ProjectRef{ref}
		case !evaluated || planned != nil || p.failed[ref] != "":
		case says:
			guessed = append(guessed, ref)
		case slices.Contains(p.st.provides[ref.Plugin], coordinate.Ecosystem):
			scanned = append(scanned, ref)
		}
	}
	if len(guessed) > 0 {
		return guessed
	}
	return scanned
}

// finish makes out of what was planned: each project planned as its Plan
// says, held to what its evaluations were seen to read; a project whose
// evaluation failed, where a query listed it, with why, and what it
// might provide unresolved for that reason; and the whole assembled.
func (p *planner) finish(ctx context.Context) error {
	e, err := p.fresh()
	if err != nil {
		return err
	}
	if err := p.seen(e); err != nil {
		return err
	}
	if p.listing {
		p.unplanned(e)
	}
	labels := make(map[model.Label]bool, len(e.Actions)+len(e.Evaluations))
	if err := distinct(labels, e.Actions); err != nil {
		return err
	}
	if err := distinct(labels, e.Evaluations); err != nil {
		return err
	}
	if err := assemble(ctx, p.src, p.plugins, p.answers, p.st.assembly, labels, e); err != nil {
		return err
	}
	e.Root, e.Temporary, e.Asked, e.Again, e.planning = p.out.Root, p.out.Temporary, p.out.Asked, p.out.Again, p.out.planning
	*p.out = *e
	return nil
}

// seen holds what each Plan says its project needs of the workspace to
// what the evaluations that cover it were seen to read: a requirement of
// a project of the repository whose manifest none read is refused.
func (p *planner) seen(e *Evaluation) error {
	resolved, err := graph.Resolve(e.Projects)
	if err != nil {
		return err
	}
	for _, project := range e.Projects {
		planned := p.plans[project.Ref()]
		if planned == nil || planned.answer.GetRequires() == nil {
			continue
		}
		for _, requirement := range project.Requires {
			if requirement.Outside {
				continue
			}
			provider, held := resolved.ProvidedBy(requirement.Coordinate)
			if !held || provider.Repository != project.Repository || planned.touched[provider.Manifest] {
				continue
			}
			return &model.Mistake{Repository: project.Repository, File: requirement.File, Line: int(requirement.Line),
				Message: fmt.Sprintf("the Plan of %s says it requires %s, which %s provides, whose manifest %s no evaluation of it was seen to read", project.Ref(), requirement.Coordinate, provider.Path(), provider.Manifest)}
		}
	}
	return nil
}

// unplanned lists each project whose evaluation failed with why, with no
// requirement, and has what another project needs that it might provide
// said to be unresolved, for that reason.
func (p *planner) unplanned(e *Evaluation) {
	if len(p.failed) == 0 {
		return
	}
	e.Unplanned = map[string]string{}
	var failed []graph.Project
	for i := range e.Projects {
		project := &e.Projects[i]
		if why := p.failed[project.Ref()]; why != "" {
			project.Failure, project.Requires = why, nil
			e.Unplanned[project.Path()] = why
			failed = append(failed, *project)
		}
	}
	resolved, err := graph.Resolve(e.Projects)
	if err != nil {
		return
	}
	for i := range e.Projects {
		for j := range e.Projects[i].Requires {
			requirement := &e.Projects[i].Requires[j]
			if _, held := resolved.ProvidedBy(requirement.Coordinate); held || requirement.Outside {
				continue
			}
			for _, each := range failed {
				says := slices.ContainsFunc(each.Provides, func(provide graph.Provide) bool { return provide.Coordinate == requirement.Coordinate })
				if says || slices.Contains(p.st.provides[each.Plugin], requirement.Coordinate.Ecosystem) {
					requirement.Unresolved = fmt.Sprintf("%s might provide it, and its evaluation failed: %s", each.Path(), each.Failure)
					break
				}
			}
		}
	}
}

// evaluatedSource is a source with what evaluations left beside it: what
// a plugin reads while it answers Plan (pluginhost.Evaluations).
type evaluatedSource struct {
	Source
	left map[string][]byte
}

// Evaluation implements pluginhost.Evaluations.
func (s evaluatedSource) Evaluation(sha256 string) ([]byte, bool) {
	content, found := s.left[sha256]
	return content, found
}

// Evaluation implements pluginhost.Evaluations for a plugin's view of a
// repository, where its source holds what evaluations left.
func (v repositoryView) Evaluation(sha256 string) ([]byte, bool) {
	if left, ok := v.source.(pluginhost.Evaluations); ok {
		return left.Evaluation(sha256)
	}
	return nil, false
}

// gitFor is the .git an action given the whole repository is staged with,
// made of the repository's (dotgit, as the checkout holds it: a
// directory, or a file naming one, as a worktree's does), each file of it
// read by read and each directory listed by list (the files beneath it),
// at its absolute path, as source.GitOf lays it out; paths of what it
// answers are beneath ".git/".
func gitFor(dotgit string, read func(path string) ([]byte, bool), list func(directory string) []string) (map[string][]byte, error) {
	laid, err := source.GitOf(dotgit, read, list)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for at, content := range laid.Written {
		out[path.Join(".git", at)] = content
	}
	for at, directory := range laid.Copied {
		for _, file := range directory.Files {
			content, found := read(path.Join(directory.From, file))
			if !found {
				return nil, fmt.Errorf("%s was listed and cannot be read", path.Join(directory.From, file))
			}
			out[path.Join(".git", at, file)] = content
		}
	}
	return out, nil
}

// Planned evaluates a workspace as Evaluate does, every plugin told the
// one root and temporary directory of an action held to the grid's root
// (Context.root, Context.temporary), and plans each project with an
// evaluation that what it is pointed at reaches from what its
// evaluations left, run on the grid: no target is every project. What a
// run of a program and a release work on is planned as a build's is, so
// that a program, an action or a member a Plan declares is there, and
// nothing is taken of what Analyze guessed. An evaluation that fails, or
// a workspace with evaluations and no grid to run them on, fails it by
// name, as it fails a build. A workspace with no evaluation is
// Evaluate's, at no cost more.
func Planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, profile typev1.Profile, entities []record.Located, root, temporary string, grid Grid, targets []string) (Evaluation, error) {
	return plannedWhole(ctx, src, plugins, answers, profile, entities, root, temporary, grid, targets)
}

// plannedWhole is Planned, of whatever answers.
func plannedWhole(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root, temporary string, grid Grid, targets []string) (Evaluation, error) {
	out, err := evaluate(ctx, src, plugins, answers, profile, entities, root, temporary)
	if err != nil || len(out.Evaluations) == 0 {
		return out, err
	}
	if grid == nil {
		return out, errNoGrid
	}
	var universe []plan.Action
	evaluator := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		return grid(ctx, src, universe, evaluations)
	}
	_, err = plannedReads(ctx, src, plugins, answers, &out, targets, evaluator, &universe)
	return out, err
}
