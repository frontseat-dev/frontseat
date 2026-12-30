package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"time"
	"weak"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/daemon/directory"
	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/history"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/program"
	runexec "github.com/frontseat-dev/frontseat/build/execution/run"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"github.com/frontseat-dev/frontseat/sdk/go/enum"
	"github.com/frontseat-dev/frontseat/sdk/go/rules"
)

// How a build ends, in Bazel's names.
const (
	exitSuccess      = buildv1.ExitCode_EXIT_CODE_SUCCESS
	exitBuildFailure = buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE
	exitTestsFailed  = buildv1.ExitCode_EXIT_CODE_TESTS_FAILED
	// exitNoTests is Bazel's for a test of what holds no tests.
	exitNoTests = buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND
	// exitNoGenerators is a generate of what holds nothing that
	// generates source, as exitNoTests is a test of what holds no test.
	exitNoGenerators = buildv1.ExitCode_EXIT_CODE_NO_GENERATORS_FOUND
	exitInterrupted  = buildv1.ExitCode_EXIT_CODE_INTERRUPTED
	exitInternal     = buildv1.ExitCode_EXIT_CODE_INTERNAL_ERROR
)

// bazelName is how a build ended, by Bazel's name for it: SUCCESS.
func bazelName(code buildv1.ExitCode) string {
	return enum.Name(code)
}

// errNotFound is a build that does not exist.
var errNotFound = errors.New("no build has that id")

// builds is a daemon's builds. A build belongs to the daemon, not to the
// call that made it: it goes on when its caller goes away.
type builds struct {
	executionRoot string
	workspace     *directory.Directory
	plugins       []*pluginhost.Plugin
	// tools is where a fix's work is kept: tool trees by digest, and copies.
	tools string
	// given are the variables of where the daemon runs that what
	// publishes a release may be given: those the daemon was told.
	given []string
	// said is where the daemon says what a person who reads its log
	// should know of it; none, it is said to telemetry alone.
	said     io.Writer
	executor execution.Executor
	// downloads brings what a shared fetch downloads to the grid; nil
	// where the daemon was given no asset service.
	downloads download.Fetcher
	// answered is the executor with what it answered kept: an action it
	// was asked about before is not asked about again.
	answered *cache.Remembering
	staging  runexec.Staging
	reporter *runexec.CheckReporter
	lastPlan plan.Latest[planReport]
	// platform is what an action asks of the workers that run it.
	platform map[string]string
	// platforms are what an action that says the platform it runs on
	// (Action.platform) asks of the workers that run it, by that
	// platform's name; a build that would run one of a platform not named
	// here is refused before anything runs (plan.Served).
	platforms map[string]map[string]string
	// telemetry connects each build to its originating command.
	telemetry *telemetry.Signals
	// history is where the builds outlive the daemon.
	history *history.Store
	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time
	// files is what the daemon keeps of the workspace's files from one
	// run to the next, and answers what its plugins answered: a build reads
	// only what looks different, and asks a plugin only where what it
	// read has changed.
	files   *source.Keeper
	answers *evaluate.Answers
	// excerpts says what of a file an action is given as its excerpt its
	// tool reads, as its plugin said it, kept from one build to the next.
	excerpts   *evaluate.Excerpts
	evaluation *evaluate.Session
	// made is what the daemon is made of, its settings, what they load
	// and its program, as it looked before the daemon read it: what a
	// wait for what a build read to change looks at beside it. every is
	// how often that wait looks (lookEvery).
	made  *source.Looks
	every time.Duration

	mu    sync.Mutex
	byID  map[string]*build
	order []*build
	// stopped says the daemon has ended: no build is made after it.
	stopped bool
	// going are the builds that have not ended.
	going sync.WaitGroup
}

// busy says whether a build has not ended.
func (bs *builds) busy() bool {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	for _, r := range bs.order {
		select {
		case <-r.done:
		default:
			return true
		}
	}
	return false
}

// errStopped is a build asked of a daemon that has ended.
var errStopped = errors.New("the daemon is ending, and makes no build")

// stop ends the daemon's builds: each is cancelled, and stop returns once
// all have ended.
func (bs *builds) stop() {
	bs.mu.Lock()
	bs.stopped = true
	made := append([]*build(nil), bs.order...)
	bs.mu.Unlock()
	for _, r := range made {
		r.cancel()
	}
	bs.going.Wait()
	// Nothing asks the grid whether it is the one it was once the
	// daemon lets it go.
	bs.answered.Settle()
	// What it knew of the directory's files is kept for the daemon after
	// it, once no build reads them, and while the state is still this
	// daemon's: whoever ends it lets go of the state only after this
	// (lifecycle.Take). Lost, the files are only read again, and what was
	// saved before stays, which is gone by no further than each file
	// still looks as it did.
	_ = bs.files.Save()
	// A fix's work is the daemon's for as long as it runs, and nothing's
	// after. What cannot be removed now is cleared by the daemon that
	// keeps its builds here next. It is removed while the builds' directory
	// is still this daemon's: let go of first, the daemon after this one
	// could have its own work there removed.
	_ = os.RemoveAll(bs.tools)
	bs.history.Release()
}

// newBuilds returns a daemon's builds: those kept in a directory by the
// daemons before it, and those it will make. A build a daemon died under
// is ended here, and says so. The builds that ended long ago are let go by
// the clock given, which is the machine's own where none is.
func newBuilds(held *directory.Directory, plugins []*pluginhost.Plugin, executor execution.Executor, downloads download.Fetcher, platform map[string]string, signals *telemetry.Signals, kept string, now func() time.Time) (*builds, error) {
	keptHistory, err := history.Open(kept)
	if err != nil {
		return nil, err
	}
	// A fix's work, the tool trees it runs with and its copies, is kept
	// here for as long as the daemon runs: the grid is what keeps the
	// trees. It is beside the builds, a directory that is one daemon's at
	// a time, so whatever a daemon died holding is cleared by the next.
	tools := filepath.Join(kept, "work")
	if err := os.RemoveAll(tools); err != nil {
		keptHistory.Release()
		return nil, err
	}
	// So is where a planning brings the workspaces releases recorded,
	// which it removes when it ends: what a daemon that died while it
	// planned left there is cleared by the next.
	if err := os.RemoveAll(filepath.Join(kept, recordedDirectory)); err != nil {
		keptHistory.Release()
		return nil, err
	}
	rs := &builds{workspace: held, plugins: plugins, executor: executor, downloads: downloads, answered: &cache.Remembering{Executor: executor}, platform: platform, telemetry: signals, history: keptHistory, files: &source.Keeper{}, answers: &evaluate.Answers{}, excerpts: &evaluate.Excerpts{Plugins: plugins}, byID: map[string]*build{}, tools: tools, now: now, every: lookEvery}
	rs.reporter = runexec.NewCheckReporter(rs.report)
	before, err := keptHistory.All()
	if err != nil {
		keptHistory.Release()
		return nil, err
	}
	for _, each := range before {
		// A build is known by the name its record is kept under, which is
		// what its record was read by.
		id := each.Made.GetId()
		r := recorded(each, rs.clock)
		rs.byID[id] = r
		rs.order = append(rs.order, r)
	}
	rs.prune()
	return rs, nil
}

// recorded returns a build as its record holds it: the build as it was
// made, and then what each of its events says. One with no last event
// is one its daemon died under: nobody finished it and nobody cancelled
// it, and it ends in error, at the last moment it is known to have been
// under way.
func recorded(kept history.Read, clock func() time.Time) *build {
	r := &build{
		clock:   clock,
		cancel:  func() {},
		done:    make(chan struct{}),
		state:   kept.Made,
		results: map[string]*buildv1.ActionResult{},
		tests:   map[string]bool{},
		record:  kept.Record,
	}
	last := kept.Made.GetCreateTime().AsTime()
	for _, event := range kept.Events {
		r.apply(event)
		last = event.GetTime().AsTime()
	}
	if r.state.GetState() == buildv1.Build_STATE_RUNNING {
		r.finish(last, exitInternal, failureOf(errors.New("the daemon ended while the build was under way"), codes.Internal), false)
	} else {
		// A record may say the build ended without the event that ends
		// it: whoever waits on it is told it has ended all the same.
		r.over()
		r.lost = r.record.Close()
	}
	return r
}

// lingers is how long a build that has ended is kept whatever has ended
// since: whoever made it asks how it ended a moment after it has, and
// is answered, however many builds a daemon ends in that moment.
const lingers = 5 * time.Minute

// clock is the time, as the daemon is told it.
func (bs *builds) clock() time.Time {
	if bs.now != nil {
		return bs.now()
	}
	return time.Now()
}

// prune lets go of the oldest builds that have ended, beyond the newest
// the daemon keeps and those that have only just ended. A build that has
// not ended is never let go.
func (bs *builds) prune() {
	now := bs.clock
	bs.mu.Lock()
	defer bs.mu.Unlock()
	ended := 0
	for _, r := range bs.order {
		if r.ended() {
			ended++
		}
	}
	kept := bs.order[:0]
	for _, r := range bs.order {
		state := r.snapshot()
		// Finished state and end time must be from the same observation.
		// A build may finish after this snapshot; a second read of endedness
		// would then treat the snapshot's absent end time as ancient.
		if ended > endedKept && state.GetState() != buildv1.Build_STATE_RUNNING && now().Sub(state.GetEndTime().AsTime()) > lingers {
			ended--
			delete(bs.byID, state.GetId())
			// What cannot be removed now is removed by the daemon that
			// finds it next.
			_ = bs.history.Drop(state.GetId())
			continue
		}
		kept = append(kept, r)
	}
	bs.order = kept
	// Of the builds that have ended, the newest keep what they read.
	ended = 0
	for i := len(bs.order) - 1; i >= 0; i-- {
		if r := bs.order[i]; r.ended() {
			if ended++; ended > readKept {
				r.forget()
			}
		}
	}
}

// errNoProfile is a number that is no profile: proto3 enums are open,
// and a client may send any.
var errNoProfile = errors.New("the number asked for is no profile: the profiles are PROFILE_DEVELOPMENT and PROFILE_PRODUCTION")

// profileOf returns the profile a build is made with: the one asked for,
// or development where none is.
func profileOf(asked typev1.Profile) (typev1.Profile, error) {
	switch asked {
	case typev1.Profile_PROFILE_UNSPECIFIED:
		return typev1.Profile_PROFILE_DEVELOPMENT, nil
	case typev1.Profile_PROFILE_DEVELOPMENT, typev1.Profile_PROFILE_PRODUCTION:
		return asked, nil
	}
	return 0, errNoProfile
}

// versions is what a release tells the build it makes: what each entity
// it builds as a release is told of it (its version, tag, commit and
// unit), by the entity, and whether its unit moves.
type versions struct {
	units map[string]pluginhost.Version
	// moves is whether each member's unit moves: what it ships is then
	// fresh.
	moves map[string]bool
}

// versioned are a build's actions, each versioned one given its version
// (Action.versioned): what the release plans for the entity that owns
// it, at the commit its repository is planned at, where the build is a
// release's and the release moves that entity; its last release, at the
// commit that tagged it, where the release holds it as what moves needs
// it; and what every build that is no release gives, anywhere else. The actions as evaluated are
// left as they were: an evaluation is kept, and is of no release.
//
// In a release's build, an action of an entity the release moves that is
// given its version, or that packages what it ships (the kind Package),
// is fresh (plan.Action.Fresh): what the release ships is made by a
// worker for it, and never taken from what another build left, under
// any instance of the grid. That is the actions the plugin contract
// marks so, and no more: what they read is answered as any action's is.
func versioned(actions []plan.Action, entities []record.Located, of *versions) []plan.Action {
	out := actions
	owners := graph.Owning(entities)
	for i, action := range actions {
		versioned, packages := action.Declared.GetVersioned(), action.IsPackage()
		if !versioned && !packages {
			continue
		}
		version, moves := pluginhost.Development, false
		if owner, owned := owners.Of(action.Label.Path); owned && of != nil {
			if planned, told := of.units[owner.Ref.String()]; told {
				version, moves = planned, of.moves[owner.Ref.String()]
			}
		}
		if !versioned && !moves {
			continue
		}
		if &out[0] == &actions[0] {
			out = slices.Clone(actions)
		}
		if versioned {
			out[i].Declared = pluginhost.FillVersion(action.Declared, version, func(key string) string {
				if provider, ok := action.VersionProviders[key]; ok && of != nil {
					owner, found := owners.Of(path.Join(provider.Repository, provider.Root))
					if found && owner.Repository == provider.Repository {
						if planned, known := of.units[owner.Ref.String()]; known {
							return planned.Version
						}
					}
				}
				return pluginhost.Development.Version
			})
		}
		out[i].Fresh = moves
	}
	return out
}

// create makes a build, starts it and returns it at once. A build given
// where to bring a program is made for a run of that program: it builds
// what the one program its target names is made of, and brings that to
// where the daemon is; every other build is given nil. A build given
// versions is made for a release.
func (bs *builds) create(parent context.Context, profile typev1.Profile, targets, only []string, fix bool, operation buildv1.BuildOperation, filter *buildv1.RuleFilter, running *delivery, released *versions) (*build, error) {
	id, err := newID(history.IDPrefix, history.IDBytes)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(bs.telemetry.Context(context.WithoutCancel(parent)))
	r := &build{
		clock:     bs.clock,
		base:      profile,
		running:   running,
		released:  released,
		only:      only,
		testsOnly: operation == buildv1.BuildOperation_BUILD_OPERATION_TEST,
		generates: operation == buildv1.BuildOperation_BUILD_OPERATION_GENERATE,
		operation: operation,
		filter:    filter,
		fix:       fix,
		tests:     map[string]bool{},
		cancel:    cancel,
		done:      make(chan struct{}),
		state: &buildv1.Build{
			Id:         id,
			Operation:  operation,
			Config:     profile,
			Targets:    targets,
			State:      buildv1.Build_STATE_RUNNING,
			CreateTime: timestamppb.New(bs.clock()),
			Counts:     &buildv1.Counts{},
			Cost:       &buildv1.Cost{},
		},
		results: map[string]*buildv1.ActionResult{},
		read:    &read{},
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.stopped {
		cancel()
		return nil, errStopped
	}
	record, err := bs.history.Begin(r.state)
	if err != nil {
		cancel()
		return nil, err
	}
	r.record = record
	bs.byID[r.state.GetId()] = r
	bs.order = append(bs.order, r)
	bs.going.Go(func() { bs.execute(ctx, r) })
	return r, nil
}

func (bs *builds) get(id string) (*build, error) {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	r, ok := bs.byID[id]
	if !ok {
		return nil, errNotFound
	}
	return r, nil
}

// list returns the builds, newest first.
func (bs *builds) list() []*build {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	out := make([]*build, 0, len(bs.order))
	for i := len(bs.order) - 1; i >= 0; i-- {
		out = append(out, bs.order[i])
	}
	return out
}

// sentWithin is how long a build's end waits for what it exported to be
// sent (telemetry.Signals.Flush): past it, the build ends, and what it
// exported is sent after. What is sent is what has ended: a build that
// is cancelled may end while a download it began goes on for whoever
// else waits for it (download.Fetcher), and that download's spans are
// sent once it ends, after the build's end.
const sentWithin = time.Second

// execute is a build, from evaluation to its last event. Its span has
// ended, and what it exported has been sent within sentWithin, before
// its last event is out, so that whoever saw the build end finds the
// whole trace.
func (bs *builds) execute(ctx context.Context, r *build) {
	ctx, span := telemetry.Pipeline(ctx, "build", r.state.GetId())
	started := time.Now()
	code, err, cancelled := bs.work(ctx, r)
	fallback := codes.Internal
	if code == exitBuildFailure || code == exitNoTests || code == exitNoGenerators {
		fallback = codes.FailedPrecondition
	}
	// What the daemon does not serve is refused as not served, whatever
	// else the build's failure is said as.
	if mistake := (*model.Mistake)(nil); errors.As(err, &mistake) && strings.HasSuffix(mistake.Reason, "_NOT_SERVED") {
		fallback = codes.Unimplemented
	}
	failure := failureOf(err, fallback)
	result := semconv.CICDPipelineResultSuccess
	errorType := ""
	severity := log.SeverityInfo
	switch {
	case cancelled:
		result = semconv.CICDPipelineResultCancellation
	case code == exitInternal:
		result = semconv.CICDPipelineResultError
		errorType = bazelName(code)
	case code != exitSuccess:
		result = semconv.CICDPipelineResultFailure
		errorType = bazelName(code)
	}
	if errorType != "" {
		severity = log.SeverityError
	}
	telemetry.Result(span, result, errorType, failure.GetMessage())
	telemetry.PipelineDuration(ctx, "build", time.Since(started), result, errorType)
	telemetry.Message(ctx, severity, "build finished", result)
	span.End()
	bs.telemetry.Flush(sentWithin)
	r.finish(bs.clock(), code, failure, cancelled)
	bs.prune()
}

// work does what a build does and returns how it ended, why where it
// ended before anything ran, and whether it was cancelled.
func (bs *builds) work(ctx context.Context, r *build) (code buildv1.ExitCode, failure error, cancelled bool) {
	r.stage(buildv1.Build_STAGE_EVALUATING)
	bs.answered.Begin(ctx)
	// What the build reads is looked at before it is read, for whoever
	// waits for it to change: a write after shows. It is read through
	// the look, which holds it to the very bytes the build read of it,
	// before anyone is given it.
	recorded := bs.workspace.Manifest()
	manifest, err := source.Beside(ctx, bs.clock(), recorded)
	if err != nil {
		return exitInternal, err, true
	}
	tree, entities, err := sourceOf(bs.workspace, func(file string, read func(io.Reader) error) error {
		_, err := manifest.Read(file, read)
		return err
	})
	r.reading(func(of *read) { of.manifest = manifest })
	if err != nil {
		return exitInternal, err, false
	}
	// The build is of the files as they are now. Everything it does reads
	// them through this, and a file that is not what it was fails
	// whatever reads it.
	_, taking := telemetry.Start(ctx, "snapshot")
	snapshot, err := bs.files.Take(ctx, tree)
	telemetry.End(taking, err)
	// Said once of each repository, in the daemon's log and to
	// telemetry: a person who finds every file read after a restart
	// finds why.
	for _, unkept := range bs.files.Unkept() {
		telemetry.Message(ctx, log.SeverityWarn, unkept.String())
		if bs.said != nil {
			fmt.Fprintln(bs.said, "frontseat:", unkept)
		}
	}
	if err != nil {
		// What could be listed, for whoever waits for it to change: not
		// what failed the build, while it still would.
		unread := source.Unread(ctx, tree, err)
		r.reading(func(of *read) { of.unread = unread })
		return exitInternal, err, ctx.Err() != nil
	}
	r.reading(func(of *read) { of.snapshot = snapshot })
	ctx, finishValidation := snapshot.WithValidation(ctx)
	defer finishValidation()
	// What a repository or an entity says of how it is built, what its
	// actions need and what the build was pointed at are their authors' to
	// get right: a mistake in any fails the build before anything runs,
	// as a mistake in the source does.
	var needed, asked []plan.Action
	var roots []string
	// Where the build's tools are is asked of the grid once, by whichever
	// of its evaluations and actions needs a tool first, and held for the
	// rest of the build, and kept for the builds after it with what the
	// daemon keeps of the grid's answers (answered), until the grid is
	// found to have let something go.
	held := bs.sharedTools()
	defer held.Join()
	evaluating := withTools(ctx, held)
	var selection *plan.Selection
	var closure []plan.Action
	if r.running == nil {
		var selected evaluate.BuildPlan
		// A build that generates is refused for a project that could not
		// be planned only where a producer it keeps, or what one needs,
		// reaches it (below); any other build where what it points at does.
		plans := bs.evaluation.Untested
		if r.generates {
			plans = bs.evaluation.Generating
		} else if r.testsOnly || ruleOperation(r.operation) {
			plans = bs.evaluation.Build
		}
		selected, err = plans(evaluating, snapshot, r.base, entities, r.state.GetTargets(), r.only)
		if err == nil {
			ctx = selected.Version.Bind(ctx)
			roots = selected.Roots
			needed, asked, entities = selected.Needed, selected.Asked, selected.Entities
			if !r.fix && !r.generates && !r.testsOnly && r.released == nil && !ruleOperation(r.operation) {
				selection = selected.Selection
			}
			if selected.CloneUntested != nil {
				closure = bs.retainedActions(selection)
				if closure == nil {
					closure = selected.CloneUntested()
				}
				needed = closure
			}
			r.owned(entities)
			if r.released != nil {
				r.mu.Lock()
				r.publishes = &publishing{snapshot: snapshot, actions: selected.Publishes, entities: entities}
				r.mu.Unlock()
			}
		}
		// A build of tests keeps what its plugins say runs tests, and
		// is refused where there is none, as Bazel refuses one.
		// Any other build, a release's among them, runs no test and
		// builds what each needs, as `bazel build` does.
		// A build that generates keeps what generates source, and is
		// refused where there is none.
		switch {
		case err == nil && ruleOperation(r.operation):
			checks := selectedRules(asked, r.operation, r.filter)
			if len(checks) == 0 && r.filter != nil {
				err = &model.Mistake{Message: "no matching rules for the selected targets and filters", Help: "use fs query rules to list the available rules"}
			}
			if err == nil {
				needed, err = plan.With(needed, checks)
				asked = checks
			}
		case err == nil && r.testsOnly:
			needed, asked, err = plan.Tests(needed, asked, r.state.GetTargets())
		case err == nil && r.generates && selected.PointedAt != nil && selected.PointedAt(r.state.GetTargets()) != nil:
			err = selected.PointedAt(r.state.GetTargets())
		case err == nil && r.generates:
			needed, asked, err = plan.Generators(needed, asked, r.state.GetTargets())
			if err == nil && selected.Unplanned != nil {
				err = selected.Unplanned(needed)
			}
		case err == nil:
			// A build holds what generates in place that what it builds
			// reads, once what it keeps is chosen: --only keeps what it
			// names alone.
			if len(r.only) == 0 && selected.Verify != nil {
				var verified []plan.Action
				verified, err = selected.Verify(needed)
				if err == nil && len(verified) != len(needed) {
					needed = verified
					if selected.Unplanned != nil {
						err = selected.Unplanned(needed)
					}
				}
			}
		case r.generates && pointedAtNothingBuilt(err):
			// A path that is no project's is said so, unless what is
			// there could not be planned.
			err = bs.pointedAtNothing(evaluating, snapshot, r, entities, err)
		}
		// A run that writes refuses two that generate in place where each
		// could change a path the other could: each would change what the
		// other was worked out from. One that writes nothing holds each
		// to the checkout as it is.
		if err == nil && r.fix && !ruleOperation(r.operation) {
			needed, asked = plan.Writing(needed, asked)
		}
	} else {
		evaluating, evaluation := telemetry.Start(evaluating, "evaluate")
		var evaluated evaluate.Evaluation
		// What the workspace's projects are made of is planned as a
		// build's is, from what their evaluations leave: a program a Plan
		// declares is there, and what it needs is.
		evaluated, err = evaluate.Planned(evaluating, snapshot, bs.plugins, bs.answers, r.base, entities, bs.executionRoot, bs.executionPlatform(), bs.evaluations)
		evaluation.SetAttributes(attribute.Int("asked", evaluated.Asked), attribute.Int("again", evaluated.Again), attribute.Int("read", snapshot.Hashed()))
		telemetry.End(evaluation, err)
		if err == nil {
			entities = evaluated.Entities
			r.owned(entities)
			_, planning := telemetry.Start(ctx, "plan")
			var run plan.Action
			// A program that reaches a project that could not be
			// planned is refused; any other runs.
			target := r.state.GetTargets()[0]
			needed, run, err = plan.Program(evaluated.Actions, target)
			if err == nil {
				target = run.Label.String()
			}
			if problem := evaluated.ReachesUnplanned([]string{target}); problem != nil {
				err = problem
			}
			if err == nil {
				err = evaluated.NeedsUnplanned(needed)
			}
			asked = []plan.Action{run}
			telemetry.End(planning, err)
		}
	}
	hashed := snapshot.Hashed()
	var mistake *model.Mistake
	var none *plan.NoTests
	var nothing *plan.NoGenerators
	switch {
	case errors.As(err, &none):
		return exitNoTests, err, false
	case errors.As(err, &nothing):
		return exitNoGenerators, err, false
	case errors.As(err, &mistake):
		return exitBuildFailure, err, false
	case err != nil:
		return exitInternal, err, ctx.Err() != nil
	}
	if roots == nil {
		roots = rootLabels(asked)
	}
	needed = versioned(needed, entities, r.released)
	if err := plan.Served(needed, bs.platforms); err != nil {
		return exitBuildFailure, err, false
	}
	r.stage(buildv1.Build_STAGE_EXECUTING)
	executing, executionSpan := telemetry.Start(ctx, "execute", attribute.Int("actions", len(needed)))
	defer func() {
		executionSpan.SetAttributes(attribute.Int("read", snapshot.Hashed()-hashed))
		var failed error
		if code != buildv1.ExitCode_EXIT_CODE_UNSPECIFIED && code != exitSuccess {
			failed = fmt.Errorf("%s", bazelName(code))
		}
		telemetry.End(executionSpan, failed)
	}()
	runner := runexec.Runner{Reporter: bs.reporter, Selection: selection, Staging: &bs.staging, Executor: bs.executor, Answers: bs.answered, Downloads: bs.downloads, Platform: bs.platform, Fix: r.fix, Kept: bs.tools, Tools: held, Excerpts: bs.excerpts}
	if r.fix && ruleOperation(r.operation) {
		runner.FixOnly = map[string]bool{}
		for _, a := range asked {
			runner.FixOnly[a.Label.String()] = true
		}
	}
	// Whether the checkout keeps a copy of what is generated is its
	// version control's to say, read as the build needs it.
	if index := bs.workspace.Index(); index != nil {
		checked := &checkout{index: index, clock: bs.clock}
		r.reading(func(of *read) { of.checkout = checked })
		// Read once, as the build begins to run, of each repository a
		// producer it runs generates into.
		var directories []string
		for _, action := range needed {
			for _, claim := range action.GeneratedSources {
				at := filepath.Join(snapshot.Root, filepath.FromSlash(snapshot.Paths[claim.Repository]))
				if claim.Producer == action.Label && !slices.Contains(directories, at) {
					directories = append(directories, at)
				}
			}
		}
		if err := checked.prefetch(executing, directories); err != nil {
			return exitInternal, err, ctx.Err() != nil
		}
		runner.Checkout = checked
	}
	// What a release's build packages is what the release ships.
	if r.released != nil {
		runner.Packaged = func(action plan.Action, left map[string]execution.Held) { r.packaged(action, left) }
	}
	if r.running != nil {
		runner.Deliver = func(ctx context.Context, action plan.Action, left map[string]execution.Held) error {
			brought, err := program.Bringer{Grid: bs.answered, Kept: bs.tools, Platform: bs.platform, Snapshot: snapshot, Tools: held.Current(), Excerpts: bs.excerpts}.Bring(ctx, snapshot.Paths[action.Repository], action, left)
			if err != nil {
				return err
			}
			r.running.bring(brought)
			return nil
		}
	}
	err = runner.Run(executing, snapshot, needed, runexec.Events{
		Planned:   func() { bs.planned(executing, r, selection, closure, needed, roots) },
		Restarted: r.startOver,
		Started: func(label string) {
			r.append(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionStarted_{ActionStarted: &buildv1.BuildEvent_ActionStarted{Label: label}}})
		},
		Finished: r.finished,
		Entity:   r.owner,
		Print:    r.print,
		Patched: func(repository string, paths []string) {
			r.append(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Patched_{Patched: &buildv1.BuildEvent_Patched{Repository: repository, Paths: paths}}})
		},
		Tested:   bs.tested,
		Exported: bs.exported,
	})
	if err != nil {
		return exitInternal, err, ctx.Err() != nil
	}
	code = r.exitCode()
	if code == exitNoTests {
		return code, errNoTestRan, ctx.Err() != nil
	}
	return code, nil, ctx.Err() != nil
}

// errNoTestRan is why a build of tests ends NO_TESTS_FOUND where it had
// tests to run and each of them ran none.
var errNoTestRan = errors.New("no test it ran found a test to run: each ended idle")

// build is one build: its state, its events and what its actions did.
type build struct {
	cancel context.CancelFunc
	// clock is the daemon's clock, which stamps the build's events; nil,
	// they are stamped by the system's.
	clock func() time.Time
	// base is the way the source is built: which of the two the build's
	// profile is.
	base typev1.Profile
	// fix is whether what is out of step is written, and not failed.
	fix bool
	// released is what a release tells the build it makes; nil, the build
	// is of no release.
	released *versions
	// artifacts are what the packages of a release's build left, each
	// with the entity that owns the action that left it.
	artifacts []artifact
	// running is what a build made for a run brings its program to;
	// nil, the build is made for none.
	running *delivery
	// owners are the entities that own what the build makes.
	owners graph.Owners

	mu        sync.Mutex
	state     *buildv1.Build
	events    []*buildv1.BuildEvent
	planParts []*buildv1.BuildEvent_Planned
	results   map[string]*buildv1.ActionResult
	// only are the names of the actions the build keeps; none is all.
	only []string
	// testsOnly keeps, of what the build was asked, the actions that run
	// tests and what they need; without it the build runs none of them.
	testsOnly bool
	// generates keeps, of what the build was asked, the actions that
	// generate source and what they need.
	generates bool
	operation buildv1.BuildOperation
	filter    *buildv1.RuleFilter
	// tests are the labels of the actions that are tests, whose failure
	// is a test that failed and not a build that broke.
	tests map[string]bool
	// publishes is what a release's build leaves it to publish with.
	publishes *publishing
	// changed is shared by streams waiting for the next event.
	// done is closed when the build has ended.
	changed chan struct{}
	done    chan struct{}
	// record is the build's place in the daemon's history: each event is
	// added to it as it happens. lost is the first thing that could not
	// be kept there; a build that lost something does not end well.
	record buildRecord
	lost   error
	// read is what the build read, as far as it got, for whoever waits for
	// it to change; nil where the daemon no longer keeps it, or never
	// did, the build being one a daemon before it made.
	read *read
}

// owned tells the build which entities own what it builds.
func (r *build) owned(entities []record.Located) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owners = graph.Owning(entities)
}

// artifact is what a package left, where it sits in the workspace, and
// the entity that owns the action that left it; owner is empty where
// none owns it. A file is an artifact by its own name; a directory is
// one until the release lists its files (shipping), each an artifact
// by its path from it.
type artifact struct {
	owner, at string
	directory bool
	held      execution.Held
	file      *buildv1.ReleaseArtifact
}

// within is the artifact a file of a directory a package left is, by its
// path from it.
func (a artifact) within(name string, held execution.Held) artifact {
	return artifact{owner: a.owner, at: path.Join(a.at, name), held: held, file: &buildv1.ReleaseArtifact{
		Name: name, Digest: &buildv1.Digest{Hash: held.Digest.Hash, SizeBytes: held.Digest.Size}, Label: a.file.GetLabel(), Entity: a.file.GetEntity(),
	}}
}

// publishing is what a release's build leaves for the release to
// publish with: the files as the build read them, and the actions of
// the workspace that publish.
type publishing struct {
	snapshot *source.Snapshot
	actions  []plan.Action
	entities []record.Located
}

// packaged notes what a package left: each file, by its own name, and
// each directory, with what the grid holds of it, of the entity that
// owns the action.
func (r *build) packaged(action plan.Action, left map[string]execution.Held) {
	r.mu.Lock()
	defer r.mu.Unlock()
	owner := ""
	var of *typev1.EntityRef
	if owned, is := r.owners.Of(action.Label.Path); is {
		owner, of = owned.Ref.String(), entity.Proto(owned.Ref)
	}
	for at, held := range left {
		r.artifacts = append(r.artifacts, artifact{owner: owner, at: at, directory: held.Directory, held: held, file: &buildv1.ReleaseArtifact{
			Name: path.Base(at), Digest: &buildv1.Digest{Hash: held.Digest.Hash, SizeBytes: held.Digest.Size}, Label: action.Label.String(), Entity: of,
		}})
	}
}

// published is what the build leaves a release to publish with; nil
// where it planned nothing.
func (r *build) published() *publishing {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.publishes
}

// shipped are what the build's packages left, by the entity that owns
// each.
func (r *build) shipped() map[string][]artifact {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string][]artifact{}
	for _, each := range r.artifacts {
		out[each.owner] = append(out[each.owner], each)
	}
	return out
}

// owner returns the entity that owns what is at a path of the workspace;
// nil where none does.
func (r *build) owner(at string) *typev1.EntityRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	owner, owned := r.owners.Of(at)
	if !owned {
		return nil
	}
	return entity.Proto(owner.Ref)
}

// snapshot returns the build as it is now.
func (r *build) snapshot() *buildv1.Build {
	r.mu.Lock()
	defer r.mu.Unlock()
	return proto.Clone(r.state).(*buildv1.Build)
}

// ended reports whether the build has ended.
func (r *build) ended() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.GetState() != buildv1.Build_STATE_RUNNING
}

// since registers a wait only when a live stream has caught up. Checking
// the sequence and subscribing under one lock prevents missed wakeups.
func (r *build) since(sequence int64) ([]*buildv1.BuildEvent, bool, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sequence < 1 {
		sequence = 1
	}
	var out []*buildv1.BuildEvent
	if int(sequence) <= len(r.events) {
		out = append(out, r.events[sequence-1:]...)
	}
	ended := r.state.GetState() != buildv1.Build_STATE_RUNNING
	if ended || len(out) != 0 {
		return out, ended, nil
	}
	if r.changed == nil {
		r.changed = make(chan struct{})
	}
	return nil, false, r.changed
}

// wait returns true once the build has ended, and false once stop is
// closed before it has. A build that has ended is one that ended, whatever
// stop says; a nil stop waits for the end alone.
func (r *build) wait(stop <-chan struct{}) bool {
	select {
	case <-r.done:
		return true
	default:
	}
	select {
	case <-r.done:
		return true
	case <-stop:
		return false
	}
}

// actions returns what the build's actions did, in the order it planned
// them.
func (r *build) actions() []*buildv1.ActionResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, part := range r.planParts {
		total += len(part.GetActions())
	}
	out := make([]*buildv1.ActionResult, 0, total)
	for _, part := range r.planParts {
		for _, action := range part.GetActions() {
			label := action.GetLabel()
			if result, ok := r.results[label]; ok {
				out = append(out, result)
			} else {
				out = append(out, &buildv1.ActionResult{Label: label})
			}
		}
	}
	return out
}

// append records an event under the next sequence number and wakes
// whoever follows the build. The caller holds no lock.
func (r *build) append(e *buildv1.BuildEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendLocked(e)
}

// appendLocked gives an event its place among the build's events, makes
// the build what it says, adds it to the build's record and wakes whoever
// follows the build.
func (r *build) appendLocked(e *buildv1.BuildEvent) {
	e.Sequence = int64(len(r.events) + 1)
	at := time.Now
	if r.clock != nil {
		at = r.clock
	}
	e.Time = timestamppb.New(at())
	r.apply(e)
	if r.lost == nil {
		r.lost = r.record.Event(e)
	}
	if e.GetFinished() != nil {
		if err := r.record.Close(); r.lost == nil {
			r.lost = err
		}
	}
	if r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
}

// apply makes the build what an event says. A build is its events: what one
// says as it happens is what the daemon after this one reads from the
// build's record, and nothing is said of a build that no event says.
func (r *build) apply(e *buildv1.BuildEvent) {
	r.events = append(r.events, e)
	switch event := e.GetEvent().(type) {
	case *buildv1.BuildEvent_StageChanged_:
		r.state.Stage = event.StageChanged.GetStage()
	case *buildv1.BuildEvent_Planned_:
		// A plan is said in parts, one after another: the first begins
		// it. Its total is what its parts list: a daemon sends them all
		// at once, and a record cut among them lists what it holds.
		if first := len(r.events) < 2 || r.events[len(r.events)-2].GetPlanned() == nil; first {
			r.planParts = nil
			r.state.Counts.Total = 0
		}
		r.planParts = append(r.planParts, event.Planned)
		r.state.Counts.Total += int32(len(event.Planned.GetActions()))
	case *buildv1.BuildEvent_StartedOver_:
		// What the build cost its workers so far it has cost them, and
		// stays counted.
		r.planParts = nil
		r.results = map[string]*buildv1.ActionResult{}
		// What the packages of the build before left is not this build's.
		r.artifacts = nil
		r.state.Counts = &buildv1.Counts{}
	case *buildv1.BuildEvent_ActionFinished_:
		result := event.ActionFinished.GetResult()
		r.results[result.GetLabel()] = result
		switch result.GetOutcome() {
		case buildv1.Outcome_OUTCOME_PASSED:
			r.state.Counts.Passed++
		case buildv1.Outcome_OUTCOME_FAILED:
			r.state.Counts.Failed++
		case buildv1.Outcome_OUTCOME_REWRITTEN:
			r.state.Counts.Rewritten++
		case buildv1.Outcome_OUTCOME_ERRORED:
			r.state.Counts.Errored++
		case buildv1.Outcome_OUTCOME_SKIPPED:
			r.state.Counts.Skipped++
		case buildv1.Outcome_OUTCOME_IDLE:
			r.state.Counts.Idle++
		}
		if result.GetProvenance() == buildv1.Provenance_PROVENANCE_EXECUTED {
			r.state.Cost.ActionsExecuted++
			r.state.Cost.WorkerTime = durationpb.New(r.state.Cost.GetWorkerTime().AsDuration() + result.GetWorkerTime().AsDuration())
		}
	case *buildv1.BuildEvent_Finished_:
		r.state = proto.Clone(event.Finished.GetBuild()).(*buildv1.Build)
		if r.state.GetState() != buildv1.Build_STATE_RUNNING {
			r.over()
		}
		return
	}
	r.state.LastSequence = e.GetSequence()
}

// over tells whoever waits on the build that it has ended, once: a record
// read back may hold more than one event that ends its build.
func (r *build) over() {
	select {
	case <-r.done:
	default:
		close(r.done)
	}
}

// print keeps what an action printed in the build's record and returns
// its digest.
func (r *build) print(content []byte) *buildv1.Digest {
	digest, err := r.record.Print(content)
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.lost == nil {
			r.lost = err
		}
	}
	return digest
}

// printed opens what an action of the build printed, by its digest.
func (r *build) printed(digest *buildv1.Digest) (io.ReadCloser, error) {
	return r.record.Printed(digest)
}

func (r *build) stage(stage buildv1.Build_Stage) {
	r.append(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StageChanged_{StageChanged: &buildv1.BuildEvent_StageChanged{Stage: stage}}})
}

// partAtMost is about how many bytes one part of what the daemon sends
// at once holds: a part of a build's plan, and a response of a stream of
// its events. A client reads a message of at most 4 MiB by Connect's
// default, and a plan of a large workspace, or a build replayed from its
// start, is larger than that.
const partAtMost = 1 << 20

// inList is how many bytes a message adds to a list of them it is
// encoded in: its tag, its length and it, where its field's number is
// below sixteen.
func inList(m proto.Message) int {
	return 1 + protowire.SizeBytes(proto.Size(m))
}

// A selection fixes the action order, roots, owners and test kinds of an
// ordinary build. Keep one immutable report without pinning the evaluation.
// Every attempt still owns its event envelopes, counters and history.
type planReport struct {
	selection weak.Pointer[plan.Selection]
	closure   []plan.Action
	parts     []*buildv1.BuildEvent_Planned
	tests     []string
}

// The closure precedes generator verification and version substitution.
// Only the exact selection can reuse it. Never retain the evaluator's copier.
func (bs *builds) retainedActions(selection *plan.Selection) []plan.Action {
	if report := bs.lastPlan.Load(); selection != nil && report != nil && report.selection == weak.Make(selection) {
		return report.closure
	}
	return nil
}

func (bs *builds) planned(ctx context.Context, r *build, selection *plan.Selection, closure, actions []plan.Action, roots []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	report := bs.lastPlan.Load()
	key := weak.Make(selection)
	if selection == nil || report == nil || report.selection != key {
		report = describePlan(r.owners, actions, roots)
		if selection != nil {
			report.selection = key
			report.closure = closure
		}
	}
	if selection != nil {
		bs.lastPlan.Store(ctx, report)
	}
	for _, label := range report.tests {
		r.tests[label] = true
	}
	for _, part := range report.parts {
		r.appendLocked(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Planned_{Planned: part}})
	}
}

// Roots precede actions. Each part fits partAtMost unless one root or
// action alone is larger. Every part names the total number of actions.
func describePlan(owners graph.Owners, actions []plan.Action, roots []string) *planReport {
	report := new(planReport)
	total := int32(len(actions))
	planned := &buildv1.BuildEvent_Planned{Total: total}
	empty := proto.Size(planned)
	size := empty
	// room says whether the part holds so much more, and sends it where
	// it holds something and would not.
	room := func(grows int) {
		if size > empty && size+grows > partAtMost {
			report.parts = append(report.parts, planned)
			planned = &buildv1.BuildEvent_Planned{Total: total}
			size = empty
		}
		size += grows
	}
	for _, root := range roots {
		room(1 + protowire.SizeBytes(len(root)))
		planned.Roots = append(planned.Roots, root)
	}
	for i := range actions {
		a := &actions[i]
		label := a.Label.String()
		action := &buildv1.BuildEvent_PlannedAction{Label: label, Name: a.Name()}
		if owner, owned := owners.Of(a.Label.Path); owned && !a.IsShared() {
			action.Entity = entity.Proto(owner.Ref)
		}
		for _, need := range a.Needs {
			action.Needs = append(action.Needs, need.String())
		}
		room(inList(action))
		planned.Actions = append(planned.Actions, action)
		// A test its plugin refuses runs no test: that it failed is a
		// build that failed.
		if a.IsTest() && !a.IsRefused() {
			report.tests = append(report.tests, label)
		}
	}
	report.parts = append(report.parts, planned)
	return report
}

func rootLabels(actions []plan.Action) []string {
	labels := make([]string, len(actions))
	for i := range actions {
		labels[i] = actions[i].Label.String()
	}
	return labels
}

// startOver forgets what the build's actions did and says the build starts
// over: for the action that was handed what the grid no longer held,
// and with what the grid said.
func (r *build) startOver(label, reason string) {
	r.append(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{Label: label, Reason: reason}}})
}

func (r *build) finished(result *buildv1.ActionResult) {
	r.append(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: result}}})
}

// exitCode is how a build that ran to its end ended.
func (r *build) exitCode() buildv1.ExitCode {
	r.mu.Lock()
	defer r.mu.Unlock()
	code := exitSuccess
	// A build of tests whose every test that ended was idle ran no test,
	// and ends as Bazel's of no tests does.
	idle, ran := false, false
	for _, result := range r.results {
		if r.tests[result.GetLabel()] {
			switch result.GetOutcome() {
			case buildv1.Outcome_OUTCOME_IDLE:
				idle = true
			case buildv1.Outcome_OUTCOME_PASSED, buildv1.Outcome_OUTCOME_FAILED:
				ran = true
			}
		}
		switch {
		case result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED:
		// An action with nothing to do is nothing that went wrong.
		case result.GetOutcome() == buildv1.Outcome_OUTCOME_IDLE:
		// An action that was not run is not what went wrong: what
		// stopped it is.
		case result.GetOutcome() == buildv1.Outcome_OUTCOME_SKIPPED:
		// A test that was never handed to a grid is no test that failed.
		case result.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED && r.tests[result.GetLabel()] && result.GetProvenance() != buildv1.Provenance_PROVENANCE_UNSPECIFIED:
			if code == exitSuccess {
				code = exitTestsFailed
			}
		default:
			code = exitBuildFailure
		}
	}
	if code == exitSuccess && r.testsOnly && idle && !ran {
		return exitNoTests
	}
	return code
}

// finish ends the build: at a time, with how it ended and why. A build
// whose record could not be kept does not end well, whatever its
// actions did: what is asked of it afterwards could not be answered.
func (r *build) finish(at time.Time, code buildv1.ExitCode, failure *statuspb.Status, cancelled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Every event before the last is in the record by now, or the build
	// is told it is not.
	if r.lost == nil && r.record != nil {
		r.lost = r.record.Written()
	}
	final := proto.Clone(r.state).(*buildv1.Build)
	switch {
	case cancelled:
		code, failure = exitInterrupted, nil
	case r.lost != nil:
		code, failure = exitInternal, failureOf(fmt.Errorf("the build's record could not be kept: %w", r.lost), codes.Internal)
	}
	final.State = endedAs(code)
	final.Stage = buildv1.Build_STAGE_UNSPECIFIED
	final.ExitCode = code
	final.Failure, final.Diagnostics = explained(failure)
	final.EndTime = timestamppb.New(at)
	final.Cost.WallTime = durationpb.New(at.Sub(final.GetCreateTime().AsTime()))
	// What a cancelled build never reached is counted as such.
	final.Counts.Unreached = final.Counts.Total - int32(len(r.results))
	// The last event carries the build as it ended, and is counted in it.
	final.LastSequence = int64(len(r.events) + 1)
	r.appendLocked(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: final}}})
}

// endedAs is the state of a build that ended with a code.
func endedAs(code buildv1.ExitCode) buildv1.Build_State {
	switch code {
	case exitSuccess:
		return buildv1.Build_STATE_SUCCEEDED
	case exitInterrupted:
		return buildv1.Build_STATE_CANCELLED
	}
	return buildv1.Build_STATE_FAILED
}

// newID returns a new id: a prefix, and so many random bytes in
// lowercase hex.
func newID(prefix string, size int) (string, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// buildRecord is the durable record a live build appends to. Its storage details
// belong to history; the build decides the meaning and ordering of events.
type buildRecord interface {
	Event(*buildv1.BuildEvent) error
	Written() error
	Close() error
	Print([]byte) (*buildv1.Digest, error)
	Printed(*buildv1.Digest) (io.ReadCloser, error)
}

func (bs *builds) report(ctx context.Context, snapshot *source.Snapshot, action plan.Action, exitCode int, stdout, stderr []byte) ([]*typev1.Diagnostic, bool, error) {
	return evaluate.Report(ctx, snapshot, bs.plugins, bs.answers, action, exitCode, stdout, stderr)
}

// tested asks the plugin that declared a test what its runner's report
// says of a run.
func (bs *builds) tested(ctx context.Context, action plan.Action, exitCode int, report runexec.Report) (*pluginv1.TestResult, string, error) {
	return evaluate.Tested(ctx, bs.plugins, bs.answers, action, exitCode, evaluate.ToolReport{SHA256: report.SHA256, Size: report.Size, Read: report.Read})
}

// exported asks the plugin that declared an action what its tool's report
// says it exports.
func (bs *builds) exported(ctx context.Context, action plan.Action, export string, report runexec.Report) ([]string, string, error) {
	return evaluate.Exported(ctx, bs.plugins, bs.answers, action, export, evaluate.ToolReport{SHA256: report.SHA256, Size: report.Size, Read: report.Read})
}

// pointedAtNothingBuilt reports whether a build was refused for a path
// it points at where nothing is built.
func pointedAtNothingBuilt(err error) bool {
	var mistake *model.Mistake
	return errors.As(err, &mistake) && mistake.Rule == plan.NothingBuilt
}

// pointedAtNothing is why a build that generates, pointed at what holds
// nothing that is built, ends: where what it points at could not be
// planned, why; otherwise why, as it was.
func (bs *builds) pointedAtNothing(ctx context.Context, snapshot *source.Snapshot, r *build, entities []record.Located, why error) error {
	whole, err := bs.evaluation.Generating(ctx, snapshot, r.base, entities, nil, nil)
	if err != nil {
		return why
	}
	// Nothing is built where a project could not be planned: why is said.
	if whole.PointedAt != nil {
		if err := whole.PointedAt(r.state.GetTargets()); err != nil {
			return err
		}
	}
	return why
}

// Both graph queries and executions select checks from the same planned actions.
func selectedRules(actions []plan.Action, op buildv1.BuildOperation, filter *buildv1.RuleFilter) []plan.Action {
	switch op {
	case buildv1.BuildOperation_BUILD_OPERATION_LINT:
		filter = &buildv1.RuleFilter{Category: "lint"}
	case buildv1.BuildOperation_BUILD_OPERATION_FORMAT:
		filter = &buildv1.RuleFilter{Category: "format"}
	}
	var checks []plan.Action
	for _, a := range actions {
		if rules.Matches(a.Rule(), filter) {
			checks = append(checks, a)
		}
	}
	return checks
}

func ruleOperation(op buildv1.BuildOperation) bool {
	switch op {
	case buildv1.BuildOperation_BUILD_OPERATION_CHECK, buildv1.BuildOperation_BUILD_OPERATION_LINT, buildv1.BuildOperation_BUILD_OPERATION_FORMAT:
		return true
	}
	return false
}
