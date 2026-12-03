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
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// EvaluatedAtMost is the most the evaluations that cover a project may
// leave for it in all, which its Plan is given whole in its request
// (EvaluationResult.content): more fails the build by name, and nothing
// is cut.
const EvaluatedAtMost = 16 << 20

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
// evaluation that failed or left more than EvaluatedAtMost, and a fifth
// round of evaluations, each fail the plan by name. A workspace with no
// evaluation is left as it is, at no cost. Where it is listing, for a
// query of the whole graph, a project whose evaluation failed is kept in
// out.Unplanned, by its path, with why, and the rest are answered. It
// says what each Plan read of the repository, by which what was planned
// is held to a later source.
func plannedReads(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, universe *[]plan.Action, listing bool) (map[model.ProjectRef][]pluginhost.Read, error) {
	if len(out.Evaluations) == 0 {
		return nil, nil
	}
	p := newPlanner(src, plugins, answers, out, evaluate, listing)
	p.universe = universe
	return p.reads, p.run(ctx)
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

	plans  map[model.ProjectRef]*planAnswer
	failed map[model.ProjectRef]string
	// ran is what each evaluation left, by label, with what it was given
	// when it ran.
	ran map[model.Label]*ran
	// furtherRan are the evaluations Plans declared that ran, as they
	// ran: each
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

// ran is an evaluation as it ran: what it was declared as and given, by
// one key, and what it left.
type ran struct {
	given string
	left  Evaluated
}

func newPlanner(src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, listing bool) *planner {
	return &planner{
		src: src, plugins: plugins, answers: answers, out: out, evaluate: evaluate, st: out.planning, listing: listing,
		plans: map[model.ProjectRef]*planAnswer{}, failed: map[model.ProjectRef]string{},
		ran: map[model.Label]*ran{}, reads: map[model.ProjectRef][]pluginhost.Read{},
		furtherRan: map[model.Label]plan.Action{},
	}
}

// covers is an evaluation that covers a project, and the file it leaves
// for it: its own (shard empty) or a shard of it.
type covers struct {
	evaluation plan.Action
	shard      string
}

// covering are the evaluations that cover a project, as of e, sorted by
// their labels: those its plugin declared of it, and those of other
// projects of its plugin that say they cover it, Analyze's, those Plans
// declare now and those Plans declared that ran.
func (p *planner) covering(ref model.ProjectRef, e *Evaluation) []covers {
	var out []covers
	candidates := e.Evaluations
	for label, had := range p.furtherRan {
		if !slices.ContainsFunc(e.Evaluations, func(a plan.Action) bool { return a.Label == label }) {
			candidates = append(slices.Clip(candidates), had)
		}
	}
	for _, evaluation := range candidates {
		if evaluation.Repository != ref.Repository || evaluation.Label.Plugin != ref.Plugin {
			continue
		}
		at := covers{evaluation: evaluation}
		if root := model.NewProjectRef(evaluation.Repository, evaluation.ProjectRoot, ref.Plugin).Root; root != ref.Root {
			if !slices.ContainsFunc(evaluation.Declared.GetEvaluate().GetCovers(), func(c *pluginv1.Coverage) bool { return c.GetRoot() == ref.Root }) {
				continue
			}
			at.shard = ref.Root
		}
		out = append(out, at)
	}
	slices.SortFunc(out, func(a, b covers) int {
		return strings.Compare(a.evaluation.Label.String(), b.evaluation.Label.String())
	})
	return out
}

// run plans every project an evaluation covers, round by round: each
// round runs the evaluations that have not run with what they are given
// now, and asks Plan of each project whose evaluations have all run
// where what they left is not what its Plan was asked with; until a
// round runs nothing and plans nothing anew. A fifth round that would
// run evaluations is refused by name.
func (p *planner) run(ctx context.Context) error {
	for round := 0; ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		fresh, err := p.fresh()
		if err != nil {
			return err
		}
		if err := handEvaluations(ctx, p.src, p.plugins, p.answers, p.st.assembly, fresh); err != nil {
			return err
		}
		var due []plan.Action
		for _, ref := range p.st.order {
			if p.failed[ref] != "" {
				continue
			}
			for _, each := range p.covering(ref, fresh) {
				if p.due(each.evaluation) && !slices.ContainsFunc(due, func(a plan.Action) bool { return a.Label == each.evaluation.Label }) {
					due = append(due, each.evaluation)
				}
			}
		}
		if len(due) > 0 {
			if round++; round > EvaluationRounds {
				return endless(due)
			}
			if p.universe != nil {
				*p.universe = fresh.Actions
			}
			left := p.evaluate(ctx, due)
			for _, evaluation := range due {
				p.ran[evaluation.Label] = &ran{given: givenKey(evaluation), left: left[evaluation.Label]}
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
			break
		}
	}
	return p.finish(ctx)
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
// is not planned provides and requires nothing: only its Plan says.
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
		// it as Analyze's actions are; an action that is no evaluation,
		// less what the Plan's actions leave too, which Analyze's did
		// not, so that a test never reads, from the checkout, what its
		// runner reports. An evaluation is given it as it was, so that
		// it is the evaluation it was; and a further evaluation the Plan
		// no longer declares is not run again.
		if whole := p.st.wholes[ref.Repository]; whole != nil {
			var left []string
			for _, action := range e.Actions[before:] {
				left = leftBy(left, action)
			}
			for _, added := range [][]plan.Action{e.Actions[before:], e.Evaluations[evaluations:]} {
				for i := range added {
					switch {
					case pluginhost.WholeRepositoryOf(added[i].Declared) == nil:
					case added[i].Declared.GetEvaluate() != nil:
						added[i].Sources = append(added[i].Sources, whole.group())
					default:
						added[i].Sources = append(added[i].Sources, whole.group(left...))
					}
				}
			}
		}
		e.Projects[len(e.Projects)-1].Closed = true
	}
	for i := range e.Projects {
		if ref := e.Projects[i].Ref(); p.plans[ref] == nil && len(p.covering(ref, &e)) > 0 {
			e.Projects[i].Provides, e.Projects[i].Requires = nil, nil
		}
	}
	if err := resolve(&e, func(ref plan.Reference) []string { return evaluatedAt(e.Evaluations, ref) }); err != nil {
		return nil, err
	}
	return &e, nil
}

// plan asks Plan of each project whose evaluations have all run
// where what they left is not what its Plan was last asked with, and
// says whether it asked any.
func (p *planner) plan(ctx context.Context, fresh *Evaluation) (bool, error) {
	asked := false
	for _, ref := range p.st.order {
		if p.failed[ref] != "" {
			continue
		}
		covering := p.covering(ref, fresh)
		if len(covering) == 0 || slices.ContainsFunc(covering, func(c covers) bool { return p.due(c.evaluation) }) {
			continue
		}
		request, touched, err := p.request(ref, covering)
		if err != nil {
			if p.listing && errors.As(err, new(*failedEvaluation)) {
				p.failed[ref] = err.Error()
				continue
			}
			return false, err
		}
		// What was asked is kept by its digests, not its files: a
		// project's evaluations may leave it 16 MiB.
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(keyOf(request))
		if err != nil {
			return false, err
		}
		if before := p.plans[ref]; before != nil && bytes.Equal(before.request, encoded) {
			continue
		}
		answer, err := p.ask(ctx, ref, request)
		if err != nil {
			return false, err
		}
		found := p.st.projects[ref]
		merged, err := pluginhost.CheckPlan(ref.Plugin, found.project, answer)
		if err != nil {
			return false, err
		}
		if err := p.declaredFurther(ref, covering, answer); err != nil {
			return false, err
		}
		p.plans[ref] = &planAnswer{request: encoded, answer: answer, merged: merged, touched: touched}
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
// EvaluatedAtMost of them in all; and the files they were seen to read.
func (p *planner) request(ref model.ProjectRef, covering []covers) (*pluginv1.PlanRequest, map[string]bool, error) {
	found := p.st.projects[ref]
	context := proto.CloneOf(found.context)
	if context == nil {
		context = &pluginv1.Context{}
	}
	context.Root = p.out.Root
	request := &pluginv1.PlanRequest{Context: context, Root: ref.Root}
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
			return nil, nil, fmt.Errorf("the project at %s cannot be planned: its evaluation %s could not be run on the grid: %w", at, each.evaluation.Label, had.Failed)
		}
		if had.Failed != nil {
			return nil, nil, failing("its evaluation %s failed: %v", each.evaluation.Label, had.Failed)
		}
		for _, file := range had.Touched {
			touched[file] = true
		}
		file := had
		if each.shard != "" {
			file = had.Shards[each.shard]
		}
		if file.SHA256 == "" {
			return nil, nil, failing("its evaluation %s left nothing for it", each.evaluation.Label)
		}
		left += len(file.Content)
		request.Evaluations = append(request.Evaluations, &pluginv1.EvaluationResult{
			Root: each.evaluation.ProjectRoot, Action: each.evaluation.Name(), Sha256: file.SHA256, Size: uint64(len(file.Content)), Content: file.Content,
		})
	}
	if left > EvaluatedAtMost {
		return nil, nil, failing("its evaluations left %d bytes for it, more than the %d (16 MiB) its Plan is given; nothing is cut", left, EvaluatedAtMost)
	}
	return request, touched, nil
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
		keyed.Evaluations = append(keyed.Evaluations, &pluginv1.EvaluationResult{Root: each.GetRoot(), Action: each.GetAction(), Sha256: each.GetSha256(), Size: each.GetSize()})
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

// ask asks a project's plugin to plan it.
func (p *planner) ask(ctx context.Context, ref model.ProjectRef, request *pluginv1.PlanRequest) (*pluginv1.PlanResponse, error) {
	plugin := pluginhost.Named(p.st.plugins, ref.Plugin)
	if plugin == nil {
		return nil, fmt.Errorf("plugin %s, which found %s, is not loaded", ref.Plugin, ref)
	}
	view := repositoryView{source: p.src, repository: ref.Repository}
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
	e.Root, e.Asked, e.Again, e.planning = p.out.Root, p.out.Asked, p.out.Again, p.out.planning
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
		if planned == nil {
			continue
		}
		for _, requirement := range project.Requires {
			if requirement.Outside {
				continue
			}
			provider, held := resolved.ProvidedBy(project.Repository, requirement.Coordinate)
			if !held || provider.Repository != project.Repository || planned.touched[provider.Manifest] {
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
	e.Unplanned = map[string]string{}
	for i := range e.Projects {
		project := &e.Projects[i]
		if why := p.failed[project.Ref()]; why != "" {
			project.Failure, project.Provides, project.Requires = why, nil, nil
			e.Unplanned[project.Path()] = why
		}
	}
}

// Planned evaluates a workspace as Evaluate does, every plugin told the
// one root every action of the grid runs at (Context.root), and plans each project with an
// evaluation from what its evaluations left, run on the grid. What a run
// of a program and a release work on is planned as a build's is, so that
// a program, an action or a member a Plan declares is there. An
// evaluation that fails, or a workspace with evaluations and no grid to
// run them on, fails it by name, as it fails a build. A workspace with
// no evaluation is Evaluate's, at no cost more.
func Planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, profile typev1.Profile, entities []record.Located, root string, grid Grid) (Evaluation, error) {
	return plannedWhole(ctx, src, plugins, answers, profile, entities, root, grid)
}

// plannedWhole is Planned, of whatever answers.
func plannedWhole(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root string, grid Grid) (Evaluation, error) {
	out, err := evaluate(ctx, src, plugins, answers, profile, entities, root)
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
	_, err = plannedReads(ctx, src, plugins, answers, &out, evaluator, &universe, false)
	return out, err
}
