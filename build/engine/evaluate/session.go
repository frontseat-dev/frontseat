package evaluate

import (
	"context"
	"errors"
	"fmt"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"golang.org/x/sync/semaphore"
)

// SourceProvider takes a fresh view of this session's workspace. It must honor
// cancellation, own its returned entities, and not replace the plugin set.
type SourceProvider func(context.Context) (Source, []record.Located, error)

// ErrSessionClosed means admission ended permanently.
var ErrSessionClosed = errors.New("evaluation session is closed")

// Session keeps the evaluation of one workspace, for one set of plugins,
// between requests, and holds it to the source by what was read: a request
// over source that reads the same is given what was evaluated, and what
// changed is evaluated again. The daemon owns the source keeper and the
// compiled plugins; Close joins all work that might use them before the
// daemon releases them. Builds and programs supply their own snapshots.
// A graph request takes a fresh one.
type Session struct {
	core   retainedEngine
	source SourceProvider
	// As many graph operations as the session admits own source at once,
	// each from taking it through the projection it returns. Waiting
	// callers retain request bookkeeping, not a fresh workspace snapshot.
	// Builds keep their independently owned starting snapshot and core gate.
	graphSource *semaphore.Weighted
	mu          sync.Mutex
	closed      bool
	active      map[uint64]context.CancelFunc
	next        uint64
	going       sync.WaitGroup
	once        sync.Once
}

// NewSession makes a session that keeps its evaluation, and beside it what
// its limits allow (RetentionLimits), and admits
// so many graph requests at once (admitted): each owns source from taking
// it through the projection it returns, and the rest wait holding none.
// How many is the daemon's to say, with what it keeps; fewer than one
// is refused.
//
// What plugins answered is kept in answers, which is the daemon's one
// record of it. What reports on a check asks the same, so nothing
// is asked or kept twice, and all of it beside what the evaluation rests
// on is under the session's limits.
func NewSession(plugins []*pluginhost.Plugin, limits RetentionLimits, admitted int, answers *Answers, source SourceProvider) (*Session, error) {
	if err := validateLimits(limits); err != nil {
		return nil, err
	}
	if admitted < 1 {
		return nil, fmt.Errorf("a session admits %d graph requests at once, and must admit one", admitted)
	}
	if answers == nil {
		return nil, fmt.Errorf("a session is given where what plugins answered is kept")
	}
	if source == nil {
		return nil, fmt.Errorf("missing session source provider")
	}
	return &Session{core: retainedEngine{plugins: slices.Clone(plugins), answers: answers, retention: limits}, source: source, graphSource: semaphore.NewWeighted(int64(admitted)), active: map[uint64]context.CancelFunc{}}, nil
}

func (s *Session) start(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	id := s.next
	s.next++
	s.active[id] = cancel
	s.going.Add(1)
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.active, id)
		s.mu.Unlock()
		s.going.Done()
	}, nil
}

func (s *Session) operation(ctx context.Context, profile typev1.Profile, kind projectionKind) (projectionResult, error) {
	ctx, finish, err := s.start(ctx)
	if err != nil {
		return projectionResult{}, err
	}
	defer finish()
	if err := s.graphSource.Acquire(ctx, 1); err != nil {
		return projectionResult{}, err
	}
	defer s.graphSource.Release(1)
	src, entities, err := s.source(ctx)
	if err != nil {
		return projectionResult{}, err
	}
	return s.core.operationSelected(ctx, src, profile, nil, nil, kind, entities)
}

// Projects returns an owned projection without materializing a full graph copy.
func (s *Session) Projects(ctx context.Context) (*buildv1.ListProjectsResponse, error) {
	out, err := s.operation(ctx, typev1.Profile_PROFILE_DEVELOPMENT, projectProjects)
	return out.projects, err
}

// Facts returns owned semantic evaluation facts without planning a build.
func (s *Session) Facts(ctx context.Context) (Evaluation, error) {
	out, err := s.operation(ctx, typev1.Profile_PROFILE_DEVELOPMENT, projectFacts)
	return out.facts, err
}

// Planned returns the facts of the whole workspace as a production build
// of all of it plans them, which is what a release builds, kept as a
// build's are: each project with an evaluation planned from what it
// left, run on the grid, every evaluation production asks for among
// them, and a project whose evaluation fails kept unplanned (Unplanned).
// A release plans from it, and refuses what reaches such a project
// (ReachesUnplanned).
func (s *Session) Planned(ctx context.Context) (Evaluation, error) {
	return s.PlannedFor(ctx, typev1.Profile_PROFILE_PRODUCTION)
}

// PlannedFor inspects actions for the same configuration as a build.
func (s *Session) PlannedFor(ctx context.Context, profile typev1.Profile) (Evaluation, error) {
	out, err := s.operation(ctx, profile, projectPlanned)
	return out.facts, err
}

// Build plans from the caller's run-owned snapshot, which execution continues
// to use after this method returns. Source acquisition belongs to run lifetime.
// No mutable retained value or snapshot escapes from the engine.
func (s *Session) Build(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, targets, only []string) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, targets, only, projectPlan, nil)
}

// Program selects a single runnable action and its prerequisites on the
// run's snapshot. Only the plan is retained. Each run launches anew.
func (s *Session) Program(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, target string) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, []string{target}, nil, projectProgram, nil)
}

// Untested selects the ordinary build closure before copying its actions.
func (s *Session) Untested(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, targets, only []string) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, targets, only, projectUntested, nil)
}

// Generating plans as Build does, for a build that keeps what generates
// source: what the targets point at is not refused for reaching a project
// that could not be planned, and the caller holds the producers it keeps,
// and what they need, to that (BuildPlan.Unplanned), so that an
// evaluation that failed fails it only where a producer reaches it.
func (s *Session) Generating(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, targets, only []string) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, targets, only, projectGenerating, nil)
}

// Diagnose gives PointedAt the whole workspace's planning failures
// without selecting any action or activating a consumer's evaluations.
func (s *Session) Diagnose(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, nil, nil, projectDiagnosis, nil)
}

// Filtered plans as Build does, applying the caller's action filter to
// determine which follow-up evaluations a test or rule request needs.
// The filter reads the provisional plan and must not mutate its actions.
// As for Build, callers apply the filter to the returned final plan.
func (s *Session) Filtered(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, targets, only []string, filter func(needed, asked []plan.Action) ([]plan.Action, error)) (BuildPlan, error) {
	return s.selectedPlan(ctx, src, profile, entities, targets, only, projectPlan, filter)
}

func (s *Session) selectedPlan(ctx context.Context, src Source, profile typev1.Profile, entities []record.Located, targets, only []string, kind projectionKind, filter selectionFilter) (BuildPlan, error) {
	ctx, finish, err := s.start(ctx)
	if err != nil {
		return BuildPlan{}, err
	}
	defer finish()
	out, err := s.core.operationFiltered(ctx, src, profile, targets, only, kind, entities, filter)
	return BuildPlan{Version: out.version, CloneUntested: out.cloneUntested, Roots: out.roots, Selection: out.selection, Needed: out.plan.Needed, Asked: out.plan.Asked, Publishes: out.publishes, Entities: out.plan.Entities, Found: out.found, Unplanned: out.unplanned, PointedAt: out.pointedAt, Verify: out.verify, Work: out.work}, err
}

// Evaluating has the session run a workspace's evaluations (Evaluate)
// on a grid, for the source of each request, at the one root every
// action of the grid runs at, as Plan is told it (Context.root). A
// session told nothing plans no project whose plugin asks its own tool
// what it is made of: a build of such a workspace fails saying so, and a
// query lists each such project as Analyze found it. It is said before
// the session is first asked anything.
func (s *Session) Evaluating(root, platform string, grid Grid) {
	s.core.root, s.core.platform, s.core.grid = root, platform, grid
}

// Close closes admission, cancels and joins source acquisition and evaluations,
// then drops retained state. Concurrent Close callers all wait for completion.
func (s *Session) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		cancellations := make([]context.CancelFunc, 0, len(s.active))
		for _, cancel := range s.active {
			cancellations = append(cancellations, cancel)
		}
		s.mu.Unlock()
		for _, cancel := range cancellations {
			cancel()
		}
		s.going.Wait()
		_ = s.core.forget(context.Background())
	})
}

// SessionStats is what a session has done and what it keeps now: how often
// it evaluated and planned, and what it keeps as its limits count it. No
// call of the API serves it and nothing is decided by it; the daemon's
// tests hold reuse and the limits to it.
type SessionStats struct {
	Evaluations, Plans int
	Records, WireBytes int64
}

// Stats waits its turn among the session's requests, and so says what was
// so between two of them.
func (s *Session) Stats(ctx context.Context) (SessionStats, error) {
	release, err := s.core.admit(ctx)
	if err != nil {
		return SessionStats{}, err
	}
	defer release()
	u := s.core.retainedUsage()
	return SessionStats{Evaluations: s.core.evaluations, Plans: s.core.plans, Records: u.Records, WireBytes: u.WireBytes}, nil
}
