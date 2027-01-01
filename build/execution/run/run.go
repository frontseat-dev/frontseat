// Package run composes action scheduling, staging and tool provisioning.
// The build service owns run records; Events is how execution reports to it.
package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/fix"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// owner is the entity that owns an action: none for a shared one, which
// belongs to no project.
func (e Events) owner(action plan.Action) *typev1.EntityRef {
	if action.IsShared() {
		return nil
	}
	return e.Entity(action.Label.Path)
}

// Events records execution without depending on the build service's storage.
// Every callback is required, and may be called concurrently by actions.
type Events struct {
	Planned   func()
	Restarted func(label, reason string)
	Started   func(string)
	Finished  func(*buildv1.ActionResult)
	Entity    func(string) *typev1.EntityRef
	Print     func([]byte) *buildv1.Digest
	Patched   func(repository string, paths []string)
	// Tested asks a test's plugin what its runner's report says of a
	// run that ended exitCode (Test.report): the report whole, with its
	// digest. Why, where its plugin could not say, fails the test. Nil, a
	// test that says a report fails, saying so.
	Tested func(ctx context.Context, action plan.Action, exitCode int, report Report) (result *pluginv1.TestResult, why string, err error)
	// Exported asks an action's plugin which files its tool's report
	// names of what it exports as export (Export.reported), or why it
	// could not say, which fails the action. Nil, an action that exports
	// what a report names fails, saying so.
	Exported func(ctx context.Context, action plan.Action, export string, report Report) (files []string, why string, err error)
}

// Report is a report a tool wrote of an action, as its plugin is given
// it: whole, with the hex sha256 and the size the grid keeps it by. What
// it printed is Content; a file it wrote is brought from the grid only
// when it is read (Read), so that an answer kept by its digest is found
// without it.
type Report struct {
	Content []byte
	SHA256  string
	Size    int64
	bring   func(context.Context) ([]byte, error)
}

// Read is what the report holds, whole.
func (r Report) Read(ctx context.Context) ([]byte, error) {
	if r.bring == nil {
		return r.Content, nil
	}
	return r.bring(ctx)
}

type reportCheck func(ctx context.Context, snapshot *source.Snapshot, action plan.Action, exitCode int, stdout, stderr []byte) (diagnostics []*typev1.Diagnostic, requestOnly bool, err error)

// CheckReporter belongs to one set of plugins. Each call uses the
// current snapshot. A true requestOnly result certifies that the report
// depends only on this selection and the exact cached answer.
type CheckReporter struct{ report reportCheck }

func NewCheckReporter(report reportCheck) *CheckReporter {
	return &CheckReporter{report: report}
}

// Runner owns the execution services shared across a daemon's runs.
type Runner struct {
	Staging   *Staging
	Reporter  *CheckReporter
	Selection *plan.Selection
	keys      *attemptKeys
	Executor  execution.Executor
	Answers   *cache.Remembering
	// Downloads brings what a shared fetch downloads to the grid, through
	// the asset service. Nil, a daemon given no asset service: a fetch
	// that downloads fails, saying so.
	Downloads download.Fetcher
	Platform  map[string]string
	// Platforms are the properties of the workers of each platform an
	// action may say it runs on, by its name (Action.platform), for a run
	// that holds its own tools (Tools nil).
	Platforms map[string]map[string]string
	// Fix says the run fixes: each check's fix runs where the checkout
	// is, and what it changes is written; the catalog is kept in step.
	Fix bool
	// FixOnly limits writes to requested checks. Dependencies remain read-only.
	FixOnly map[string]bool
	// Kept is the directory the daemon keeps tool trees in, for fixes,
	// for as long as it runs.
	Kept string
	// Tools is where the build's tools are, as the grid answered what
	// came before the run in the same build (its evaluations): the run
	// holds that answer, so that one build asks once for each tool, and
	// whoever gave it ends it (Shared.Join) once every run of it has. A
	// run that starts over renews it (Shared.Renew), so that it and every
	// run after it ask again. Nil, the run holds its own, which keeps
	// what the grid answered with Answers, and asks again where it starts
	// over.
	Tools *tools.Shared
	// Deliver is told of the program a run's build ends with, once all
	// it reads has been built: the action, and what the actions it needs
	// left, by the path each sits at in the action's root. It brings
	// that to where the daemon is. Nil, a run that is a build: it plans
	// no program, and one it is handed all the same is not run.
	Deliver func(ctx context.Context, action plan.Action, left map[string]execution.Held) error
	// Packaged is told what a package left (the action kind Package), by where
	// each thing sits in the workspace, once it has passed: what a
	// release ships. Nil, nobody is told.
	Packaged func(action plan.Action, left map[string]execution.Held)
	// Evaluated is told how an evaluation ended (the action kind
	// Evaluate), what the grid answered of it (what it printed, and what
	// the worker saw it touch) and what it left, by where each thing sits
	// in the workspace: what its project is planned from. Nil, nobody is
	// told.
	Evaluated func(action plan.Action, result *buildv1.ActionResult, done execution.Result, left map[string]execution.Held, projections plan.ProjectionCheck)
	// Excerpts says what of a file an action is given as its excerpt its
	// tool reads (stage.Of). Nil, every file is given whole.
	Excerpts plan.Excerpter
	// Checkout is what the checkout's version control says of its files:
	// whether it keeps a copy of what is generated (drift). Nil, a
	// checkout of no version control: a copy is kept where the working
	// tree holds one, or where its owner says.
	Checkout Checkout
}

// Run executes the plan, retrying once if the grid has discarded inputs.
// It returns an error where the run could not begin: what its checks
// may change could not be read.
func (runner Runner) Run(ctx context.Context, snapshot *source.Snapshot, needed []plan.Action, events Events) error {
	graph, keys, err := runner.prepare(ctx, snapshot, needed)
	if err != nil {
		return err
	}
	runner.keys = keys
	if keys != nil && keys.comparisons != nil {
		defer keys.comparisons.Close()
	}
	var stale *tools.Provisioner
	// What a run asked to fix wrote stays written when it starts over, over
	// the snapshot it changed, and is not written again (fixed).
	wrote := &fixed{}
	for again := false; ; again = true {
		events.Planned()
		// Where its tools are is held for as long as it runs, and kept
		// with what the daemon keeps of the grid's answers (Answers) for
		// the runs after it: a run that finds the grid let something go
		// lets go of it all, and starts over asking the grid again.
		// Every action that reaches no network runs at the grid's one
		// root (execution.HeldRoot), recorded.
		var held *tools.Provisioner
		own := runner.Tools == nil
		switch {
		case own:
			held = &tools.Provisioner{Executor: runner.Executor, Answers: runner.Answers, Platform: runner.Platform, Platforms: runner.Platforms, Root: execution.WorkerRoot(runner.Platform)}
		case again:
			held = runner.Tools.Renew(stale)
		default:
			held = runner.Tools.Current()
		}
		stale = held
		// A grid is free to let go of what it kept while the run is under
		// way, too: a tool, or what one action left for another. The
		// action handed it was not run. The run stops there and starts
		// over, asking the grid again where everything is; the grid makes
		// again what it let go. It does so once.
		var let *gone
		if !again {
			let = &gone{}
		}
		// A run that fixes writes what its checks propose: two checks
		// that may change one file are refused before either runs.
		var conflicts map[string]string
		if runner.Fix {
			var err error
			writing := needed
			if runner.FixOnly != nil {
				writing = nil
				for _, a := range needed {
					if runner.FixOnly[a.Label.String()] {
						writing = append(writing, a)
					}
				}
			}
			if conflicts, err = conflicting(ctx, snapshot, writing); err != nil {
				return err
			}
		}
		attempt, stop := context.WithCancel(ctx)
		fixer := fix.Runner{Grid: runner.Answers, Tools: held, Kept: runner.Kept}
		work := running{runner: runner, events: events, source: snapshot, tools: held, gone: let, stop: stop, conflicts: conflicts, fixer: fixer, fixed: wrote}
		work.schedule(attempt, needed, graph)
		stop()
		// Every action has ended; what it had the grid install for it
		// may not have, where the last to wait gave up. The attempt is
		// over once that has stopped too. What the build holds for runs
		// after this one is the build's to end (Tools).
		if own {
			held.Join()
		}
		label, reason, went := let.first()
		if !went || ctx.Err() != nil {
			break
		}
		// Nothing that was kept of what the grid answered is gone by
		// again: any of it may name what the grid let go, whatever it was
		// that found out.
		runner.keys = nil
		runner.Answers.Forget()
		if runner.Downloads != nil {
			runner.Downloads.Forget()
		}
		events.Restarted(label, reason)
	}
	runner.publishKeys(ctx, snapshot, needed)
	return nil
}

// gone is what a grid let go of while a run was under way: the first
// action that was handed something the grid no longer held, and what
// the grid said. A nil one is a run that does not start over.
type gone struct {
	mu     sync.Mutex
	label  string
	reason string
}

// note records an action that was handed what the grid let go, and
// reports whether the run starts over for it.
func (g *gone) note(label model.Label, err error) bool {
	if g == nil || !errors.Is(err, execution.ErrNotKept) {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.label == "" {
		g.label, g.reason = label.String(), err.Error()
	}
	return true
}

// first returns the first action noted, with what the grid said.
func (g *gone) first() (label, reason string, went bool) {
	if g == nil {
		return "", "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.label, g.reason, g.label != ""
}

// atOnce is how many actions of a run are with the grid at once. The
// daemon does none of their work: it asks, and the grid decides how many
// it runs and has the rest wait their turn. So it is as many as Buck2
// has with a grid at once (400, its `execution_concurrency_limit`), and
// not as many as the daemon's machine has processors, which is what
// Bazel takes for a build it runs itself.
const atOnce = 400

// running is a run's actions being run: what the schedule asks to run
// each, and tells of each that is not run.
type running struct {
	runner Runner
	events Events
	source *source.Snapshot
	tools  *tools.Provisioner
	// gone is told of an action handed what the grid let go; stop then
	// ends what the run has under way, which starts over.
	gone *gone
	stop context.CancelFunc
	// conflicts says, by label, what is wrong with an action that is
	// refused before it runs: it may change a file another action may.
	conflicts map[string]string
	// fixer runs a check's fix where the checkout is.
	fixer fix.Runner
	// fixed are the fixes the run wrote, kept across its attempts.
	fixed *fixed
}

var _ schedule.Runner = running{}

// Run implements schedule.Runner.
func (ing running) Run(ctx context.Context, action plan.Action, handed []schedule.Handed) schedule.Ending {
	if ing.runner.Selection != nil {
		action = plan.CloneAction(action)
	}
	if len(ing.conflicts) != 0 {
		if refused, conflicting := ing.conflicts[action.Label.String()]; conflicting {
			ing.events.Started(action.Label.String())
			ing.events.Finished(&buildv1.ActionResult{
				Label:   action.Label.String(),
				Entity:  ing.events.owner(action),
				Name:    action.Name(),
				Outcome: buildv1.Outcome_OUTCOME_ERRORED,
				Message: refused,
			})
			return schedule.Ending{Outcome: schedule.Errored}
		}
	}
	// An action with nothing to do is not run, and fails nothing: what
	// waits for it goes on.
	if missing, idle := nothingToDo(ing.source.Tree, action, handed); idle {
		ing.events.Finished(&buildv1.ActionResult{
			Label:   action.Label.String(),
			Entity:  ing.events.owner(action),
			Name:    action.Name(),
			Outcome: buildv1.Outcome_OUTCOME_IDLE,
			Message: "not run: " + missing + ", and it has nothing to do without it",
		})
		return schedule.Ending{Outcome: schedule.Passed}
	}
	return ing.execute(ctx, action, handed, nil)
}

// Setup failures use the same result, rule and evaluation reporting as
// staging failures, including the restart when a grid input was evicted.
func (ing running) execute(ctx context.Context, action plan.Action, handed []schedule.Handed, setupErr error) schedule.Ending {
	outcome, left, err := ing.runner.run(ctx, ing.events, ing.source, ing.tools, ing.fixer, ing.fixed, action, handed, setupErr)
	if ing.gone.note(action.Label, err) {
		ing.stop()
	}
	return schedule.Ending{Outcome: ended[outcome], Left: left, Err: err}
}

// nothingToDo reports whether an action that says it has nothing to do
// without what it reads (Test.idle_without_inputs) was handed less
// than its plugin named one by one (plan.Action.IdleWithout), and what
// was not left: one output of an action it names, which that action
// passed without leaving. What a catalog file added to what it reads
// is no part of this: a test is not skipped for a fixture that was not
// left, and is still skipped where its own program was not.
func nothingToDo(tree source.Tree, action plan.Action, handed []schedule.Handed) (missing string, idle bool) {
	if !action.Declared.GetTest().GetIdleWithoutInputs() {
		return "", false
	}
	for _, read := range action.IdleWithout {
		// An action that passed and left nothing at all is not among
		// what is handed: what is read of it was not left either.
		left := false
		for _, each := range handed {
			if each.From == read.From {
				_, left = each.Left[stage.Place(tree.Paths[read.Repository], read.ProjectRoot, read.Output)]
				break
			}
		}
		if !left {
			return read.From.String() + " left no " + read.Output, true
		}
	}
	return "", false
}

// Skip implements schedule.Runner. An action that was not run is on
// record as skipped, and says which action stopped it.
func (ing running) Skip(action plan.Action, need model.Label, how schedule.Outcome) {
	ing.events.Finished(&buildv1.ActionResult{
		Label:   action.Label.String(),
		Entity:  ing.events.owner(action),
		Name:    action.Name(),
		Outcome: buildv1.Outcome_OUTCOME_SKIPPED,
		Message: "not run: " + need.String() + " " + stopped[how],
	})
}

// ended is how an action ended, as what needs it sees it. One that is
// out of step did what it does, and left what it leaves: what needs it
// runs, and the run fails all the same.
var ended = map[buildv1.Outcome]schedule.Outcome{
	buildv1.Outcome_OUTCOME_PASSED:    schedule.Passed,
	buildv1.Outcome_OUTCOME_IDLE:      schedule.Passed,
	buildv1.Outcome_OUTCOME_FAILED:    schedule.Failed,
	buildv1.Outcome_OUTCOME_REWRITTEN: schedule.Passed,
	buildv1.Outcome_OUTCOME_ERRORED:   schedule.Errored,
}

// stopped says, of an action that did not pass, what it did instead, to
// whatever needed it.
var stopped = map[schedule.Outcome]string{
	schedule.Failed:  "failed",
	schedule.Errored: "could not be run",
	schedule.Skipped: "was not run",
}

// selected is what an action reads of what the actions it needs left:
// all that an action it named left, and of one it named an output of,
// that output alone, where the other left it. An output that was not
// left hands nothing. What is handed by an action the reader named
// nothing of is left as it is: a generated-source binding selects it.
//
// It runs before every action is staged, on every build, so what is
// handed on as it was left is handed on as it is: nothing is made anew
// for an action that reads all of what each of its needs left, or the
// one thing it left.
func selected(tree source.Tree, action plan.Action, handed []schedule.Handed) []schedule.Handed {
	if len(action.Reads) == 0 || len(handed) == 0 {
		return handed
	}
	// A few reads are looked through for each thing handed. Many, as a
	// module's of every fetch of its lock, are looked up: whether an
	// action was named, and whole; and which outputs of it were.
	var whole map[model.Label]bool
	var parts map[model.Label][]int
	if len(action.Reads) > lookedThrough {
		whole = make(map[model.Label]bool, len(action.Reads))
		for i, read := range action.Reads {
			if read.All() {
				whole[read.From] = true
				continue
			}
			whole[read.From] = whole[read.From]
			if parts == nil {
				parts = map[model.Label][]int{}
			}
			parts[read.From] = append(parts[read.From], i)
		}
	}
	// out stays nil for as long as everything handed is passed on as it
	// is, and is made at the first thing that is not.
	var out []schedule.Handed
	for n, each := range handed {
		named, all := false, false
		if whole != nil {
			all, named = whole[each.From]
		} else {
			for _, read := range action.Reads {
				if read.From == each.From {
					named, all = true, all || read.All()
				}
			}
		}
		if named && !all {
			// How many of the outputs named are there. The reads of one
			// action name different places (plan.Resolve), so where as
			// many are there as it left, all it left was named.
			there := 0
			each := each
			forOutputs(action, parts, each.From, func(read plan.Read) {
				leftAt(each.Left, stage.Place(tree.Paths[read.Repository], read.ProjectRoot, read.Output), func(string, execution.Held) { there++ })
			})
			if there != len(each.Left) {
				if out == nil {
					out = append(make([]schedule.Handed, 0, len(handed)), handed[:n]...)
				}
				if there > 0 {
					kept := make(map[string]execution.Held, there)
					forOutputs(action, parts, each.From, func(read plan.Read) {
						leftAt(each.Left, stage.Place(tree.Paths[read.Repository], read.ProjectRoot, read.Output), func(at string, held execution.Held) { kept[at] = held })
					})
					each.Left = kept
					out = append(out, each)
				}
				continue
			}
		}
		if out != nil {
			out = append(out, each)
		}
	}
	if out == nil {
		return handed
	}
	return out
}

// leftAt calls do with what an action left at a place: what it left
// there, or, where nothing is there, each file it left beneath it, as an
// action leaves the files of an export its tool reports in place of the
// directory they are within (exported).
func leftAt(left map[string]execution.Held, at string, do func(string, execution.Held)) {
	if held, there := left[at]; there {
		do(at, held)
		return
	}
	for place, held := range left {
		if strings.HasPrefix(place, at+"/") {
			do(place, held)
		}
	}
}

// lookedThrough is how many reads of an action are looked through for
// each thing it is handed, before they are looked up instead.
const lookedThrough = 8

// forOutputs calls do with each read of one output of an action: found
// by looking it up, where the reads were indexed, and by looking
// through them otherwise.
func forOutputs(action plan.Action, parts map[model.Label][]int, from model.Label, do func(plan.Read)) {
	if parts != nil {
		for _, i := range parts[from] {
			do(action.Reads[i])
		}
		return
	}
	for _, read := range action.Reads {
		if read.From == from && !read.All() {
			do(read)
		}
	}
}

// together is what the actions an action needs left, each thing by where
// it sits. What several left in one place, as modules leave their
// programs in one directory, is put together by the grid. It says, as
// clash, what cannot be: which two actions left what, and where. What
// one action left beneath another place it left (a build plugins share
// leaves dist/types beside dist) is held by that place: it is the same
// bytes, and nothing is put inside what is held.
func (runner Runner) together(ctx context.Context, handed []schedule.Handed) (together map[string]execution.Held, clash string, err error) {
	together = map[string]execution.Held{}
	type sitting struct {
		all  []execution.Held
		from []model.Label
	}
	var several map[string]*sitting
	origin := map[string]model.Label{}
	// own are the places only what was handed where it was left, whole,
	// put there: the bytes the action left there.
	own := map[string]bool{}
	for _, each := range handed {
		for at, held := range each.Left {
			there, both := together[at]
			if !both {
				together[at], origin[at], own[at] = held, each.From, !each.Placed
				continue
			}
			own[at] = own[at] && !each.Placed
			if several == nil {
				several = map[string]*sitting{}
			}
			place := several[at]
			if place == nil {
				place = &sitting{all: []execution.Held{there}, from: []model.Label{origin[at]}}
				several[at] = place
			}
			if !slices.Contains(place.all, held) {
				place.all, place.from = append(place.all, held), append(place.from, each.From)
			}
		}
	}
	// What one action left beneath another place it left, however each
	// was handed, is held by that place, where each was handed where it
	// was left, whole, and no other action left something else there.
	for at, from := range origin {
		if place := several[at]; !own[at] || place != nil && len(place.all) > 1 {
			continue
		}
		if heldAbove(origin, own, from, at) {
			delete(together, at)
		}
	}
	places := make([]string, 0, len(several))
	for at, place := range several {
		if len(place.all) > 1 {
			places = append(places, at)
		}
	}
	sort.Strings(places)
	for _, at := range places {
		place := several[at]
		merged, err := runner.Answers.Merge(ctx, place.all)
		var differ *execution.Clash
		if errors.As(err, &differ) {
			return nil, fmt.Sprintf("%s and %s left different things at %s, and one would replace the other", place.from[differ.First], place.from[differ.Second], path.Join(at, differ.Path)), nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("what %s and %s left at %s: %w", place.from[0], place.from[1], at, err)
		}
		together[at] = merged
	}
	// The grid holds a place whole and puts nothing inside it: what is
	// left within another place, and not held by it, is said by who left
	// each, never left for the grid to refuse.
	// Where several are, the first by its place is said.
	var within []string
	for at := range together {
		if _, inside := heldWithin(together, at); inside {
			within = append(within, at)
		}
	}
	if len(within) > 0 {
		sort.Strings(within)
		above, _ := heldWithin(together, within[0])
		return nil, fmt.Sprintf("%s left %s, and what %s left is put within it at %s, inside a place held whole", origin[above], above, origin[within[0]], within[0]), nil
	}
	return together, "", nil
}

// run executes one action of a run, with what the actions it needs left,
// and records what it did. It returns how it ended, what it left, by
// where each thing sits in the workspace, and why it could not be run
// where it could not.
func (runner Runner) run(ctx context.Context, events Events, snapshot *source.Snapshot, held *tools.Provisioner, fixer fix.Runner, wrote *fixed, action plan.Action, handed []schedule.Handed, setupErr error) (buildv1.Outcome, map[string]execution.Held, error) {
	label := action.Label.String()
	if runner.FixOnly != nil {
		runner.Fix = runner.Fix && runner.FixOnly[label]
	}
	events.Started(label)
	if action.InStep != nil {
		return runner.inStep(events, snapshot, action), nil, nil
	}
	if action.IsRefused() {
		return runner.refused(events, action), nil, nil
	}

	started := time.Now()
	// A program is no action of the grid: what it reads is brought to
	// where the daemon is, for whoever run it to start there.
	if action.IsProgram() {
		return runner.deliver(ctx, events, snapshot, action, handed, started)
	}
	// A run that fixes runs the check's fix first, where the checkout
	// is, and writes what it changed: the check then runs over that.
	var proposals []proposal
	// One the run wrote before it started over is not run again: it was
	// worked out from the files as they were, and its check runs over
	// what it wrote.
	if done, was := wrote.of(action, byFix); was {
		proposals = done
	} else if runner.Fix && action.IsCheck() && action.Declared.GetCheck().GetFix() != nil {
		changes, err := fixer.Run(ctx, snapshot, action)
		if err == nil {
			proposals = record(events, action, changes)
			var patched []string
			patched, err = apply(snapshot, action, proposals)
			if len(patched) > 0 {
				events.Patched(action.Repository, patched)
			}
			if err == nil {
				wrote.wrote(action, byFix, proposals)
			}
		}
		if err != nil {
			result := &buildv1.ActionResult{
				Label: label, Entity: events.owner(action), Name: action.Name(),
				Provenance: buildv1.Provenance_PROVENANCE_DAEMON,
				Outcome:    buildv1.Outcome_OUTCOME_ERRORED, Message: err.Error(),
				Duration: durationpb.New(time.Since(started)),
			}
			for _, each := range proposals {
				result.Rewrites = append(result.Rewrites, each.recorded)
			}
			events.Finished(result)
			// A fix handed a tool the grid let go of is told to the run,
			// which starts over (gone), as an action handed one is.
			if errors.Is(err, execution.ErrNotKept) {
				return result.GetOutcome(), nil, err
			}
			return result.GetOutcome(), nil, nil
		}
	}
	var done execution.Result
	var key *stagedKey
	var evidence *stage.Record
	var staged execution.Action
	// answered is whether the grid answered: with what a worker did for
	// this run, or with what it kept. An action that could not be staged,
	// or that the grid did not answer, has no result from anywhere.
	answered := false
	allHanded := handed
	if action.Beside != nil {
		handed = forNeeds(handed, action.Beside.TestNeeds)
	}
	var selected selectedOutputs
	err := setupErr
	if err == nil {
		selected, err = runner.selectOutputs(ctx, snapshot.Tree, action, handed)
	}
	if err == nil {
		key, done, answered, err = runner.reuse(ctx, snapshot, held, action, selected)
		if answered && key.replayable {
			return buildv1.Outcome_OUTCOME_PASSED, events.replay(ctx, "frontseat.action.outputs_reused", action, started, done, key), nil
		}
	}
	var needs map[string]execution.Held
	var clash string
	if err == nil && !answered {
		needs, clash, err = runner.together(ctx, selected.edges)
	}
	// Whether a test ran tests is its runner's report's to say, as its
	// plugin reads it. A failure its report says of what a cache kept is
	// that run's, which may be no run of this action's now (a report a
	// plugin read otherwise then, or a run cut short): the action is run
	// again, fresh, once, and what that run's report says stands.
	var ran tested
	declared := action.Declared.GetSharedFetch().GetDownloads()
	archive := len(declared) == 1 && declared[0].GetFile() != ""
	if err == nil && clash == "" && archive {
		done, err = stage.Archive(ctx, snapshot, action, held, runner.Downloads)
		answered = err == nil
	} else if err == nil && clash == "" {
		var record *cache.Definition
		if answered {
			done.ExitCode = stage.Ended(action, done)
		} else {
			if key != nil {
				evidence, record = new(stage.Record), &key.definition
			} else if runner.Evaluated != nil && action.Declared.GetEvaluate() != nil && canReuse(action) {
				evidence = new(stage.Record)
			}
			staged, err = stage.OfRecording(ctx, snapshot, runner.Excerpts, action, held, runner.Downloads, needs, evidence)
			if key != nil {
				key.environment, key.inputs = evidence.Environment, evidence.Inputs
				key.reads = schedule.NewOutputReads(selected.edges)
			}
		}
		if !answered && err == nil {
			if staged, err = runner.serviceInputs(ctx, snapshot, held, action, allHanded, staged); err == nil {
				for {
					done, err = runner.Answers.ExecuteRecording(ctx, staged, record)
					answered = err == nil
					done.ExitCode = stage.Ended(action, done)
					if answered {
						ran, err = runner.tested(ctx, events, action, done)
					}
					if err != nil || !ran.failed() || !done.Cached || staged.Fresh {
						break
					}
					staged.Fresh = true
				}
			}
		}
	}
	// An action that passed left what it says it writes, or it did not
	// pass: whatever needs it would otherwise run without it.
	var left map[string]execution.Held
	missing := ""
	if err == nil && clash == "" && done.ExitCode == 0 {
		left, missing, err = stage.Left(snapshot.Tree, action, done.Outputs)
	}
	// What a producer generated is what the checkout's copies of it
	// should say: a copy out of step is a rewrite, which a run asked to
	// fix writes, and which otherwise fails the run and says so.
	// What the run wrote of them before it started over is not out of
	// step now, and is still what it wrote (fixed).
	drifted, _ := wrote.of(action, byDrift)
	var unwritten []string
	// What an action that generates source in place changed is what the
	// checkout should say, as what a producer generated is.
	inPlace := action.InPlace() && answered && done.ExitCode == 0
	if err == nil && missing == "" && (len(action.GeneratedSources) > 0 || inPlace) {
		var changes []source.Change
		if inPlace {
			changes, err = runner.inPlace(ctx, snapshot, action, done)
		} else {
			changes, unwritten, err = runner.drift(ctx, snapshot, action, left)
		}
		if err == nil && len(changes) > 0 {
			now := record(events, action, changes)
			if runner.Fix {
				var patched []string
				patched, err = apply(snapshot, action, now)
				if len(patched) > 0 {
					events.Patched(action.Repository, patched)
				}
			}
			drifted = append(drifted, now...)
			if err == nil && runner.Fix {
				wrote.wrote(action, byDrift, drifted)
			}
		}
	}
	// What a check found is its plugin's to say, from what it printed.
	var diagnostics []*typev1.Diagnostic
	var requestOnly bool
	if err == nil && clash == "" && answered && action.IsCheck() && runner.Reporter != nil && runner.Reporter.report != nil {
		diagnostics, requestOnly, err = runner.Reporter.report(ctx, snapshot, action, done.ExitCode, done.Stdout, done.Stderr)
	}
	// What an action exports of what its tool reported is that report's.
	unexported := ""
	if err == nil && clash == "" && missing == "" && done.ExitCode == 0 && !ran.failed() {
		unexported, err = runner.exported(ctx, events, snapshot.Tree, action, done, left)
	}
	result := events.result(ctx, action, label, done, started, answered, archive)
	result.Diagnostics = diagnostics
	for _, each := range proposals {
		result.Rewrites = append(result.Rewrites, each.recorded)
	}
	for _, each := range drifted {
		result.Rewrites = append(result.Rewrites, each.recorded)
	}
	switch {
	case err != nil && !answered && generates(action):
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_ERRORED, notRun(err.Error())
	case err != nil:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_ERRORED, err.Error()
	case clash != "":
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, clash
	case ran.why != "":
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, ran.why
	case missing != "":
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, "it left no "+missing+", which it says it writes"
	case ran.none:
		// The test's runner said it ran no test: nothing to do, which
		// fails nothing.
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_IDLE, "it ran no test, as its runner's report says"
	case done.ExitCode != 0 && generates(action):
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, notRun(exited(done.ExitCode, done.Stderr))
	case done.ExitCode != 0:
		result.Outcome = buildv1.Outcome_OUTCOME_FAILED
	case len(diagnostics) > 0:
		// A check that found something did not pass, whatever it exited
		// with: gofmt -l exits 0 and lists what it would change.
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, "it found what it reports"
		if action.Declared.GetCheck().GetFix() != nil && !runner.Fix {
			result.Message += ": frontseat build --fix puts it right"
		}
	case unexported != "":
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, unexported
	case len(drifted) > 0 && !runner.Fix:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_REWRITTEN, outOfStep(action, drifted)
	case len(drifted) > 0:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_PASSED, wroteGenerated(action, drifted)
	case len(proposals) > 0:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_PASSED, "wrote "+changed(action, proposals)
	default:
		result.Outcome = buildv1.Outcome_OUTCOME_PASSED
	}
	// Preserve a leading warning from a successful check as log text.
	// A plugin's findings and nonzero exits still fail the check above.
	if action.IsCheck() && result.Outcome == buildv1.Outcome_OUTCOME_PASSED && result.Message == "" {
		line, _, _ := bytes.Cut(done.Stderr, []byte("\n"))
		if len(line) <= 4096 && bytes.HasPrefix(line, []byte("warning: ")) {
			result.Message = strings.ToValidUTF8(strings.TrimSuffix(string(line), "\r"), "?")
		}
	}
	// What the checkout leaves out on purpose was neither compared nor
	// written, and is said.
	if len(unwritten) > 0 && (result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED || result.GetOutcome() == buildv1.Outcome_OUTCOME_REWRITTEN) {
		result.Message = strings.TrimPrefix(result.GetMessage()+"; ", "; ") + leftOutOf(action, unwritten)
	}
	applyRule(result, action.Rule(), len(diagnostics) > 0 && err == nil && clash == "" && missing == "" && ran.why == "" && unexported == "" && (done.ExitCode == 0 || (done.ExitCode == 1 && len(action.Declared.GetOutputs()) == 0 && action.Rule().GetCategory() == "format" && len(done.Stderr) == 0)))
	if runner.Packaged != nil && action.IsPackage() && result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED {
		runner.Packaged(action, left)
	}
	if runner.Evaluated != nil && action.Declared.GetEvaluate() != nil {
		var projections plan.ProjectionCheck
		if evidence != nil && evidence.Environment != nil {
			projections = evidence.Inputs.Check(runner.Excerpts)
		}
		runner.Evaluated(action, result, done, left, projections)
	}
	// DICE validates the selection and its inputs. The cache group pins the
	// same exit code and printed bytes. Only a clean report with no further
	// reads can reuse that proof without consulting the plugin again.
	cleanCheck := requestOnly && done.ExitCode == 0 && len(diagnostics) == 0 && result.Message == "" && !result.Violation
	// All actions see the repository's generated regions for input filtering.
	// Only their producers need to compare outputs with the checkout again.
	if key != nil && result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED && err == nil && (!action.IsCheck() || cleanCheck) && !action.IsPublish() && !generates(action) && len(action.Declared.GetExports()) == 0 && action.Declared.GetEvaluate() == nil {
		runner.keys.added()
		key.label = label
		key.replayable = true
		key.left = left
		if len(staged.Inputs) > 0 && (len(action.Declared.GetDepfiles()) > 0 || done.Observation != nil) {
			var compilerCount int
			key.confirmed, compilerCount = runner.confirmedInputs(ctx, action, done, staged.Inputs)
			trace.SpanFromContext(ctx).SetAttributes(attribute.Int("frontseat.action.compiler_inputs", compilerCount), attribute.Int("frontseat.action.confirmed_inputs", len(key.confirmed)))
		}
	}
	events.Finished(result)
	return result.GetOutcome(), left, err
}

// deliver ends a run's build: what the program reads of what other
// actions left is put together and handed to whoever runs it. The
// program itself is not run here, and nothing of it is the grid's.
func (runner Runner) deliver(ctx context.Context, events Events, snapshot *source.Snapshot, action plan.Action, handed []schedule.Handed, started time.Time) (buildv1.Outcome, map[string]execution.Held, error) {
	result := &buildv1.ActionResult{
		Label: action.Label.String(), Entity: events.owner(action), Name: action.Name(),
		Provenance: buildv1.Provenance_PROVENANCE_DAEMON,
	}
	var err error
	var clash string
	if runner.Deliver == nil {
		err = fmt.Errorf("%s is a program, which no build runs", action.Label)
	}
	var needs map[string]execution.Held
	if err == nil {
		var inputs []schedule.Handed
		inputs, err = runner.generated(ctx, snapshot.Tree, action, handed)
		if err == nil {
			needs, clash, err = runner.together(ctx, inputs)
		}
	}
	if err == nil && clash == "" {
		err = runner.Deliver(ctx, action, needs)
	}
	switch {
	case err != nil:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_ERRORED, err.Error()
	case clash != "":
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_FAILED, clash
	default:
		result.Outcome, result.Message = buildv1.Outcome_OUTCOME_PASSED, "brought to where the daemon is"
	}
	result.Duration = durationpb.New(time.Since(started))
	events.Finished(result)
	return result.GetOutcome(), nil, err
}

// heldWithin is the nearest place above at that together holds, and
// whether there is one.
func heldWithin(together map[string]execution.Held, at string) (string, bool) {
	for above := path.Dir(at); above != "." && above != "/"; above = path.Dir(above) {
		if _, held := together[above]; held {
			return above, true
		}
	}
	return "", false
}

// heldAbove reports whether a directory above at is a place the action
// from left, as origin says what left each place first, handed where it
// was left, whole, as own says.
func heldAbove(origin map[string]model.Label, own map[string]bool, from model.Label, at string) bool {
	for above := path.Dir(at); above != "." && above != "/"; above = path.Dir(above) {
		if left, held := origin[above]; held && left == from && own[above] {
			return true
		}
	}
	return false
}

// fixed is what a run asked to fix wrote, by action and by what wrote
// it: kept across the run's attempts, since the snapshot is. A run that
// starts over writes none of it again, and says it wrote it.
type fixed struct {
	mu   sync.Mutex
	done map[wroteBy][]proposal
}

// wroteBy is an action and what of it wrote: its check's fix, or the
// copies of what it generated (drift).
type wroteBy struct {
	label model.Label
	by    int
}

// What of an action writes.
const (
	byFix = iota
	byDrift
)

// wrote keeps what of an action wrote what.
func (f *fixed) wrote(action plan.Action, by int, proposals []proposal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done == nil {
		f.done = map[wroteBy][]proposal{}
	}
	f.done[wroteBy{action.Label, by}] = proposals
}

// of is what of an action wrote, where the run wrote it.
func (f *fixed) of(action plan.Action, by int) ([]proposal, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	done, was := f.done[wroteBy{action.Label, by}]
	return done, was
}

// generates says whether an action generates source: in place, or a
// producer of what a claim says it generates. One that could not be run
// is said so, and never as out of step.
func generates(action plan.Action) bool {
	if action.InPlace() {
		return true
	}
	for _, claim := range action.GeneratedSources {
		if claim.Producer == action.Label {
			return true
		}
	}
	return false
}

// notRun is what is said of a generator that could not be run, and why.
func notRun(why string) string { return "not run, because " + why }

// exited is why a command that exited otherwise than 0 did, in its own
// words: the last line it printed to standard error.
func exited(code int, stderr []byte) string {
	said := fmt.Sprintf("it exited %d", code)
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		said += ": " + strings.ToValidUTF8(last, "?")
	}
	return said
}

// result creates request-owned output and telemetry for both a worker
// response and a cache hit.
func (events Events) result(ctx context.Context, action plan.Action, label string, done execution.Result, started time.Time, answered, archive bool) *buildv1.ActionResult {
	provenance := buildv1.Provenance_PROVENANCE_UNSPECIFIED
	switch {
	case !answered:
	case archive:
		provenance = buildv1.Provenance_PROVENANCE_DAEMON
	case done.Cached:
		provenance = buildv1.Provenance_PROVENANCE_GRID_CACHE
	default:
		provenance = buildv1.Provenance_PROVENANCE_EXECUTED
	}

	result := &buildv1.ActionResult{
		Label:        label,
		Entity:       events.owner(action),
		Name:         action.Name(),
		Provenance:   provenance,
		ExitCode:     int32(done.ExitCode),
		Duration:     durationpb.New(time.Since(started)),
		Stdout:       events.Print(done.Stdout),
		ActionDigest: &buildv1.Digest{Hash: done.Action.Hash, SizeBytes: done.Action.Size},
		Stderr:       events.Print(done.Stderr),
	}
	if archive {
		result.ActionDigest = nil
	}
	if kept := done.Kept; answered && kept != nil {
		result.Kept = &buildv1.KeptResult{Instance: kept.Instance, ActionDigest: &buildv1.Digest{Hash: kept.Action.Hash, SizeBytes: kept.Action.Size}}
	}
	// How long it worked is the worker's to say, too.
	if provenance == buildv1.Provenance_PROVENANCE_EXECUTED {
		result.WorkerTime = durationpb.New(done.Worked)
		if done.Queued != nil {
			result.QueueTime = durationpb.New(*done.Queued)
		}
	}
	// When it started is the worker's to say; one answered from a cache
	// started nowhere.
	if !done.Cached && !done.Started.IsZero() {
		result.StartTime = timestamppb.New(done.Started)
	}
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(attribute.Bool("frontseat.action.cached", done.Cached))
	}
	telemetry.Output(ctx, "stdout", done.Stdout, done.Cached)
	telemetry.Output(ctx, "stderr", done.Stderr, done.Cached)

	return result
}
