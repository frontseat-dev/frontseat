package plain_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// Whoever watches a run sees that it started over, and why: the lines
// above that one are of actions the run has forgotten.
func TestARunThatStartsOverSaysSo(t *testing.T) {
	var out bytes.Buffer
	p := plain.Printer{Out: &out}

	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{
		Label:  "//hello:go.test",
		Reason: "the grid keeps nothing under that digest",
	}}})

	want := "starting over: the grid no longer held what //hello:go.test was handed (the grid keeps nothing under that digest)\n"
	if got := out.String(); got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

func TestAFinishedRunPrintsItsFailureMessage(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}
	message := "platform/gateway/go.mod: the go.mod names no module. Add a module directive."
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE, Failure: message,
	}}}})
	if strings.Count(out.String(), message) != 1 {
		t.Fatalf("failure message was lost or repeated: %q", out.String())
	}
}

// What an action that failed was told, a person is told: its exit code
// says nothing of what it did not leave or what it could not be handed.
func TestAnActionThatFailedSaysWhy(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}

	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//a:b", Outcome: buildv1.Outcome_OUTCOME_FAILED, Message: "//a:c and //a:d left different things at go/bin/e"}}}})
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//a:f", Outcome: buildv1.Outcome_OUTCOME_FAILED, ExitCode: 2}}}})

	if !strings.Contains(out.String(), "//a:c and //a:d left different things at go/bin/e\n") {
		t.Errorf("printed %q", out.String())
	}
	if strings.Count(out.String(), "\n") != 3 {
		t.Errorf("printed %q; want a line for each and one for what the first was told", out.String())
	}
}

// A check's findings and what it would change are printed beneath it,
// each where it is; a run asked to fix says what it wrote.
func TestACheckPrintsWhatItFoundAndWhatItWouldChange(t *testing.T) {
	var out bytes.Buffer
	p := plain.Printer{Out: &out}
	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{
		Label: "//app:go.lint", Outcome: buildv1.Outcome_OUTCOME_FAILED, ExitCode: 1,
		Diagnostics: []*typev1.Diagnostic{{RuleId: "go/vet", Message: "Printf format %d has arg of wrong type", SourceLocation: &typev1.SourceLocation{Path: "app/main.go", Line: 6}}},
	}}}})
	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{
		Label: "//app:catalog.depends-on", Outcome: buildv1.Outcome_OUTCOME_REWRITTEN, Message: "app/catalog-info.yaml says it depends on nothing; it should say it depends on component:default/api, which is what the source says: frontseat build --fix writes it",
	}}}})
	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{
		Label: "//:custom.tidy", Outcome: buildv1.Outcome_OUTCOME_PASSED, Message: "wrote gone.txt",
		Rewrites: []*buildv1.Rewrite{{Location: &typev1.SourceLocation{Path: "gone.txt"}, Kind: buildv1.Rewrite_KIND_DELETE, Applied: true}},
	}}}})
	for _, want := range []string{
		"FAILED  //app:go.lint  exit 1",
		"        app/main.go:6  go/vet  Printf format %d has arg of wrong type",
		"REWRITE //app:catalog.depends-on",
		"        app/catalog-info.yaml says it depends on nothing;",
		"        deleted gone.txt",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("printed:\n%s\nwant a line holding %q", out.String(), want)
		}
	}
}

// An action that had nothing to do is said so, with why, and a run says
// how many had none: a test that was not run is seen not to have been.
func TestAnActionWithNothingToDoIsSaidAndCounted(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{
		Label: "//hello:go.test/tagged", Outcome: buildv1.Outcome_OUTCOME_IDLE, Message: "not run: //hello:go.compile-tests left no _tests/0/tagged.test, and it has nothing to do without it",
	}}}})
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_SUCCESS, Counts: &buildv1.Counts{Total: 2, Passed: 1, Idle: 1},
	}}}})
	for _, said := range []string{"idle    //hello:go.test/tagged  not run: //hello:go.compile-tests left no _tests/0/tagged.test", "passed 1, failed 0, errored 0, built 0, skipped 0, idle 1"} {
		if !strings.Contains(out.String(), said) {
			t.Errorf("printed %q, which does not say %q", out.String(), said)
		}
	}
	// The control: a run with none says nothing of them.
	out.Reset()
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_SUCCESS, Counts: &buildv1.Counts{Total: 1, Passed: 1},
	}}}})
	if strings.Contains(out.String(), "idle") {
		t.Errorf("a run with nothing idle printed %q", out.String())
	}
}

// Every line of a run is text a daemon gave as it is shown, not as a
// terminal would act on it: an action's label, why a run started over,
// where a fix wrote and the run's id are each written as the bytes they
// are, as its messages are.
func TestNothingOfARunsLinesIsActedOnByATerminal(t *testing.T) {
	var out bytes.Buffer
	p := plain.Printer{Out: &out}
	label := "//a:go.test\x1b[2J\rpassed  //b:go.test"
	for _, outcome := range []buildv1.Outcome{buildv1.Outcome_OUTCOME_PASSED, buildv1.Outcome_OUTCOME_FAILED, buildv1.Outcome_OUTCOME_IDLE, buildv1.Outcome_OUTCOME_REWRITTEN, buildv1.Outcome_OUTCOME_ERRORED} {
		p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{
			Outcome: outcome, Label: label,
			Rewrites: []*buildv1.Rewrite{{Location: &typev1.SourceLocation{Path: "a.go\x1b]0;owned\x07\nwrote b.go"}}},
		}}}})
	}
	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{Label: label, Reason: "gone\x1b[1A\nrun_9  EXIT_SUCCESS"}}})
	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{Id: "run_1\x1b[2K\rrun_2", ExitCode: buildv1.ExitCode_EXIT_CODE_SUCCESS}}}})
	printed := out.String()
	for _, hidden := range []string{"\x1b", "\x07", "\r"} {
		if strings.Contains(printed, hidden) {
			t.Errorf("what was printed holds %q:\n%q", hidden, printed)
		}
	}
	for _, line := range strings.Split(printed, "\n") {
		for _, forged := range []string{"passed  //b", "wrote b.go", "run_9", "run_2"} {
			if strings.HasPrefix(strings.TrimSpace(line), forged) {
				t.Errorf("a line of the daemon's reads as the printer's: %q", line)
			}
		}
	}
	// The control: what is shown is still there to read, as the bytes it is.
	if !strings.Contains(printed, `//a:go.test\x1b[2J\x0dpassed`) {
		t.Errorf("the label is not shown as what it is:\n%s", printed)
	}
}

// An action that was not run, for what it needed did not pass, is said
// to be skipped, with what stopped it, and never to be in error.
func TestASkippedActionIsSaidToBeSkipped(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}

	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//a:b", Outcome: buildv1.Outcome_OUTCOME_SKIPPED, Message: "not run: //a:c failed"}}}})
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//a:d", Outcome: buildv1.Outcome_OUTCOME_ERRORED, Message: "the grid could not stage it"}}}})

	want := "skipped //a:b  not run: //a:c failed\nERROR   //a:d  the grid could not stage it\n"
	if got := out.String(); got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

// An action the grid answered from what it kept is said to be, so that
// it is not taken for one that ran; and what a build found of the
// workspace as a whole is printed beneath how it ended.
func TestACachedActionAndABuildsFindingsAreSaid(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}

	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//a:b", Outcome: buildv1.Outcome_OUTCOME_PASSED, Provenance: buildv1.Provenance_PROVENANCE_GRID_CACHE}}}})
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode:    buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE,
		Diagnostics: []*typev1.Diagnostic{{RuleId: "catalog/duplicate-entity", Message: "gateway is described twice", SourceLocation: &typev1.SourceLocation{Path: "catalog-info.yaml", Line: 3}}},
	}}}})

	if !strings.Contains(out.String(), "passed  //a:b  0s  cached\n") {
		t.Errorf("printed %q, want the action said to be cached", out.String())
	}
	if !strings.Contains(out.String(), "        catalog-info.yaml:3  catalog/duplicate-entity  gateway is described twice\n") {
		t.Errorf("printed %q, want what the build found", out.String())
	}
}

// The parts of a line that continues are written as the one line they
// are; the control is a line that does not continue, which ends where
// it is written.
func TestThePartsOfALongLineAreWrittenAsOneLine(t *testing.T) {
	var out bytes.Buffer
	p := plain.Printer{Out: &out}
	for _, line := range []*typev1.LogLine{{Text: "a lo", Continues: true}, {Text: "ng li", Continues: true}, {Text: "ne"}, {Text: "next"}} {
		p.Line(line)
	}
	if got := out.String(); got != "a long line\nnext\n" {
		t.Errorf("the parts were written %q", got)
	}
}

// A build that fails by one mistake in the source says it once: its
// failure says where it is and what to do, and the diagnostic beneath
// it, which says no more, is not written again. The control is a
// failure that says less than its diagnostics: each is listed, where it
// is, by its rule, with its help.
func TestAMistakeInTheSourceIsSaidOnce(t *testing.T) {
	var out strings.Builder
	printer := plain.Printer{Out: &out}
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE,
		Failure:  "evaluating: lab/frontseat.yaml:3: it takes no key jobs; a repository lists its plugins under plugins",
		Diagnostics: []*typev1.Diagnostic{{Message: "it takes no key jobs", Help: "a repository lists its plugins under plugins",
			SourceLocation: &typev1.SourceLocation{Repository: "lab", Path: "frontseat.yaml", Line: 3}}},
	}}}})
	if strings.Count(out.String(), "it takes no key jobs") != 1 || strings.Count(out.String(), "lists its plugins") != 1 {
		t.Errorf("printed %q; want the mistake said once", out.String())
	}

	// A mistake that names the rule it broke is written beneath its
	// failure, which says no rule, so that the rule is said.
	out.Reset()
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE,
		Failure:  "evaluating: lab/app/catalog-info.yaml: two descriptors name component:app; give each catalog entity one descriptor",
		Diagnostics: []*typev1.Diagnostic{{RuleId: "catalog/duplicate-entity", Message: "two descriptors name component:app", Help: "give each catalog entity one descriptor",
			SourceLocation: &typev1.SourceLocation{Repository: "lab", Path: "app/catalog-info.yaml"}}},
	}}}})
	if !strings.Contains(out.String(), "catalog/duplicate-entity") {
		t.Errorf("printed %q; want the rule the mistake broke", out.String())
	}

	out.Reset()
	printer.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE,
		Failure:  "the go plugin refused the workspace",
		Diagnostics: []*typev1.Diagnostic{
			{RuleId: "go/invalid-manifest", Message: "the go.mod names no module", Help: "Add a module directive.", SourceLocation: &typev1.SourceLocation{Repository: "lab", Path: "app/go.mod", Line: 1}},
			{RuleId: "go/invalid-manifest", Message: "the go.mod is empty", SourceLocation: &typev1.SourceLocation{Repository: "lab", Path: "lib/go.mod"}},
		},
	}}}})
	for _, want := range []string{
		"        lab/app/go.mod:1  go/invalid-manifest  the go.mod names no module\n",
		"          help: Add a module directive.\n",
		"        lab/lib/go.mod  go/invalid-manifest  the go.mod is empty\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("printed:\n%s\nwant a line holding %q", out.String(), want)
		}
	}
}

// A build ends saying how many of its actions a worker built, as the
// daemon counted them.
func TestABuildSaysHowManyActionsWereBuilt(t *testing.T) {
	var out strings.Builder
	p := plain.Printer{Out: &out}

	p.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		Id: "build_1", ExitCode: buildv1.ExitCode_EXIT_CODE_SUCCESS, Counts: &buildv1.Counts{Passed: 3},
		Cost: &buildv1.Cost{ActionsExecuted: 1},
	}}}})

	want := "build_1  SUCCESS  passed 3, failed 0, errored 0, built 1, skipped 0  in 0s\n"
	if got := out.String(); got != want {
		t.Errorf("ended %q, want %q", got, want)
	}
}

// A plan said in parts is said once, by how many actions the whole has;
// a plan made again after the build started over is said again. The
// control: a plan of one part.
func TestAPlanSaidInPartsIsSaidOnceByItsTotal(t *testing.T) {
	part := func(total int32, labels ...string) *buildv1.BuildEvent {
		planned := &buildv1.BuildEvent_Planned{Total: total}
		for _, label := range labels {
			planned.Actions = append(planned.Actions, &buildv1.BuildEvent_PlannedAction{Label: label})
		}
		return &buildv1.BuildEvent{Event: &buildv1.BuildEvent_Planned_{Planned: planned}}
	}
	startedOver := &buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{Label: "//a:b"}}}
	for name, c := range map[string]struct {
		events []*buildv1.BuildEvent
		want   string
	}{
		"in parts":                  {[]*buildv1.BuildEvent{part(3, "//a:b"), part(3, "//a:c"), part(3, "//a:d")}, "3 actions\n"},
		"the control: one part":     {[]*buildv1.BuildEvent{part(2, "//a:b", "//a:c")}, "2 actions\n"},
		"in parts, and made again":  {[]*buildv1.BuildEvent{part(2, "//a:b"), part(2, "//a:c"), startedOver, part(2, "//a:b"), part(2, "//a:c")}, "2 actions\nstarting over"},
		"started over within parts": {[]*buildv1.BuildEvent{part(2, "//a:b"), startedOver, part(2, "//a:b", "//a:c")}, "2 actions\nstarting over"},
	} {
		var out strings.Builder
		printer := plain.Printer{Out: &out}
		for _, e := range c.events {
			printer.Event(e)
		}
		if got := out.String(); !strings.HasPrefix(got, c.want) || strings.Count(got, "actions\n") != 1+strings.Count(got, "starting over") {
			t.Errorf("%s: printed %q", name, got)
		}
	}
}
