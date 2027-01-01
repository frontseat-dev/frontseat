package evaluate

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/plan/plantest"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/internal/testing/testforge"
)

func TestOnlySelectedSharedReadersHoldAnInPlaceGenerator(t *testing.T) {
	generator := plan.Action{
		Label: model.Label{Path: "api", Plugin: "buf", Name: "generate"}, ProjectRoot: "api",
		Declared: &pluginv1.Action{Changes: &pluginv1.Changes{Patterns: []string{"generated.rs"}}},
	}
	shared := func(name, file string) plan.Action {
		return plan.Action{
			Label:    model.Label{Plugin: "cargo", Name: name},
			Declared: &pluginv1.Action{Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}},
			Sources:  []pattern.Group{{Patterns: []string{file}}},
		}
	}
	reader := shared("compile/reader", "api/generated.rs")
	other := shared("compile/other", "api/other.rs")
	indirect := shared("compile/indirect", "sdk/lib.rs")
	indirect.Needs = []model.Label{reader.Label}
	consumer := plan.Action{Label: model.Label{Path: "app", Plugin: "cargo", Name: "compile"}, ProjectRoot: "app", Needs: []model.Label{indirect.Label}}
	root := plan.Action{Label: model.Label{Plugin: "cargo", Name: "compile"}, Needs: []model.Label{other.Label}}
	out := Evaluation{Actions: []plan.Action{generator, reader, other, indirect, consumer, root}}
	if err := out.readersOfInPlace(t.Context(), &counted{files: map[string]string{"api/generated.rs": "generated"}}); err != nil {
		t.Fatal(err)
	}
	for _, selected := range []plan.Action{consumer, root} {
		runs, err := plan.With(out.Actions, []plan.Action{selected})
		if err != nil {
			t.Fatal(err)
		}
		verified, err := plan.Verifying(out.Actions, runs)
		if err != nil {
			t.Fatal(err)
		}
		got := slices.ContainsFunc(verified, func(a plan.Action) bool { return a.Label == generator.Label })
		if got != (selected.Label == consumer.Label) {
			t.Errorf("building %s verified generator = %v", selected.Label, got)
		}
	}
}

// inPlaceAction is an action of a Component's own that generates
// source in place, changing what changes selects.
func inPlaceAction(name, changes string) string {
	return "      " + name + ":\n        command: [sh, -c, \"true\"]\n        inputs: [\"**\"]\n        changes: " + changes + "\n"
}

// withActions is what evaluating the fixture says where api's catalog
// file declares actions of its own.
func (r *readiness) withActions(actions string) error {
	retainedWrite(r.t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    actions:\n"+actions))
	_, err := r.evaluated()
	return err
}

// labelled is the evaluated action of a label.
func labelled(t *testing.T, evaluated Evaluation, label string) plan.Action {
	t.Helper()
	for _, action := range evaluated.Actions {
		if action.Label.String() == label {
			return action
		}
	}
	t.Fatalf("no action %s among %d", label, len(evaluated.Actions))
	return plan.Action{}
}

// Two actions that generate source in place whose patterns could name
// one path are each refused, naming the other, by the build that
// writes (fix) and runs both, and by no other: the evaluation refuses
// neither, and a generate that keeps one of them refuses nothing. What
// changes in place and anything else, or in .git, is refused where it is
// written. The controls: one that leaves the other's directory out
// (!dir/**) is taken, and one whose patterns select within a generated
// directory beneath its project, even one that names it, is taken and
// changes nothing there (Unchangeable).
func TestOverlappingInPlaceProducersAreRefusedOnlyWhereOneRunThatWritesRunsBoth(t *testing.T) {
	r := templated(t)
	for _, c := range []struct{ name, actions, says string }{
		{"one path twice", inPlaceAction("one", "[\"*.txt\"]") + inPlaceAction("two", "[notes.txt]"), "//api:custom.one and //api:custom.two could each change api/notes.txt in place"},
		{"one directory twice", inPlaceAction("one", "[\"**\"]") + inPlaceAction("two", "[\"docs/*.md\"]"), "could each change api/docs in place"},
		{"left out and selected again", inPlaceAction("one", "[\"**\", \"!docs/**\", \"docs/*/x.md\"]") + inPlaceAction("two", "[\"docs/a/**\"]"), "could each change api/docs"},
	} {
		retainedWrite(t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    actions:\n"+c.actions))
		evaluated, err := r.evaluated()
		if err != nil {
			t.Fatalf("%s: %v; want the workspace evaluated", c.name, err)
		}
		one, two := labelled(t, evaluated, "//api:custom.one"), labelled(t, evaluated, "//api:custom.two")
		if one.IsRefused() || two.IsRefused() {
			t.Errorf("%s: evaluated, one refused %v and two %v; want neither, which a build that does not run both is not failed for", c.name, one.Declared.GetRefusal(), two.Declared.GetRefusal())
		}
		_, kept := plan.Writing(plantest.With(t, evaluated.Actions, []plan.Action{one, two}), []plan.Action{one, two})
		for _, action := range kept {
			if !action.IsRefused() || !strings.Contains(action.Declared.GetRefusal().GetMessage(), c.says) {
				t.Errorf("%s: a generate of both: %s refused %v; want it refused saying %q", c.name, action.Label, action.Declared.GetRefusal(), c.says)
			}
		}
		if _, alone := plan.Writing(plantest.With(t, evaluated.Actions, []plan.Action{one}), []plan.Action{one}); len(alone) != 1 || alone[0].IsRefused() {
			t.Errorf("%s: a run that writes one alone kept %v; want it kept and not refused", c.name, alone)
		}
		if read, _, err := plan.Untested(plantest.With(t, evaluated.Actions, []plan.Action{one, two}), []plan.Action{one, two}); err != nil || slices.ContainsFunc(read, plan.Action.IsRefused) {
			t.Errorf("%s: a build that writes nothing refused one of them: %v", c.name, read)
		}
	}
	for _, c := range []struct{ name, actions, says string }{
		{"an output too", "      one:\n        command: [sh, -c, \"true\"]\n        outputs: [out/]\n        changes: [\"**\"]\n", "says what it changes in place and leaves \"out/\""},
		{"git", inPlaceAction("one", "[\".git/**\"]"), "which is in .git or .frontseat"},
	} {
		if err := r.withActions(c.actions); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want it refused saying %q", c.name, err, c.says)
		}
	}
	retainedWrite(t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    actions:\n"+inPlaceAction("one", "[\"**\", \"!docs/**\", \"!gen/go/x/**\"]")+inPlaceAction("two", "[\"docs/*.md\"]")+inPlaceAction("three", "[\"gen/go/x/**\"]")))
	evaluated, err := r.evaluated()
	if err != nil {
		t.Fatalf("one that leaves the other's directory out: %v", err)
	}
	if one := labelled(t, evaluated, "//api:custom.one"); !one.InPlace() || one.IsRefused() || !slices.Equal(one.Unchangeable, []string{"api/gen/go"}) {
		t.Errorf("api's own action: in place %t, unchangeable %v; want api/gen/go, which buf generates", one.InPlace(), one.Unchangeable)
	}
	if three := labelled(t, evaluated, "//api:custom.three"); !slices.Equal(three.Unchangeable, []string{"api/gen/go"}) {
		t.Errorf("an action whose patterns name a generated directory: unchangeable %v; want api/gen/go", three.Unchangeable)
	}
}

// A generator whose files neither its plugin nor the Component that owns
// where it writes says is run in place: a Buf template of a generator the
// plugin does not know, whose template does not say clean. The control:
// the owner saying which files of it are generated makes it a generated
// directory, as it was.
func TestAGeneratorWhoseFilesNobodySaysIsRunInPlace(t *testing.T) {
	r := templated(t)
	retainedWrite(t, r.root, "api/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-docs\n    out: docs\n")
	evaluated, err := r.evaluated()
	if err != nil {
		t.Fatal(err)
	}
	generate := labelled(t, evaluated, "//api:buf.generate")
	if !generate.InPlace() || !slices.Equal(generate.Declared.GetChanges().GetPatterns(), []string{"docs/**"}) || generate.Declared.GetChanges().GetConfiguration() != "api/buf.gen.yaml" || len(generate.Declared.GetOutputs()) != 0 {
		t.Errorf("a generator nobody says the files of: changes %v, outputs %v; want docs/** in place, from api/buf.gen.yaml", generate.Declared.GetChanges(), generate.Declared.GetOutputs())
	}
	if slices.ContainsFunc(evaluated.Generated, func(claim plan.GeneratedSource) bool { return claim.Directory == "api/docs" }) {
		t.Errorf("generated %+v; want api/docs no generated directory", evaluated.Generated)
	}
	if !slices.ContainsFunc(evaluated.Found, func(found plan.Found) bool {
		return found.File == "api/buf.gen.yaml" && slices.Contains(found.Producers, generate.Label)
	}) {
		t.Errorf("found %+v; want api's template generated from in place", evaluated.Found)
	}
	retainedWrite(t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    generated:\n      - directory: docs\n        files: [\"*.md\"]\n"))
	said, err := r.evaluated()
	if err != nil {
		t.Fatal(err)
	}
	if labelled(t, said, "//api:buf.generate").InPlace() || !slices.ContainsFunc(said.Generated, func(claim plan.GeneratedSource) bool { return claim.Directory == "api/docs" }) {
		t.Errorf("a generator whose files its owner says: generated %+v; want api/docs generated, not in place", said.Generated)
	}
}
