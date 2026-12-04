package evaluate

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testforge"
)

// An evaluation of a module a generator writes into is given what it
// generates, as the module's actions are, and not the checkout's copy:
// it needs the producer, which runs before it, so that what the go
// command lists of a package written by the generator alone is what was
// generated. The control is a module nothing is generated into, whose
// evaluations need no producer.
func TestAnEvaluationIsGivenWhatIsGeneratedIntoItsModuleAndItsProducerRunsFirst(t *testing.T) {
	root := t.TempDir()
	testforge.GeneratedGo(t, root)
	r := newReadiness(t, root, "go", "buf")
	src := retainedTake(t, &source.Keeper{}, r.root)
	var ran [][]string
	grid := func(ctx context.Context, src Source, universe, evaluations []plan.Action) map[model.Label]Evaluated {
		var labels []string
		for _, action := range plan.With(universe, evaluations) {
			labels = append(labels, action.Label.String())
		}
		ran = append(ran, labels)
		return (&goListing{}).run(ctx, src, universe, evaluations)
	}
	if _, err := plannedWhole(t.Context(), src, r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil, heldRoot, grid); err != nil {
		t.Fatal(err)
	}
	const evaluation, producer = "//api/gen/go:go.evaluate/linux-amd64", "//api:buf.generate"
	found := false
	for _, labels := range ran {
		at := slices.Index(labels, evaluation)
		if at < 0 {
			continue
		}
		found = true
		before := slices.IndexFunc(labels, func(label string) bool { return strings.HasPrefix(label, producer) })
		if before < 0 || before > at {
			t.Errorf("the evaluation was run with %v; want %s run before it", labels, producer)
		}
	}
	if !found {
		t.Fatalf("no round ran %s: %v", evaluation, ran)
	}
	out, err := evaluate(t.Context(), src, r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil, heldRoot)
	if err != nil {
		t.Fatal(err)
	}
	given := readinessAction(t, out.Evaluations, evaluation)
	if len(given.Artifacts) == 0 || !strings.HasPrefix(given.Artifacts[0].Source.Producer.String(), producer) || !slices.Contains(given.Needs, given.Artifacts[0].Source.Producer) {
		t.Errorf("%s is given %+v and needs %v; want what %s generates, and it", evaluation, given.Artifacts, given.Needs, producer)
	}
	control := readinessAction(t, out.Evaluations, "//app:go.evaluate/linux-amd64")
	if len(control.Artifacts) != 0 || len(control.Needs) != 0 {
		t.Errorf("the control: app's evaluation is given %+v and needs %v; want nothing generated", control.Artifacts, control.Needs)
	}
}

// generatingInto is an evaluation of the Go module lib that accepts what
// is generated into it, what the producer generate of the project api
// generates into lib/gen, and the producer.
func generatingInto() (plan.Action, plan.GeneratedSource, plan.Action) {
	producer := plan.Action{Label: model.Label{Path: "api", Plugin: "buf", Name: "generate"}, ProjectRoot: "api"}
	claim := plan.GeneratedSource{ProjectRoot: "api", Directory: "lib/gen", Output: "gen", Producer: producer.Label, Patterns: []string{"**/*.go"}}
	evaluation := plan.Action{
		Label: model.Label{Path: "lib", Plugin: "go", Name: "evaluate/linux-amd64"}, ProjectRoot: "lib",
		Sources: []pattern.Group{{Directory: "lib", Patterns: []string{pattern.All("**")}, Generated: []pattern.Selection{{{pattern.All("**")}}}}},
	}
	return evaluation, claim, producer
}

// What is generated into an evaluation's module is built before the
// workspace is planned, so its producer is held to what can be: an
// action Analyze declared, of a project no evaluation covers, handed
// nothing, and needing nothing that generates source. Each producer that
// is not is refused by name, naming the evaluation and the producer. The
// control is a producer that is, which the evaluation then needs.
func TestAProducerThatCannotBeBuiltBeforePlanningIsRefusedToAnEvaluation(t *testing.T) {
	evaluation, claim, producer := generatingInto()
	other := plan.GeneratedSource{ProjectRoot: "proto", Directory: "proto/gen", Output: "gen", Producer: model.Label{Path: "proto", Plugin: "buf", Name: "generate"}, Patterns: []string{"**/*.go"}}
	for name, c := range map[string]struct {
		change func(out *Evaluation)
		says   string
	}{
		"one no Analyze declared": {func(out *Evaluation) { out.Actions = nil }, "//api:buf.generate leaves, which no action Analyze declared leaves"},
		"one handed what another project provides": {func(out *Evaluation) {
			out.Actions[0].Handed = []plan.Handed{{Root: "proto"}}
		}, "//api:buf.generate leaves, which is handed what another project provides"},
		"one that needs what generates source": {func(out *Evaluation) {
			out.Actions[0].Needs = []model.Label{other.Producer}
			out.Actions = append(out.Actions, plan.Action{Label: other.Producer, ProjectRoot: "proto"})
			out.Generated = append(out.Generated, other)
		}, "//proto:buf.generate leaves, which generates source"},
		"one of a project an evaluation covers": {func(out *Evaluation) {
			out.Evaluations = append(out.Evaluations, plan.Action{Label: model.Label{Path: "api", Plugin: "buf", Name: "evaluate"}, ProjectRoot: "api"})
		}, "an evaluation covers api, whose Plan is still to be made"},
	} {
		t.Run(name, func(t *testing.T) {
			out := &Evaluation{Actions: []plan.Action{producer}, Evaluations: []plan.Action{evaluation}, Generated: []plan.GeneratedSource{claim}}
			c.change(out)
			err := generatedBeforePlanning(out)
			if err == nil || !strings.Contains(err.Error(), "//lib:go.evaluate/linux-amd64 is given what //api:buf.generate generates at lib/gen: "+c.says) {
				t.Errorf("%v, want it refused saying %q", err, c.says)
			}
		})
	}
	out := &Evaluation{Actions: []plan.Action{producer}, Evaluations: []plan.Action{evaluation}, Generated: []plan.GeneratedSource{claim}}
	if err := generatedBeforePlanning(out); err != nil {
		t.Fatalf("the control: %v", err)
	}
	if !slices.Contains(out.Evaluations[0].Needs, producer.Label) || len(out.Evaluations[0].Artifacts) != 1 {
		t.Errorf("the control: the evaluation needs %v and is given %+v; want the producer and what it generates", out.Evaluations[0].Needs, out.Evaluations[0].Artifacts)
	}
}
