package plain

import (
	"bytes"
	"fmt"
	"io"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// Display follows a single build. The timer and the event reader serialize
// all writes so a redraw cannot split a diagnostic or a failed action's log.
type Display struct {
	mu                sync.Mutex
	stop, stopped     chan struct{}
	stream            io.Writer
	printer           Printer
	mode, command, id string
	start             time.Time
	size              func() (int, int)
	rows              int
	ended             bool
	progress
}

type progress struct {
	evaluating, executing               time.Time
	checks, violations, findings        int
	planned                             bool
	total, done, cached, daemon, failed int
	active                              map[string]time.Time
	pending                             map[string][]string
	completed                           map[string]time.Time
	plannedAt                           time.Time
	longest                             time.Duration
	slowest                             string
	measured                            int
	meanQueue                           float64
	maxQueue                            time.Duration
	queuedLabel                         string
}

// Follow starts a display. In JSON mode the printer writes failure logs
// separately so the stream contains only complete BuildEvent messages.
func Follow(stream io.Writer, printer Printer, command, id, mode string, size func() (int, int)) *Display {
	d := &Display{stream: stream, printer: printer, command: command, id: shown(id), mode: mode, start: time.Now(), size: size}
	if mode != "auto" && mode != "plain" {
		return d
	}
	const heartbeat = 15 * time.Second
	interval := heartbeat
	if w, h := size(); mode == "auto" && w >= 48 && h >= 5 {
		d.mode = "live"
		interval = 250 * time.Millisecond
	} else {
		d.mode = "plain"
	}
	d.stop = make(chan struct{})
	d.stopped = make(chan struct{})
	d.refresh(d.start)
	go func() {
		defer close(d.stopped)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-d.stop:
				return
			case <-tick.C:
				d.mu.Lock()
				if d.mode == "plain" && interval != heartbeat {
					interval = heartbeat
					tick.Reset(interval)
				} else if !d.ended {
					d.refresh(time.Now())
				}
				d.mu.Unlock()
			}
		}
	}()
	return d
}

// Close joins the timer on every exit, including interruption and a broken stream.
func (d *Display) Close() {
	if d.stop != nil {
		close(d.stop)
		<-d.stopped
	}
	d.clear()
}

// readyAt uses the daemon's clock for both ends of the wait. It starts
// when the last prerequisite finished, or when the whole plan was sent.
func (p *progress) readyAt(needs []string) (time.Time, bool) {
	at := p.plannedAt
	for _, label := range needs {
		end, ok := p.completed[label]
		if !ok {
			return time.Time{}, false
		}
		if end.IsZero() {
			at = time.Time{}
		} else if !at.IsZero() && end.After(at) {
			at = end
		}
	}
	return at, true
}

// Event handles one build event. A restart discards the previous plan.
func (d *Display) Event(e *buildv1.BuildEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.mode {
	case "verbose":
		d.printer.Event(e)
		return nil
	case "json":
		if r := e.GetActionFinished().GetResult(); r.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED {
			d.printer.Action(r)
		}
		line, err := protojson.Marshal(e)
		if err != nil {
			return err
		}
		_, err = d.stream.Write(append(safeJSON(line), '\n'))
		return err
	}
	switch event := e.GetEvent().(type) {
	case *buildv1.BuildEvent_StageChanged_:
		switch event.StageChanged.GetStage() {
		case buildv1.Build_STAGE_EVALUATING:
			d.evaluating, d.executing = eventTime(e), time.Time{}
		case buildv1.Build_STAGE_EXECUTING:
			d.executing = eventTime(e)
		}
	case *buildv1.BuildEvent_StartedOver_:
		d.clear()
		d.progress = progress{evaluating: d.evaluating, executing: d.executing}
		d.printer.Event(e)
	case *buildv1.BuildEvent_Planned_:
		if d.mode == "quiet" {
			return nil
		}
		if d.pending == nil {
			d.total = int(event.Planned.GetTotal())
			d.pending = make(map[string][]string)
			d.completed = make(map[string]time.Time)
		}
		for _, action := range event.Planned.GetActions() {
			d.pending[action.GetLabel()] = action.GetNeeds()
		}
		if !d.planned && len(d.pending) == d.total {
			d.planned = true
			d.plannedAt = eventTime(e)
			d.refresh(time.Now())
		}
	case *buildv1.BuildEvent_ActionStarted_:
		if d.mode == "quiet" {
			return nil
		}
		label := event.ActionStarted.GetLabel()
		at := eventTime(e)
		if needs, ok := d.pending[label]; ok {
			if ready, ok := d.readyAt(needs); ok && !ready.IsZero() && at.Sub(ready) > d.longest {
				d.longest, d.slowest = at.Sub(ready), label
			}
			delete(d.pending, label)
		}
		if d.active == nil {
			d.active = make(map[string]time.Time)
		}
		if at.IsZero() {
			at = time.Now()
		}
		d.active[label] = at
	case *buildv1.BuildEvent_ActionFinished_:
		r := event.ActionFinished.GetResult()
		if r.GetRule() != nil {
			d.checks++
			d.findings += len(r.GetDiagnostics())
			if r.GetViolation() {
				d.violations++
			}
		}
		delete(d.active, r.GetLabel())
		delete(d.pending, r.GetLabel())
		// Only outcomes the scheduler accepts release dependent actions.
		switch r.GetOutcome() {
		case buildv1.Outcome_OUTCOME_PASSED, buildv1.Outcome_OUTCOME_REWRITTEN, buildv1.Outcome_OUTCOME_IDLE:
			if d.completed != nil {
				d.completed[r.GetLabel()] = eventTime(e)
			}
		}
		d.done++
		switch r.GetProvenance() {
		case buildv1.Provenance_PROVENANCE_EXECUTED:
			if q := r.GetQueueTime(); q.IsValid() && q.AsDuration() >= 0 {
				wait := q.AsDuration()
				d.measured++
				d.meanQueue += (float64(wait) - d.meanQueue) / float64(d.measured)
				if d.measured == 1 || wait > d.maxQueue {
					d.maxQueue, d.queuedLabel = wait, r.GetLabel()
				}
			}
		case buildv1.Provenance_PROVENANCE_GRID_CACHE:
			d.cached++
		case buildv1.Provenance_PROVENANCE_DAEMON:
			d.daemon++
		}
		switch r.GetOutcome() {
		case buildv1.Outcome_OUTCOME_FAILED, buildv1.Outcome_OUTCOME_ERRORED:
			d.failed++
		case buildv1.Outcome_OUTCOME_IDLE:
			if d.command == "test" && d.mode != "quiet" {
				break
			}
			fallthrough
		case buildv1.Outcome_OUTCOME_PASSED, buildv1.Outcome_OUTCOME_SKIPPED:
			if len(r.GetDiagnostics()) == 0 && len(r.GetRewrites()) == 0 && !warning(r) {
				return nil
			}
		}
		d.clear()
		d.printer.Action(r)
	case *buildv1.BuildEvent_Finished_:
		d.ended = true
		d.clear()
		d.summary(event.Finished.GetBuild())
	}
	return nil
}

// Logs leaves the whole failure in scrollback, even after later redraws.
func (d *Display) Logs(lines []*typev1.LogLine, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.clear()
	d.printer.Printed(lines)
	if err != nil {
		d.printer.Unread(err)
	}
}

func (d *Display) summary(b *buildv1.Build) {
	c := b.GetCounts()
	cost := b.GetCost()
	status := Ended(b.GetExitCode())
	if d.mode == "live" {
		color := "\x1b[1;31m"
		if b.GetExitCode() == buildv1.ExitCode_EXIT_CODE_SUCCESS {
			color = "\x1b[1;32m"
		}
		status = color + status + "\x1b[0m"
	}
	fmt.Fprintf(d.stream, "%s  %s  %s  in %s\n", d.id, status, d.command, cost.GetWallTime().AsDuration().Round(time.Millisecond))
	fmt.Fprintf(d.stream, "  %d passed   %d failed   %d errored   %d skipped\n", c.GetPassed(), c.GetFailed(), c.GetErrored(), c.GetSkipped())
	if end := b.GetEndTime(); (d.mode == "plain" || d.mode == "live") && end.IsValid() &&
		!d.evaluating.IsZero() && !d.executing.Before(d.evaluating) && !end.AsTime().Before(d.executing) {
		fmt.Fprintf(d.stream, "  Evaluation %s   execution %s\n", d.executing.Sub(d.evaluating).Round(time.Millisecond), end.AsTime().Sub(d.executing).Round(time.Millisecond))
	}
	fmt.Fprintf(d.stream, "  %d executed   %d grid cache   %d daemon\n", cost.GetActionsExecuted(), d.cached, d.daemon)
	if d.checks > 0 {
		fmt.Fprintf(d.stream, "  Rules checked %d   violations %d   diagnostics %d\n", d.checks, d.violations, d.findings)
	}
	if c.GetIdle()+c.GetRewritten()+c.GetUnreached() > 0 {
		fmt.Fprintf(d.stream, "  %d idle   %d rewritten   %d unreached\n", c.GetIdle(), c.GetRewritten(), c.GetUnreached())
	}
	if work, wall := cost.GetWorkerTime().AsDuration(), cost.GetWallTime().AsDuration(); work > 0 && wall > 0 {
		fmt.Fprintf(d.stream, "  %s worker time   %.2f workers on average\n", work.Round(time.Millisecond), float64(work)/float64(wall))
	}
	if d.longest >= time.Second {
		fmt.Fprintf(d.stream, "  Longest wait  %s before dispatch  %s\n", d.longest.Round(time.Millisecond), shown(d.slowest))
	}
	if d.measured > 0 {
		fmt.Fprintf(d.stream, "  %s  %s\n", d.queueLine(), shown(d.queuedLabel))
	}
	d.printer.details(b)
}

func (p *progress) queueLine() string {
	if p.measured == 1 {
		return fmt.Sprintf("Grid queue  %s for 1 action", p.maxQueue.Round(time.Millisecond))
	}
	// The largest duration rounds up to 2^63 as a float.
	average := p.maxQueue
	if p.meanQueue < float64(p.maxQueue) {
		average = time.Duration(p.meanQueue)
	}
	return fmt.Sprintf("Grid queue  %s average over %d actions   %s longest", average.Round(time.Millisecond), p.measured, p.maxQueue.Round(time.Millisecond))
}

// safeJSON escapes direction and control marks that protobuf JSON leaves
// literal. Each hidden rune is in the BMP and round-trips as one JSON escape.
func safeJSON(line []byte) []byte {
	if bytes.IndexFunc(line, hidden) < 0 {
		return line
	}
	var b bytes.Buffer
	for _, r := range string(line) {
		if hidden(r) {
			fmt.Fprintf(&b, "\\u%04x", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.Bytes()
}

func eventTime(e *buildv1.BuildEvent) time.Time {
	if e.GetTime().IsValid() {
		return e.GetTime().AsTime()
	}
	return time.Time{}
}
