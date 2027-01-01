package evaluate

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"google.golang.org/protobuf/proto"
)

// Grid runs the selected actions in dependency order and reports the
// results of the requested evaluations by label.
type Grid func(ctx context.Context, src Source, selected, evaluations []plan.Action) map[model.Label]Evaluated

// One validation can supply another retained plan or the first round of
// replanning on the same snapshot. Even identical roots can be given
// different producer outputs.
type checkedBatch struct {
	roots, selected []plan.Action
	left            map[model.Label]Evaluated
}

func (b *checkedBatch) take(selected, roots []plan.Action) map[model.Label]Evaluated {
	if b == nil || b.left == nil {
		return nil
	}
	prior := *b
	*b = checkedBatch{}
	if len(prior.left) != len(roots) || !slices.EqualFunc(prior.roots, roots, sameGridAction) ||
		!slices.EqualFunc(prior.selected, selected, sameGridAction) {
		return nil
	}
	for _, root := range roots {
		v := prior.left[root.Label]
		if v.Failed != nil || v.Unrun || v.SHA256 == "" || len(v.Blocked) != 0 {
			return nil
		}
	}
	return prior.left
}

func sameGridAction(a, b plan.Action) bool {
	if a.Fresh || a.Declared.GetFetch().GetFresh() || a.Beside != nil || a.InPlace() || a.IsTest() || !a.Built() {
		return false
	}
	// Compare messages by content. Their internal wire caches can differ.
	if !proto.Equal(a.Declared, b.Declared) || !proto.Equal(a.Context, b.Context) {
		return false
	}
	a.Declared, b.Declared, a.Context, b.Context = nil, nil, nil, nil
	return reflect.DeepEqual(a, b)
}

// Select once so retention records exactly the prerequisites sent for
// execution. Whole and incremental planning report an invalid selection
// against each unrun root. Initial retained planning also needs the error.
func (g Grid) run(ctx context.Context, src Source, actions, roots []plan.Action, checked *checkedBatch) ([]plan.Action, map[model.Label]Evaluated, error) {
	selected, err := plan.With(actions, roots)
	if err != nil {
		left := make(map[model.Label]Evaluated, len(roots))
		for _, root := range roots {
			left[root.Label] = Evaluated{Failed: err, Unrun: true}
		}
		return nil, left, err
	}
	if ctx.Err() == nil {
		if left := checked.take(selected, roots); left != nil {
			return selected, left, nil
		}
	}
	return selected, g(ctx, src, selected, roots), nil
}

// errNoGrid is a workspace whose projects have evaluations, asked of an
// engine that runs nothing on a grid.
var errNoGrid = errors.New("the workspace's projects ask their own tools what they are made of, and nothing here runs those evaluations on a grid")

// keptPlanning is what was planned of a kept evaluation for a request:
// the plan, and what holds it: each evaluation that ran, as it
// was given, with the digests of what it left, and each Plan as it was
// asked.
// It is used again while the evaluation is kept and each evaluation, run
// again, succeeds and leaves the same; what
// is selected of it is kept for the request it was selected for.
type keptPlanning struct {
	// Only plans with conditional evaluations depend on the request.
	conditional   bool
	kind          projectionKind
	filtered      bool
	targets, only []string
	// selected says what was planned was selected of for targets and
	// only, and selectedFor that it was for a build, held to what
	// reaches a project that could not be planned.
	selected, selectedFor bool
	result                retainedResult
	asked                 []plan.Action
	ran                   []plan.Action
	needed                []plan.Action
	inputs                *plan.RootInputs
	projections           plan.ProjectionChecks
	failed                bool
	plans                 *planGraph
	// rested are the answers it was planned with: what is kept rests on
	// them as it does on the evaluation's own (keepWhatIsRestedOn).
	rested []*answer
	// generated are the regions generated in what was planned, which a
	// Plan is listed without (listedView).
	generated []plan.GeneratedSource
	// retried says an evaluation ran again without a producer that
	// failed (withoutFailedProducers): what was planned then is not
	// held, so that a producer that passes again is given once more.
	retried bool
	// held is what the source held once each evaluation that ran had
	// run and passed (Unchanging.Holding): a source that holds the same
	// gives every evaluation what it gave it then, so none is run again
	// for it; nil, each is run again as it was given.
	held any
}

func (k *keptPlanning) remember(label model.Label, result Evaluated) {
	if result.Projections == nil {
		delete(k.projections, label)
		return
	}
	if k.projections == nil {
		k.projections = make(plan.ProjectionChecks)
	}
	k.projections[label] = result.Projections
}

// hold keeps what the source holds now as what the evaluations were
// given, where each passed and the source can say (held).
func (k *keptPlanning) hold(src Source) {
	k.held = nil
	if unchanging, can := src.(Unchanging); can && !k.retried && !k.failed {
		k.held = unchanging.Holding()
	}
}

// planEvaluations plans the requested projects of a kept evaluation with an
// evaluation, for a request (planner.planned): for a build, failing where
// an evaluation fails, and for a query of the whole graph, listing it.
// It gives what was kept where that still holds: for the same request
// as it was, and for another selected of it again.
// The plugins it asks are counted in work, as evaluating's are. It calls
// selecting once what is planned is known, before selecting of it what
// the request asked for.
func (p *retainedEngine) planEvaluations(ctx context.Context, src Source, result retainedResult, targets, only []string, mode planningMode, work *Work, selecting func()) (retainedResult, []plan.Action, bool, error) {
	build, selects := mode.build, mode.selects
	if p.grid == nil {
		if build || mode.program {
			return retainedResult{}, nil, false, errNoGrid
		}
		// A query asked where nothing runs evaluations lists what Analyze
		// found.
		return result, nil, false, nil
	}
	var universe []plan.Action
	var checked checkedBatch
	// Prefer the complete plan so changing targets preserves the definitions
	// shared by the last selection. If validating it would run unrelated
	// evaluations, an exact partial plan can still answer the request.
	for _, slot := range [...]pluginRoot{wholeRoot, targetRoot} {
		kept := p.reached[slot]
		if kept == nil || !kept.matches(mode, targets, only) {
			continue
		}
		var narrow []string
		if slot == targetRoot {
			if !mode.targeted || !slices.Equal(kept.targets, targets) {
				continue
			}
		} else if mode.targeted {
			narrow = targets
		}
		if held, err := p.holds(ctx, src, kept, narrow, work, &checked); err != nil {
			return retainedResult{}, nil, false, err
		} else if held {
			selecting()
			if !build || kept.selected && slices.Equal(kept.targets, targets) && slices.Equal(kept.only, only) {
				if err := reachesNone(kept, selects); err != nil {
					return retainedResult{}, nil, false, err
				}
				return kept.result, kept.asked, true, nil
			}
			// What was planned is every project's, whatever a request
			// asks for: another request selects of it again, and asks
			// nothing of a plugin or a grid. One that fails leaves it.
			if err := p.selected(kept, targets, only, selects); err != nil {
				return retainedResult{}, nil, false, err
			}
			return kept.result, kept.asked, false, nil
		}
	}
	// What was kept stays until a plan replaces it: a request that fails,
	// as one for a target that names nothing or whose caller gave up,
	// leaves it for the next, which holds it to the source as any does.
	e := result.evaluation.copied()
	e.Root = p.root
	traced := &keptPlanning{}
	outputs := evaluationOutputs{}
	var closureErr error
	tracing := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		if closureErr != nil {
			return nil
		}
		closure, left, err := p.grid.run(ctx, src, universe, evaluations, &checked)
		if err != nil {
			closureErr = err
			return nil
		}
		// What they needed of the rest, each once.
		known := make(map[model.Label]bool, len(evaluations)+len(traced.needed))
		for _, each := range slices.Concat(evaluations, traced.needed) {
			known[each.Label] = true
		}
		for _, need := range closure {
			if !known[need.Label] {
				known[need.Label] = true
				traced.needed = append(traced.needed, need)
			}
		}
		for _, evaluation := range evaluations {
			if _, again := outputs[evaluation.Label]; again {
				traced.retried = true
			}
			traced.ran = append(traced.ran, evaluation)
			traced.remember(evaluation.Label, left[evaluation.Label])
			value := digestsOf(left[evaluation.Label])
			traced.failed = traced.failed || len(value) == 0
			outputs[evaluation.Label] = value
		}
		return left
	}
	// Observing a source no Plan is asked of, every answer is one the
	// plan rests on and is not held to its source by (retainedAsking).
	answers := &retainedAsking{Answers: p.answers, observed: &trackedSource{}}
	planner := newPlanner(src, p.plugins, answers, &e, tracing)
	planner.universe = &universe
	planner.mode, planner.targets, planner.only = mode, targets, only
	if mode.targeted {
		planner.demand = requestedProjects(&e, targets)
	}
	reads, err := planner.planned(ctx)
	if closureErr != nil {
		return retainedResult{}, nil, false, closureErr
	}

	measured := answers.measured()
	work.Asked += measured.Asked
	work.Again += measured.Again
	if err != nil {
		return retainedResult{}, nil, false, err
	}
	if planner.active != nil {
		traced.conditional, traced.kind, traced.filtered = true, mode.kind, mode.filter != nil
		if !build {
			traced.targets, traced.only = slices.Clone(targets), slices.Clone(only)
		}
	}
	traced.rested, traced.generated = answers.rested, plan.CloneGenerated(e.Generated)
	for _, call := range reads {
		index, ok := answers.planSlots[call.request]
		if !ok {
			return retainedResult{}, nil, false, errors.New("missing retained answer for Plan request")
		}
		call.slot = index
	}
	traced.hold(src)
	// The new plan was just computed against this evaluation's snapshot.
	// Its holding also covers inputs first read during staging. Without
	// those reads, an edit there would invalidate every analysis observation.
	if traced.held != nil {
		p.trace.held = traced.held
	}
	keptResult := retainedResult{evaluation: e}
	for _, a := range e.Actions {
		if a.IsPublish() {
			keptResult.publishes = append(keptResult.publishes, a)
		}
	}
	selecting()
	traced.result = keptResult
	if build {
		if err := p.selected(traced, targets, only, selects); err != nil {
			return retainedResult{}, nil, false, err
		}
	}
	// Planning can expand a targeted request to the whole workspace.
	slot := wholeRoot
	if planner.demand != nil {
		slot = targetRoot
	}
	traced.plans, err = p.trace.session.plan(ctx, slot, reads, outputs)
	if err != nil {
		return retainedResult{}, nil, false, err
	}
	p.reached[slot] = traced
	return traced.result, traced.asked, false, nil
}

// selected selects of what was planned what a request asks for, and
// keeps it as what was selected for that request. Where the request is
// a build's (selects), what it points at and what that needs are
// refused where they reach a project that could not be planned
// (ReachesUnplanned, NeedsUnplanned); what was planned is kept all the
// same, for the next request.
func (p *retainedEngine) selected(kept *keptPlanning, targets, only []string, selects bool) error {
	e := kept.result.evaluation
	if selects {
		if err := e.ReachesUnplanned(targets); err != nil {
			return err
		}
	}
	actions, asked, err := kept.result.choose(targets, only)
	if err != nil {
		return err
	}
	if selects {
		if err := e.NeedsUnplanned(actions); err != nil {
			return err
		}
	}
	p.plans++
	kept.selected, kept.selectedFor = true, selects
	kept.targets, kept.only = slices.Clone(targets), slices.Clone(only)
	kept.result.selection = kept.result.checked.Selection()
	kept.result.actions, kept.asked = actions, asked
	return nil
}

// reachesNone holds what was selected for one request to a build's
// (selects) refusal of what reaches a project that could not be
// planned, where what selected it was no build.
func reachesNone(kept *keptPlanning, selects bool) error {
	if !selects || kept.selectedFor {
		return nil
	}
	e := kept.result.evaluation
	if err := e.ReachesUnplanned(kept.targets); err != nil {
		return err
	}
	return e.NeedsUnplanned(kept.result.actions)
}

// holds says whether what was planned still holds: each evaluation that
// ran, run again as it was given, leaves the same, none fails, and each
// Plan read what it read, or, asked again as it was, answers what it
// answered, as a project's Analyze holds an evaluation
// (retainedTrace.same): what it reads then is what holds the plan. The
// Plans it asks are counted in work. Where the source holds what it held
// once every evaluation had run and passed (held), each is given what it
// was given then, and leaves what it left then: none is run, nor made
// ready to be, again.
func (p *retainedEngine) holds(ctx context.Context, src Source, k *keptPlanning, narrow []string, work *Work, checked *checkedBatch) (bool, error) {
	if k.retried || k.failed {
		return false, nil
	}
	changes := k.affected(ctx, src)
	var outputs evaluationOutputs
	again := changes.again
	var left map[model.Label]Evaluated
	if len(again) > 0 {
		// A complete plan is useful for narrower requests only while
		// validating it would not schedule unrelated evaluations.
		if demand := requestedProjects(&p.result.evaluation, narrow); demand != nil {
			for _, a := range again {
				if !demand[model.NewProjectRef(a.Repository, a.ProjectRoot, a.Label.Plugin)] {
					return false, nil
				}
			}
		}
		var selected []plan.Action
		selected, left, _ = p.grid.run(ctx, src, k.needed, again, checked)
		*checked = checkedBatch{again, selected, left}
		if err := snapshotError(again, left); err != nil {
			return false, err
		}
		outputs = make(evaluationOutputs, len(again))
		for _, evaluation := range again {
			outputs[evaluation.Label] = digestsOf(left[evaluation.Label])
		}
	}
	view := listedView{Source: pluginInputs(src), generated: k.generated}
	var used map[*askedPlan]*answer
	scopes := replayScopes{}
	defer closeScopes(scopes)
	same, err := k.plans.validate(ctx, view, changes.files, changes.full, outputs, func(ref model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error) {
		asked := k.plans.calls[ref]
		plugin := pluginhost.Named(p.plugins, ref.Plugin)
		if plugin == nil {
			return nil, nil, errReplyChanged
		}
		after := new(pluginv1.PlanResponse)
		replay := scopes.view(ctx, view, ref.Repository, 0)
		replay.metadata = k.plans.graph.session.metadata
		again, _, value, err := p.answers.answerObserved(keyed(ctx, asked.request, asked.key), plugin, replay, "Plan", asked.request, after, k.rested[asked.slot])
		if err != nil {
			return nil, nil, errReplyChanged
		}
		if again {
			work.Again++
		} else {
			work.Asked++
		}
		if used == nil {
			used = make(map[*askedPlan]*answer)
		}
		used[asked] = value
		return after, value.reads, nil
	})
	if !same || err != nil {
		return false, err
	}
	// Publish the replacements only once every affected call has passed.
	for _, evaluation := range again {
		k.remember(evaluation.Label, left[evaluation.Label])
	}
	for call, value := range used {
		k.rested[call.slot] = value
		call.reads = value.reads
	}
	if changes.full || len(changes.files) > 0 || len(used) > 0 {
		k.hold(src)
	}
	return true, nil
}

// digestsOf is what an evaluation left, by digest: its own file's, each
// project's it covers and each its tool left beneath its directory, in
// order, and the evidence for local requirements. A failure has none.
func digestsOf(left Evaluated) []string {
	if left.Failed != nil || left.SHA256 == "" {
		return nil
	}
	out := []string{left.SHA256}
	shards := make([]string, 0, len(left.Shards))
	for root := range left.Shards {
		shards = append(shards, root)
	}
	slices.Sort(shards)
	for _, root := range shards {
		out = append(out, root+"\x00"+left.Shards[root].SHA256)
	}
	// And each file its tool left beneath its directory, by its path.
	for _, file := range left.Files {
		out = append(out, "\x01"+file.Path+"\x00"+file.SHA256)
	}
	touched := slices.Clone(left.Touched)
	slices.Sort(touched)
	for _, file := range slices.Compact(touched) {
		out = append(out, "\x02"+file)
	}
	return out
}
