package plain

import (
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/enum"
)

// Shown is text a server gave, as a line may hold it (shown).
func Shown(text string) string { return shown(text) }

// shown is text a daemon gave, as a line may hold it: what moves a
// terminal's cursor, clears its screen or begins a line of its own is
// written as the bytes it is, so that nothing a commit, an action or a
// daemon says can be taken for a line this printer wrote.
func shown(text string) string {
	if strings.IndexFunc(text, hidden) < 0 {
		return text
	}
	var out strings.Builder
	for _, r := range text {
		if hidden(r) {
			fmt.Fprintf(&out, "\\x%02x", r)
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// hidden is a character a terminal acts on and does not show: what
// controls it, and what turns the text around it or stands in it unseen
// (the marks of direction and the characters of no width), by which a
// line can be made to read as another.
func hidden(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0, r == utf8.RuneError:
		return true
	case r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x2069, r == 0xfeff:
		return true
	}
	return false
}

// Printer writes a build's events as lines.
type Printer struct {
	// Out is where the lines go.
	Out io.Writer
	// gathered is how many actions of a plan the parts read so far
	// hold, until they hold the whole plan; none between plans.
	gathered int
}

// Event writes one event. A plan, said in parts, is said once, by how
// many actions its first part says the whole has.
func (p *Printer) Event(e *buildv1.BuildEvent) {
	switch event := e.GetEvent().(type) {
	case *buildv1.BuildEvent_Planned_:
		if p.gathered == 0 {
			fmt.Fprintf(p.Out, "%d actions\n", event.Planned.GetTotal())
		}
		p.gathered += len(event.Planned.GetActions())
		if p.gathered >= int(event.Planned.GetTotal()) {
			p.gathered = 0
		}
	case *buildv1.BuildEvent_ActionFinished_:
		p.Action(event.ActionFinished.GetResult())
	case *buildv1.BuildEvent_StartedOver_:
		p.gathered = 0
		fmt.Fprintf(p.Out, "starting over: the grid no longer held what %s was handed (%s)\n", shown(event.StartedOver.GetLabel()), shown(event.StartedOver.GetReason()))
	case *buildv1.BuildEvent_Finished_:
		p.finished(event.Finished.GetBuild())
	}
}

func warning(result *buildv1.ActionResult) bool {
	return result.GetOutcome() == buildv1.Outcome_OUTCOME_PASSED && (result.GetViolation() || strings.HasPrefix(result.GetMessage(), "warning: "))
}

// Action writes what one action did, as a build's event of it says.
func (p Printer) Action(result *buildv1.ActionResult) {
	took := result.GetDuration().AsDuration().Round(time.Millisecond)
	switch result.GetOutcome() {
	case buildv1.Outcome_OUTCOME_UNSPECIFIED:
		fmt.Fprintf(p.Out, "pending %s\n", shown(result.GetLabel()))
	case buildv1.Outcome_OUTCOME_PASSED:
		if warning(result) {
			fmt.Fprintf(p.Out, "%s  | %s\n", shown(result.GetLabel()), shown(result.GetMessage()))
			break
		}
		// One the grid answered from what it kept is said to be: it did
		// not run for this build.
		cached := ""
		if result.GetProvenance() == buildv1.Provenance_PROVENANCE_GRID_CACHE {
			cached = "  cached"
		}
		fmt.Fprintf(p.Out, "passed  %s  %s%s\n", shown(result.GetLabel()), took, cached)
	case buildv1.Outcome_OUTCOME_FAILED:
		if result.GetViolation() {
			fmt.Fprintf(p.Out, "FAILED  %s  compliance fail  %s\n", shown(result.GetLabel()), took)
		} else {
			fmt.Fprintf(p.Out, "FAILED  %s  exit %d  %s\n", shown(result.GetLabel()), result.GetExitCode(), took)
		}
		// One that failed for what it did not leave or what it was handed
		// says so: its exit code does not.
		if result.GetMessage() != "" {
			fmt.Fprintf(p.Out, "        %s\n", shown(result.GetMessage()))
		}
	case buildv1.Outcome_OUTCOME_IDLE:
		// Not run, having nothing to do: said, so that a test that did
		// not run is seen not to have.
		fmt.Fprintf(p.Out, "idle    %s  %s\n", shown(result.GetLabel()), shown(result.GetMessage()))
	case buildv1.Outcome_OUTCOME_SKIPPED:
		// Not run, for what it needed did not pass: what stopped it is
		// said, and it is no error of its own.
		fmt.Fprintf(p.Out, "skipped %s  %s\n", shown(result.GetLabel()), shown(result.GetMessage()))
	case buildv1.Outcome_OUTCOME_REWRITTEN:
		fmt.Fprintf(p.Out, "REWRITE %s  %s\n", shown(result.GetLabel()), took)
		fmt.Fprintf(p.Out, "        %s\n", shown(result.GetMessage()))
	default:
		fmt.Fprintf(p.Out, "ERROR   %s  %s\n", shown(result.GetLabel()), shown(result.GetMessage()))
	}
	// What a check found, each where it found it; and what it changed,
	// where the run was asked to fix.
	if q := result.GetQueueTime(); result.GetProvenance() == buildv1.Provenance_PROVENANCE_EXECUTED && q.IsValid() && q.AsDuration() >= 0 {
		fmt.Fprintf(p.Out, "        grid queue  %s\n", q.AsDuration().Round(time.Millisecond))
	}
	p.found(result.GetDiagnostics(), result.GetMessage())
	for _, change := range result.GetRewrites() {
		did := map[bool]string{true: "wrote", false: "would write"}[change.GetApplied()]
		switch change.GetKind() {
		case buildv1.Rewrite_KIND_DELETE:
			did = map[bool]string{true: "deleted", false: "would delete"}[change.GetApplied()]
		case buildv1.Rewrite_KIND_CREATE:
			did = map[bool]string{true: "created", false: "would create"}[change.GetApplied()]
		case buildv1.Rewrite_KIND_LINK:
			did = map[bool]string{true: "linked", false: "would link"}[change.GetApplied()]
			fmt.Fprintf(p.Out, "        %s %s to %s\n", did, shown(change.GetLocation().GetPath()), shown(change.GetTarget()))
			continue
		}
		fmt.Fprintf(p.Out, "        %s %s\n", did, shown(change.GetLocation().GetPath()))
	}
}

func (p Printer) finished(build *buildv1.Build) {
	c := build.GetCounts()
	// How many had nothing to do, would rewrite the source, or were
	// never come to is said where any were.
	more := ""
	for _, count := range []struct {
		name string
		n    int32
	}{{"rewritten", c.GetRewritten()}, {"idle", c.GetIdle()}, {"unreached", c.GetUnreached()}} {
		if count.n > 0 {
			more += fmt.Sprintf(", %s %d", count.name, count.n)
		}
	}
	fmt.Fprintf(p.Out, "%s  %s  passed %d, failed %d, errored %d, built %d, skipped %d%s  in %s\n",
		shown(build.GetId()), Ended(build.GetExitCode()), c.GetPassed(), c.GetFailed(), c.GetErrored(), build.GetCost().GetActionsExecuted(), c.GetSkipped(), more,
		build.GetCost().GetWallTime().AsDuration().Round(time.Millisecond))
	p.details(build)
}

func (p Printer) details(build *buildv1.Build) {
	if build.GetFailure() != "" {
		fmt.Fprintln(p.Out, shown(build.GetFailure()))
	}
	p.found(build.GetDiagnostics(), build.GetFailure())
}

// Printed writes what an action that failed printed, beneath the line
// that says it failed: every line, as the action printed it, set in
// behind a bar, which no line of this printer's own begins with, so
// that nothing an action prints is taken for what the printer says of
// it. A tab is written as it is: what a compiler or a test prints is
// set out with them, and one moves nothing but the text after it.
func (p Printer) Printed(lines []*typev1.LogLine) {
	for _, line := range lines {
		parts := strings.Split(line.GetText(), "\t")
		for i, part := range parts {
			parts[i] = shown(part)
		}
		fmt.Fprintf(p.Out, "        | %s\n", strings.Join(parts, "\t"))
	}
}

// Unread says, in the place of what a failed action printed, that it
// could not be read, and why.
func (p Printer) Unread(err error) {
	fmt.Fprintf(p.Out, "        what it printed could not be read: %s\n", shown(err.Error()))
}

// Ended is how a build ended, by Bazel's name for it: SUCCESS, or
// BUILD_FAILURE; empty where it has not.
func Ended(code buildv1.ExitCode) string {
	if code == buildv1.ExitCode_EXIT_CODE_UNSPECIFIED {
		return ""
	}
	return enum.Name(code)
}

// found writes what was found, each where it was found, by the rule
// that found it, and what to do about it; a finding what is said above
// it already says whole (a mistake in the source, which its failure
// says with where it is and what to do, and that names no rule) is not
// written again.
func (p Printer) found(diagnostics []*typev1.Diagnostic, said string) {
	for _, found := range diagnostics {
		at := ""
		if location := found.GetSourceLocation(); location != nil {
			at = path.Join(location.GetRepository(), location.GetPath())
			if location.GetLine() > 0 {
				at = fmt.Sprintf("%s:%d", at, location.GetLine())
			}
		}
		if strings.Contains(said, found.GetMessage()) && strings.Contains(said, at) && strings.Contains(said, found.GetHelp()) && strings.Contains(said, found.GetRuleId()) {
			continue
		}
		parts := make([]string, 0, 3)
		for _, part := range []string{at, found.GetRuleId(), found.GetMessage()} {
			if part != "" {
				parts = append(parts, shown(part))
			}
		}
		fmt.Fprintf(p.Out, "        %s\n", strings.Join(parts, "  "))
		if help := found.GetHelp(); help != "" {
			fmt.Fprintf(p.Out, "          help: %s\n", shown(help))
		}
	}
}
