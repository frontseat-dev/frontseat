package evaluate

import (
	"context"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"slices"
	"sync"
)

// retainedEngine keeps one evaluation of a workspace, and the plan last
// asked of it, between requests. The evaluator owns every check of what a
// repository says; the engine adds admission, one request at a time, reuse
// for as long as what the evaluation read is the same, and what is kept
// after a request that failed. Each request is given its own copy of what
// it asked for; what is kept is never handed out.
type retainedEngine struct {
	plugins   []*pluginhost.Plugin
	answers   *Answers
	retention RetentionLimits
	once      sync.Once
	gate      chan struct{}
	versions  plan.Versions

	// The evaluation that is kept, what it was asked with, and what it
	// read, by which it is held to a later source.
	valid    bool
	profile  typev1.Profile
	supplied []record.Located
	result   retainedResult
	trace    *retainedTrace

	// The plan last made of that evaluation, and what it was asked with.
	planValid bool
	targets   []string
	only      []string
	asked     []plan.Action

	// What the engine counts of its own work: evaluations run, plans
	// made, plugin questions asked again to hold an evaluation to its
	// source, and times a limit was passed, or everything kept let go of
	// where a limit is zero. Nothing is decided by them; Session.Stats and
	// the engine's tests read them.
	evaluations, plans, reasked, evictions int

	// grid runs a workspace's evaluations, for a source, and root is the
	// one root every action of the grid runs at (Context.root); nil, a
	// workspace whose projects have evaluations is planned of nothing.
	grid           Grid
	root, platform string
	// Keep one complete plan and one target-specific plan for this analysis.
	reached [2]*keptPlanning
}

// operationSelected admits one request, and gives it its own copy of the
// projection it asked for (kind), of the evaluation of src. Only the
// projections named here see what is kept.
func (p *retainedEngine) operationSelected(ctx context.Context, src Source, profile typev1.Profile, targets, only []string, kind projectionKind, supplied []record.Located) (projectionResult, error) {
	return p.operationFiltered(ctx, src, profile, targets, only, kind, supplied, nil)
}

func (p *retainedEngine) operationFiltered(ctx context.Context, src Source, profile typev1.Profile, targets, only []string, kind projectionKind, supplied []record.Located, filter selectionFilter) (projectionResult, error) {
	release, err := p.admit(ctx)
	if err != nil {
		return projectionResult{}, err
	}
	defer release()
	version := p.versions.Next()
	ctx = version.Bind(ctx)
	var selectionErr error
	var own func(retainedResult, []plan.Action, *projectionResult)
	switch kind {
	case projectDiagnosis:
		own = func(kept retainedResult, _ []plan.Action, out *projectionResult) {
			out.pointedAt = kept.evaluation.PointsAtUnplanned
		}
	case projectProjects:
		own = func(kept retainedResult, _ []plan.Action, out *projectionResult) {
			out.projects = kept.evaluation.ProjectList()
		}
	case projectProgram:
		own = func(kept retainedResult, _ []plan.Action, out *projectionResult) {
			_, span := telemetry.Start(ctx, "plan")
			out.plan, selectionErr = kept.evaluation.program(targets[0])
			telemetry.End(span, selectionErr)
		}
	case projectFacts, projectPlanned:
		own = func(kept retainedResult, _ []plan.Action, out *projectionResult) {
			out.facts = kept.evaluation.Clone()
			// Graph callers receive semantic facts, never stale per-run counters.
			out.facts.Asked, out.facts.Again = 0, 0
		}
	case projectPlan, projectGenerating, projectUntested:
		own = func(kept retainedResult, asked []plan.Action, out *projectionResult) {
			out.selection = kept.selection
			if kind == projectUntested {
				out.cloneUntested, out.roots, selectionErr = kept.selection.PrepareUntested(kept.actions, asked)
				out.plan.Entities = slices.Clone(kept.evaluation.Entities)
			} else {
				out.plan = ownSelection(kept.actions, asked, kept.evaluation.Entities)
			}
			out.publishes = plan.CloneActions(kept.publishes)
			out.found = plan.CloneFound(kept.evaluation.Found)
			// What is kept of an evaluation is never changed once it is
			// made: the request holds the one it was planned of.
			out.unplanned = kept.evaluation.NeedsUnplanned
			out.pointedAt = kept.evaluation.PointsAtUnplanned
			actions := kept.evaluation.Actions
			out.verify = func(selected []plan.Action) ([]plan.Action, error) {
				verified, err := plan.Verifying(actions, selected)
				if err != nil {
					return nil, err
				}
				if len(verified) == len(selected) {
					return selected, nil
				}
				return plan.CloneActions(verified), nil
			}
		}
	default:
		return projectionResult{}, fmt.Errorf("evaluate: projection %d is not one the engine makes", kind)
	}
	selects := kind == projectPlan || kind == projectUntested
	mode := planningMode{
		kind: kind, filter: filter,
		build:    selects || kind == projectPlanned || kind == projectGenerating,
		program:  kind == projectProgram,
		selects:  selects,
		targeted: selects && len(targets) > 0 && len(only) == 0,
	}
	out, err := p.projected(ctx, src, profile, targets, only, supplied, mode, own)
	out.version = version
	if err == nil && selectionErr != nil {
		return projectionResult{work: out.work}, selectionErr
	}
	return out, err
}

type planningMode struct {
	build, selects, targeted, program bool
	kind                              projectionKind
	filter                            selectionFilter
}

// projected is one admitted request: it holds what is kept to src, or
// evaluates again, plans where the request is for a plan (planned), and
// has own take the request's copy of what is then kept. The caller holds
// the engine's gate.
func (p *retainedEngine) projected(ctx context.Context, src Source, profile typev1.Profile, targets, only []string, supplied []record.Located, mode planningMode, own func(kept retainedResult, asked []plan.Action, out *projectionResult)) (out projectionResult, err error) {
	// What is kept is changed only by what succeeded, below: a request
	// that fails takes nothing with it. An evaluation that failed leaves
	// the one before, which the next request holds to its source again; a
	// plan that failed, or a caller that gave up, leaves the evaluation.
	planned, selects := mode.build, mode.selects
	defer p.enforceRetention()
	// Standalone queries own their validation. A daemon build already owns
	// one that execution continues to use after this projection returns.
	if snapshot, ok := src.(*source.Snapshot); ok && p.valid {
		var finish func()
		ctx, finish = snapshot.WithValidation(ctx)
		defer finish()
	}
	parent := ctx
	ctx, span := telemetry.Start(ctx, "evaluate")
	ended := false
	endEvaluation := func(failure error) {
		if ended {
			return
		}
		ended = true
		span.SetAttributes(attribute.Int("asked", out.work.Asked), attribute.Int("again", out.work.Again), attribute.Bool("retained", out.work.Retained))
		if reads, ok := src.(Counting); ok {
			span.SetAttributes(attribute.Int("read", reads.Hashed()))
		}
		telemetry.End(span, failure)
	}
	defer func() { endEvaluation(err) }()
	var planning trace.Span
	defer func() {
		if planning != nil {
			planning.SetAttributes(attribute.Bool("retained", out.work.PlanRetained))
			telemetry.End(planning, err)
		}
	}()
	same := false
	if p.valid && p.profile == profile && slices.Equal(p.supplied, supplied) {
		same, err = p.trace.same(ctx, src, p.answers, &p.reasked, &out.work)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			// The ordinary evaluator owns diagnostic order and context.
			same = false
		}
	}
	out.work.Retained = same
	if same {
		p.stillAsked()
	}
	result := p.result
	if !same {
		observed := &trackedSource{Source: src, recorders: map[string]*pluginhost.Recorder{}}
		queries := &retainedAsking{Answers: p.answers, observed: observed}
		result = retainedResult{}
		p.evaluations++
		metadata := &metadataPhase{src: src, grid: p.grid}
		if p.trace != nil {
			metadata.previous = p.trace.session.metadata
		}
		result.evaluation, err = evaluateWithMetadata(ctx, observed, p.plugins, queries, profile, slices.Clone(supplied), p.root, p.platform, metadata)
		measured := queries.measured()
		out.work.Asked += measured.Asked
		out.work.Again += measured.Again
		if err != nil {
			return out, err
		}
		for _, a := range result.evaluation.Actions {
			if a.IsPublish() {
				result.publishes = append(result.publishes, a)
			}
		}
		// Whole, and of this source: kept from here, whatever becomes of
		// the plan asked of it. No plan of the evaluation before is its.
		next := &retainedTrace{session: pluginSession{metadata: metadata.current}, structural: observed.reads(), queries: queries.queries, rested: queries.rested, repositories: queries.repositories}
		next.hold(src)
		p.trace = next
		p.valid, p.profile, p.supplied, p.result = true, profile, slices.Clone(supplied), result
		p.planValid, p.asked, p.targets, p.only = false, nil, nil, nil
		p.reached = [2]*keptPlanning{}
	}
	// A targeted build plans its projects and dependencies. A whole
	// workspace query or build plans every project.
	// Its evaluations, and the Plan asked of what they left, are of
	// evaluating it, and what they read is counted so; what is then
	// selected of what was planned is planning.
	// What reaches a project that could not be planned, or a repository
	// a generator of which is refused, is refused with why.
	unplanned := len(result.evaluation.missingParents) > 0 || len(result.evaluation.Unplanned) > 0 || len(result.evaluation.refusedGenerators) > 0
	if selects && unplanned {
		if err := result.evaluation.ReachesUnplanned(targets); err != nil {
			return out, err
		}
	}
	selecting := func() {
		if planned || mode.program {
			endEvaluation(nil)
		}
		if planned {
			_, planning = telemetry.Start(parent, "plan")
		}
	}
	if len(result.evaluation.Evaluations) > 0 {
		var kept retainedResult
		var asked []plan.Action
		kept, asked, out.work.PlanRetained, err = p.planEvaluations(ctx, src, result, targets, only, mode, &out.work, selecting)
		if err != nil {
			return out, err
		}
		if err = ctx.Err(); err != nil {
			return out, err
		}
		own(kept, asked, &out)
		return out, ctx.Err()
	}
	// Nothing is planned anew, so what Analyze said is held to what the
	// workspace provides, as finish holds a Plan's.
	if err := provided(&result.evaluation); err != nil {
		return out, err
	}
	selecting()
	if planned {
		out.work.PlanRetained = p.planValid && slices.Equal(targets, p.targets) && slices.Equal(only, p.only)
	}
	asked := p.asked
	if planned && !out.work.PlanRetained {
		// Keep the last valid selection until its replacement has passed
		// both target resolution and dependency validation.
		result.actions, asked, err = result.choose(targets, only)
		if err != nil {
			return out, err
		}
	}
	if selects && unplanned {
		if err := result.evaluation.NeedsUnplanned(result.actions); err != nil {
			return out, err
		}
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if planned && !out.work.PlanRetained {
		p.plans++
		result.selection = result.checked.Selection()
		p.result, p.asked = result, asked
		p.planValid, p.targets, p.only = true, slices.Clone(targets), slices.Clone(only)
	}
	own(result, asked, &out)
	if err = ctx.Err(); err != nil {
		return projectionResult{work: out.work}, err
	}
	return out, nil
}

// A query borrows the cache's immutable wire answer. Protobuf objects supplied
// to normalization are never retained. Types reconstruct only a changed query.
type retainedQuery struct {
	plugin                    *pluginhost.Plugin
	repository, method        string
	request                   keptWire
	requestType, responseType protoreflect.MessageType
	value                     *answer
	guarded                   bool
	generated                 []plan.GeneratedSource
}

// retainedTrace is what an evaluation read, in order: what it read by itself,
// and each plugin question whose answer it was made from.
type retainedTrace struct {
	session    pluginSession
	held       any
	graph      *pluginGraph
	order      []int
	structural *trackedReads
	queries    []retainedQuery
	// rested are the other answers the evaluation was given.
	rested []*answer
	// repositories are those whose configuration the evaluation was told.
	repositories []string
}

// retainedAsking explicitly separates eligible query reads from structural reads.
// Unsupported views, reconciliation and producer analysis remain structural.
type retainedAsking struct {
	*Answers
	observed *trackedSource
	mu       sync.Mutex
	queries  []retainedQuery
	work     Work
	// rested are the answers given that the evaluation is not held to its
	// source by: it rests on them all the same.
	rested []*answer
	// Parallel Plan calls can share an answer. Index their slots by the
	// request each call owns and discard this index after planning.
	planSlots map[*pluginv1.PlanRequest]int
	// repositories are those whose configuration the evaluation was told.
	repositories []string
}

func (a *retainedAsking) ask(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, error) {
	again, _, err := a.askObserved(ctx, plugin, view, method, request, response)
	return again, err
}

func (a *retainedAsking) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	eligible := method == "Arrange" || method == "Analyze" && !plugin.Description.GetGeneratesSources()
	q := retainedQuery{plugin: plugin, repository: view.repository, method: method}
	queryView := view
	switch src := view.source.(type) {
	case *trackedSource:
		eligible = eligible && src == a.observed
		queryView.source = src.Source
	case generatedView:
		eligible = eligible && src.Source == a.observed
		q.guarded, q.generated = true, slices.Clone(src.generated)
		queryView.source = generatedView{Source: a.observed.Source, generated: src.generated}
	default:
		eligible = false
	}
	if !eligible {
		again, _, value, err := a.Answers.answerObserved(ctx, plugin, view, method, request, response, nil)
		if err != nil {
			return false, nil, err
		}
		a.count(again)
		a.rest(request, value)
		return again, value.reads, nil
	}
	again, wire, value, err := a.Answers.answerObserved(ctx, plugin, queryView, method, request, response, nil)
	if err != nil {
		return false, nil, err
	}
	q.request, q.value = keepWire(wire, request.ProtoReflect().Descriptor()), value
	q.requestType, q.responseType = request.ProtoReflect().Type(), response.ProtoReflect().Type()
	a.mu.Lock()
	a.queries = append(a.queries, q)
	if again {
		a.work.Again++
	} else {
		a.work.Asked++
	}
	a.mu.Unlock()
	return again, value.reads, nil
}

func (a *retainedAsking) count(again bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if again {
		a.work.Again++
	} else {
		a.work.Asked++
	}
}
func (a *retainedAsking) measured() Work {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.work
}
func (a *retainedAsking) askAlone(ctx context.Context, plugin *pluginhost.Plugin, method string, request, response proto.Message) (bool, error) {
	again, value, err := a.Answers.answerAlone(ctx, plugin, method, request, response, nil)
	if err == nil {
		a.count(again)
		a.rest(request, value)
	}
	return again, err
}

// said is Answers.said, and notes the repository whose configuration the
// evaluation was told.
func (a *retainedAsking) said(ctx context.Context, view repositoryView) (*config.Repository, pinned, error) {
	said, pinned, err := a.Answers.said(ctx, view)
	if err == nil {
		a.mu.Lock()
		a.repositories = append(a.repositories, view.repository)
		a.mu.Unlock()
	}
	return said, pinned, err
}

// rest notes an answer the evaluation was given: one it rests on, whether
// or not it is one the evaluation is held to its source by.
func (a *retainedAsking) rest(request proto.Message, value *answer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if plan, ok := request.(*pluginv1.PlanRequest); ok {
		if a.planSlots == nil {
			a.planSlots = make(map[*pluginv1.PlanRequest]int)
		}
		a.planSlots[plan] = len(a.rested)
	}
	a.rested = append(a.rested, value)
}

func (t *retainedTrace) hold(src Source) {
	t.held = nil
	if s, ok := src.(Unchanging); ok {
		t.held = s.Holding()
	}
}

func (q *retainedQuery) view(src Source) Source {
	if q.guarded {
		return generatedView{Source: src, generated: q.generated}
	}
	return src
}

func (t *retainedTrace) same(ctx context.Context, src Source, answers *Answers, reasked *int, work *Work) (bool, error) {
	if t.structural == nil || !slices.Equal(t.structural.repositories, src.Repositories()) {
		return false, ctx.Err()
	}
	var files plan.Changes
	localized := false
	if s, ok := src.(plan.InputSource); ok && t.held != nil {
		files, localized = s.InputChanges(ctx, t.held)
	}
	if t.graph == nil {
		t.order = t.checkOrder(src)
		calls := make([]pluginCall, len(t.order), len(t.order)+len(t.structural.repositories))
		for i, index := range t.order {
			q := &t.queries[index]
			calls[i] = pluginCall{repository: q.repository, reads: q.value.reads}
			// Generated regions can change a glob or forbid a named read.
			// Scope zero is the unfiltered repository.
			if q.guarded && len(q.generated) > 0 {
				calls[i].scope = index + 1
			}
		}
		t.graph = t.session.record(analysisRoot, calls, t.structural)
	}
	src = pluginInputs(src)
	view := func(scope int) Source {
		if scope == 0 {
			return src
		}
		return t.queries[scope-1].view(src)
	}
	var updates map[int]*answer
	scopes := replayScopes{}
	defer closeScopes(scopes)
	same, err := t.graph.validate(ctx, files, !localized, nil, view, func(i int) ([]pluginhost.Read, error) {
		index := t.order[i]
		q := &t.queries[index]
		request, before := q.requestType.New().Interface(), q.responseType.New().Interface()
		if err := proto.Unmarshal(q.request.bytes(), request); err != nil {
			return nil, err
		}
		if err := proto.Unmarshal(q.value.response.bytes(), before); err != nil {
			return nil, err
		}
		after := q.responseType.New().Interface()
		*reasked++
		replay := scopes.view(ctx, q.view(src), q.repository, t.graph.calls[i].scope)
		replay.metadata = t.session.metadata
		again, _, value, err := answers.answerObserved(ctx, q.plugin, replay, q.method, request, after, q.value)
		if err != nil {
			return nil, errReplyChanged
		}
		if again {
			work.Again++
		} else {
			work.Asked++
		}
		if !proto.Equal(before, after) {
			return nil, errReplyChanged
		}
		if updates == nil {
			updates = make(map[int]*answer)
		}
		updates[index] = value
		return value.reads, nil
	})
	if !same || err != nil {
		return false, err
	}
	for index, value := range updates {
		t.queries[index].value = value
	}
	// A localized edit that changed no query observation leaves the
	// baseline valid. An unrelated file may still be settling, in which
	// case replacing the holding would discard it altogether.
	if !localized || len(updates) > 0 {
		t.hold(src)
	}
	return true, nil
}

// Metadata hints order the initial validation. Only contiguous Analyze
// groups may be reordered, never across Arrange.
func (t *retainedTrace) checkOrder(src Source) []int {
	hints, hinted := src.(Hinting)
	priority := make([]bool, len(t.queries))
	if hinted {
		for i, q := range t.queries {
			if q.method != "Analyze" {
				continue
			}
			for _, read := range q.value.reads {
				if read.Import == "read" && read.Found && hints.MayHaveChanged(q.repository, read.Argument) {
					priority[i] = true
					break
				}
			}
		}
	}
	order := make([]int, 0, len(t.queries))
	for start := 0; start < len(t.queries); {
		if t.queries[start].method != "Analyze" {
			order = append(order, start)
			start++
			continue
		}
		end := start + 1
		for end < len(t.queries) && t.queries[end].method == "Analyze" {
			end++
		}
		for i := start; i < end; i++ {
			if priority[i] {
				order = append(order, i)
			}
		}
		for i := start; i < end; i++ {
			if !priority[i] {
				order = append(order, i)
			}
		}
		start = end
	}
	return order
}

// Only the raw snapshot can share listed digests. Apply generated-source
// guards and overlays outside it so they still get the first decision.
type pluginSnapshot struct{ *source.Snapshot }

func (s pluginSnapshot) Digest(ctx context.Context, repository, name string) (string, bool, error) {
	return s.ValidationDigest(ctx, repository, name)
}

func pluginInputs(src Source) Source {
	if s, ok := src.(*source.Snapshot); ok {
		return pluginSnapshot{s}
	}
	return src
}
