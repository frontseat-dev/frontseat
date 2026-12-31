package evaluate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/internal/testing/testforge"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func TestGridRunsOnlyResolvedEvaluationDependencies(t *testing.T) {
	root, _, producer := generatingInto()
	root.Needs = []model.Label{producer.Label}
	roots := []plan.Action{root}
	calls := 0
	grid := Grid(func(_ context.Context, _ Source, selected, requested []plan.Action) map[model.Label]Evaluated {
		calls++
		if len(requested) != 1 || requested[0].Label != root.Label || len(selected) != 2 ||
			selected[0].Label != producer.Label || selected[1].Label != root.Label {
			t.Fatal("expected only the producer followed by its evaluation")
		}
		return nil
	})
	if _, left, err := grid.run(t.Context(), nil, nil, roots, nil); err == nil || calls != 0 ||
		!left[root.Label].Unrun || !errors.Is(left[root.Label].Failed, err) {
		t.Fatalf("missing producer: calls %d, results %v, error %v", calls, left, err)
	}
	actions := []plan.Action{producer, {Label: model.Label{Name: "unrelated"}}}
	if _, _, err := grid.run(t.Context(), nil, actions, roots, nil); err != nil || calls != 1 {
		t.Fatalf("resolved producer: calls %d, error %v", calls, err)
	}
}

func TestReplanningConsumesOnlyAnIdenticalSuccessfulGridBatch(t *testing.T) {
	root, _, producer := generatingInto()
	root.Needs = []model.Label{producer.Label}
	producer.Declared = &pluginv1.Action{Name: "generate"}
	other := plan.Action{Label: model.Label{Path: "other", Plugin: "go", Name: "evaluate"}}
	roots := []plan.Action{root, other}
	for _, test := range []string{"identical", "ordered roots", "binding", "declaration", "fresh", "fresh fetch", "failed", "missing"} {
		t.Run(test, func(t *testing.T) {
			actions := []plan.Action{producer}
			previous := plan.CloneActions(actions)
			request := plan.CloneActions(roots)
			left := map[model.Label]Evaluated{root.Label: evaluatedOf("first"), other.Label: evaluatedOf("second")}
			switch test {
			case "ordered roots":
				slices.Reverse(request)
			case "binding":
				previous[0].WorkspaceFiles = []string{"different.lock"}
			case "declaration":
				previous[0].Declared.Name = "generate/other"
			case "fresh":
				previous[0].Fresh = true
				actions = previous
			case "fresh fetch":
				previous[0].Declared.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{Fresh: true}}
				actions = previous
			case "failed":
				left[other.Label] = Evaluated{Failed: errors.New("failed")}
			case "missing":
				delete(left, other.Label)
			}
			selected, err := plan.With(previous, request)
			if err != nil {
				t.Fatal(err)
			}
			checked := checkedBatch{request, selected, left}
			calls := 0
			grid := Grid(func(context.Context, Source, []plan.Action, []plan.Action) map[model.Label]Evaluated {
				calls++
				return nil
			})
			for i := range 2 {
				_, got, err := grid.run(t.Context(), nil, actions, roots, &checked)
				want := i + 1
				if test == "identical" {
					want--
				}
				if err != nil || (got != nil) != (want == 0) || calls != want {
					t.Fatalf("round %d, calls %d, results %v, error %v", i, calls, got, err)
				}
			}
		})
	}
}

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
	grid := func(ctx context.Context, src Source, selected, evaluations []plan.Action) map[model.Label]Evaluated {
		var labels []string
		for _, action := range selected {
			labels = append(labels, action.Label.String())
		}
		ran = append(ran, labels)
		return (&goListing{}).run(ctx, src, selected, evaluations)
	}
	if _, err := plannedWhole(t.Context(), src, r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil, heldRoot, "", grid); err != nil {
		t.Fatal(err)
	}
	const evaluation, producer = "//api/gen/go:go.evaluate/linux-arm64", "//api:buf.generate"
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
	out, err := evaluate(t.Context(), src, r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil, heldRoot, "")
	if err != nil {
		t.Fatal(err)
	}
	given := readinessAction(t, out.Evaluations, evaluation)
	if len(given.Artifacts) == 0 || !strings.HasPrefix(given.Artifacts[0].Source.Producer.String(), producer) || !slices.Contains(given.Needs, given.Artifacts[0].Source.Producer) {
		t.Errorf("%s is given %+v and needs %v; want what %s generates, and it", evaluation, given.Artifacts, given.Needs, producer)
	}
	control := readinessAction(t, out.Evaluations, "//app:go.evaluate/linux-arm64")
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

func TestAGeneratorCanReadCheckedInSourcesBeforePlanning(t *testing.T) {
	eval, claim, generator := generatingInto()
	key := model.Coordinate{Name: "schema"}
	project := graph.Project{Root: generator.ProjectRoot, Plugin: generator.Label.Plugin, Requires: []graph.Requirement{{Coordinate: key}}}
	generator.Declared = &pluginv1.Action{Inputs: []*pluginv1.Input{pluginhosttest.AllDependencies("deps/{name}")}}
	for _, change := range []string{"checked in", "another repository", "artifact", "generated", "planned", "unresolved transitive requirement", "no requirements", "outside requirement", "evaluation reads through dependency", "prerequisite needs schema", "prerequisite waits for plan"} {
		t.Run(change, func(t *testing.T) {
			provider := graph.Project{Root: "schema", Plugin: "openapi", Provides: []graph.Provide{{Coordinate: key, Sources: []string{"schema.yaml"}}}}
			out := &Evaluation{Actions: []plan.Action{generator}, Evaluations: []plan.Action{eval}, Generated: []plan.GeneratedSource{claim}}
			consumer := project
			switch change {
			case "no requirements":
				consumer.Requires = nil
			case "outside requirement":
				consumer.Requires = []graph.Requirement{{Coordinate: key, Outside: true}}
			case "another repository":
				provider.Repository = "other"
			case "artifact":
				provider.Provides[0].Artifacts = []graph.Produced{{Action: "build", Output: "schema.yaml"}}
			case "generated":
				provider.Provides[0].Generated = []pattern.Selection{{{"schema.yaml"}}}
			case "planned":
				out.Evaluations = append(out.Evaluations, plan.Action{Label: model.Label{Plugin: provider.Plugin}, ProjectRoot: provider.Root})
			case "unresolved transitive requirement":
				provider.Requires = []graph.Requirement{{Coordinate: model.Coordinate{Name: "unknown"}}}
			}
			out.Projects = []graph.Project{consumer, provider}
			switch change {
			case "evaluation reads through dependency":
				source := model.Coordinate{Name: "generated-library"}
				out.Evaluations[0].Sources = nil
				out.Evaluations[0].ProjectRoot = "consumer"
				out.Evaluations[0].Declared = &pluginv1.Action{Inputs: []*pluginv1.Input{pluginhosttest.AllDependencies("deps/{name}")}}
				out.Projects = append(out.Projects,
					graph.Project{Root: "consumer", Plugin: "go", Requires: []graph.Requirement{{Coordinate: source}}},
					graph.Project{Root: "lib", Plugin: "library", Provides: []graph.Provide{{Coordinate: source, Sources: []string{"**"}, Generated: eval.Sources[0].Generated}}})
			case "prerequisite needs schema", "prerequisite waits for plan":
				prepare := generator
				prepare.Label.Name = "prepare"
				if change == "prerequisite waits for plan" {
					prepare.ProjectRoot = "prepare"
					prepare.Label.Path = "prepare"
					out.Projects = append(out.Projects, graph.Project{Root: "prepare", Plugin: prepare.Label.Plugin, Requires: []graph.Requirement{{Coordinate: model.Coordinate{Name: "pending"}}}})
				}
				out.Actions[0].Needs = []model.Label{prepare.Label}
				out.Actions = append(out.Actions, prepare)
			}
			err := handEvaluations(t.Context(), nil, nil, nil, &assembly{}, out)
			switch change {
			case "checked in", "evaluation reads through dependency":
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(out.Evaluations[0].Needs, generator.Label) {
					t.Fatal("evaluation does not need generator")
				}
				h := out.Actions[0].Handed
				if len(h) != 1 || h[0].Root != "schema" || !slices.Contains(h[0].Patterns, "schema.yaml") {
					t.Fatalf("generator handed %+v", h)
				}
			case "no requirements", "outside requirement":
				if err != nil || len(out.Actions[0].Handed) != 0 {
					t.Fatalf("empty handoff: %+v, %v", out.Actions[0].Handed, err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), generator.Label.String()) {
					t.Fatalf("want generator refusal, got %v", err)
				}
			}
		})
	}
}

// An evaluation given the whole of its repository is given each region
// generated in it as its producer left it, where the producer can be
// built before the workspace is planned, as an input set that accepts
// generated source is given it: it needs the producer, and the producer's
// files are placed at the region, from the repository's root. So a Go
// module's listing sees a package another module's generator writes, the
// command line's of the SDK's. A region whose producer cannot be built
// before planning stays left out, as it is of every action given the
// whole repository, and is no refusal; an evaluation not given the whole
// repository is given nothing of a region beyond its own.
func TestAnEvaluationGivenTheWholeRepositoryIsGivenWhatIsGeneratedInItBeforePlanning(t *testing.T) {
	_, claim, producer := generatingInto()
	whole := ofTheWholeRepository()
	alone := plan.Action{Label: model.Label{Path: "app", Plugin: "go", Name: "evaluate/linux-amd64"}, ProjectRoot: "app", Declared: &pluginv1.Action{}}
	out := &Evaluation{Actions: []plan.Action{producer}, Evaluations: []plan.Action{whole, alone}, Generated: []plan.GeneratedSource{claim}}
	if err := generatedBeforePlanning(out); err != nil {
		t.Fatal(err)
	}
	given := out.Evaluations[0]
	if len(given.Artifacts) != 1 || given.Artifacts[0].Source.Producer != producer.Label || given.Artifacts[0].Into != ".." || given.Artifacts[0].Within != "lib/gen" || !given.Artifacts[0].Accepts("x/y.go") || !slices.Contains(given.Needs, producer.Label) {
		t.Errorf("the evaluation given the whole repository is given %+v and needs %v; want what %s generates at lib/gen, from the repository's root, and it", given.Artifacts, given.Needs, producer.Label)
	}
	if err := generatedBeforePlanning(out); err != nil || len(out.Evaluations[0].Artifacts) != 1 {
		t.Errorf("bound again, it is given %+v (%v); want the region once", out.Evaluations[0].Artifacts, err)
	}
	// One bound already at the region by an input set that selects part
	// of it is given the whole of it in that binding's place; one handed
	// elsewhere stays beside it.
	partly := out.Evaluations[0].Artifacts[0]
	partly.Into, partly.Within, partly.Patterns, partly.Generated = "..", "lib/gen", []string{"**/*.go"}, []pattern.Selection{{{"**/*.go"}}}
	elsewhere := partly
	elsewhere.Into, elsewhere.Within = "deps/lib", ""
	out.Evaluations[0].Artifacts = []plan.ArtifactInput{partly, elsewhere}
	if err := generatedBeforePlanning(out); err != nil {
		t.Fatal(err)
	}
	if bound := out.Evaluations[0].Artifacts; len(bound) != 2 || bound[0].Into != "deps/lib" || !bound[1].Accepts("lib/gen/x.txt") {
		t.Errorf("bound partly at the region and elsewhere, it is given %+v; want the one elsewhere and the whole region", bound)
	}
	if control := out.Evaluations[1]; len(control.Artifacts) != 0 || len(control.Needs) != 0 {
		t.Errorf("the control: an evaluation not given the whole repository is given %+v and needs %v", control.Artifacts, control.Needs)
	}
	// A producer no Analyze declared cannot be built before planning:
	// its region stays left out, and nothing is refused.
	out = &Evaluation{Evaluations: []plan.Action{whole}, Generated: []plan.GeneratedSource{claim}}
	out.Evaluations[0].Artifacts, out.Evaluations[0].Needs = nil, nil
	if err := generatedBeforePlanning(out); err != nil || len(out.Evaluations[0].Artifacts) != 0 || len(out.Evaluations[0].Needs) != 0 {
		t.Errorf("a region whose producer cannot be built before planning gave %+v, needs %v, %v; want it left out and nothing refused", out.Evaluations[0].Artifacts, out.Evaluations[0].Needs, err)
	}
}

// An evaluation given the whole of its repository that did not run for
// want of a producer of what is generated in it, which it is given for
// that alone, runs again without it, its region left out as one whose
// producer cannot be built is: a generator that fails fails no
// evaluation of another project. The controls: one that failed of its
// own, and one a producer failed that it is given otherwise too, are
// not run again.
func TestAnEvaluationOfTheWholeRepositoryRunsWithoutAProducerThatFailed(t *testing.T) {
	_, claim, producer := generatingInto()
	whole := ofTheWholeRepository()
	out := &Evaluation{Actions: []plan.Action{producer}, Evaluations: []plan.Action{whole}, Generated: []plan.GeneratedSource{claim}}
	if err := generatedBeforePlanning(out); err != nil {
		t.Fatal(err)
	}
	given := out.Evaluations[0]
	again := withoutFailedProducers([]plan.Action{given}, map[model.Label]Evaluated{given.Label: {Failed: errors.New("it did not run"), Blocked: []model.Label{producer.Label}}})
	if len(again) != 1 || len(again[0].Artifacts) != 0 || slices.Contains(again[0].Needs, producer.Label) || slices.Contains(again[0].ArtifactOnly, producer.Label) {
		t.Fatalf("with %s failed, the evaluation runs again as %+v; want it once, given nothing of it and needing nothing of it", producer.Label, again)
	}
	if len(given.Artifacts) != 1 || !slices.Contains(given.Needs, producer.Label) {
		t.Errorf("what was due is changed: %+v", given)
	}
	// It is held to nothing of the checkout where the producer that
	// failed generates or leaves, and everywhere else as it was.
	stamp := model.Label{Path: "tools", Plugin: "custom", Name: "stamp"}
	held := given
	held.GeneratedSources = []plan.GeneratedSource{claim}
	held.Unexcluded = []pattern.Group{{Directory: ".", Patterns: []string{"**"}}}
	held.Shadowed = []plan.Shadow{{Place: "api/out", By: producer.Label}, {Place: "tools/made", By: stamp}}
	again = withoutFailedProducers([]plan.Action{held}, map[model.Label]Evaluated{given.Label: {Blocked: []model.Label{producer.Label}}})
	if len(again) != 1 {
		t.Fatalf("with %s failed, the held evaluation runs again as %+v", producer.Label, again)
	}
	if want := []plan.Shadow{{Place: "tools/made", By: stamp}}; !slices.Equal(again[0].Shadowed, want) {
		t.Errorf("run again, it is held at %v, want %v", again[0].Shadowed, want)
	}
	if mine := again[0].Unexcluded; len(mine) != 1 || pattern.Within(".", "lib/gen/x.go", mine[0].Patterns) || !pattern.Within(".", "tools/made/x.txt", mine[0].Patterns) {
		t.Errorf("run again, its own source held is %v; want all but the failed producer's region", mine)
	}
	if own := withoutFailedProducers([]plan.Action{given}, map[model.Label]Evaluated{given.Label: {Failed: errors.New("it exited 1")}}); len(own) != 0 {
		t.Errorf("the control: one that failed of its own runs again as %+v", own)
	}
	otherwise := given
	otherwise.Artifacts = append(slices.Clone(given.Artifacts), plan.ArtifactInput{Source: claim, Into: "deps/lib", Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}})
	if bound := withoutFailedProducers([]plan.Action{otherwise}, map[model.Label]Evaluated{given.Label: {Blocked: []model.Label{producer.Label}}}); len(bound) != 0 {
		t.Errorf("the control: one given the producer otherwise too runs again as %+v", bound)
	}
	// One an input set that accepts generated source gave part of the
	// region at its place, which the whole of it then took the place of,
	// needed the producer before: it is not run again without it.
	accepting := whole
	accepting.Artifacts = []plan.ArtifactInput{{Source: claim, Into: "..", Within: "lib/gen", Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}
	accepting.Needs, accepting.ArtifactOnly = []model.Label{producer.Label}, []model.Label{producer.Label}
	out = &Evaluation{Actions: []plan.Action{producer}, Evaluations: []plan.Action{accepting}, Generated: []plan.GeneratedSource{claim}}
	if err := generatedBeforePlanning(out); err != nil {
		t.Fatal(err)
	}
	if widened := out.Evaluations[0]; len(widened.Artifacts) != 1 || !wholly(widened.Artifacts[0]) {
		t.Fatalf("the accepting binding was not widened: %+v", widened.Artifacts)
	}
	if required := withoutFailedProducers(out.Evaluations, map[model.Label]Evaluated{accepting.Label: {Blocked: []model.Label{producer.Label}}}); len(required) != 0 {
		t.Errorf("the control: one an accepting set needed the producer for runs again as %+v", required)
	}
}

// ofTheWholeRepository is an evaluation of the Go module cli given the
// whole of its repository.
func ofTheWholeRepository() plan.Action {
	return plan.Action{
		Label: model.Label{Path: "cli", Plugin: "go", Name: "evaluate/graph/linux-amd64"}, ProjectRoot: "cli",
		Declared: &pluginv1.Action{Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}}},
	}
}
