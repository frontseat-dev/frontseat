package service

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/common/vcs"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// declaredIn is an action of a project of services, of the kind given,
// needing the actions named.
func declaredIn(root, name string, kind *pluginv1.Action, needs ...string) plan.Action {
	action := plan.Action{Label: model.Label{Path: "services/" + root, Plugin: "go", Name: name}, Repository: "services", ProjectRoot: root, Declared: &pluginv1.Action{Name: name}}
	switch {
	case kind == nil:
	case kind.GetTest() != nil:
		action.Declared.Kind = &pluginv1.Action_Test{Test: kind.GetTest()}
	case kind.GetCheck() != nil:
		action.Declared.Kind = &pluginv1.Action_Check{Check: kind.GetCheck()}
	}
	for _, need := range needs {
		label, err := model.ParseLabel(need)
		if err != nil {
			panic(err)
		}
		action.Needs = append(action.Needs, label)
	}
	action.Sources = []pattern.Group{{Directory: root, Patterns: []string{"**/*.go"}}}
	return action
}

func releasable(name string) entity.Ref {
	return entity.Ref{Kind: "component", Namespace: "default", Name: name}
}

// What a production build ships is made of what is built and is no test
// and no check, nor what only tests and checks need; a unit requires
// the entities whose projects that needs, through projects no entity
// owns, and its closure is all of it.
func TestWhatAReleaseIsBuiltFromIsWhatItShipsNeedsAndNotWhatOnlyItsTestsDo(t *testing.T) {
	test, check := &pluginv1.Action{Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}, &pluginv1.Action{Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{}}}
	evaluated := evaluate.Evaluation{
		Entities: []record.Located{{Ref: releasable("kiosk"), Repository: "services", Root: "kiosk"}, {Ref: releasable("greet"), Repository: "services", Root: "greet"}, {Ref: releasable("tested"), Repository: "services", Root: "tested"}},
		Actions: []plan.Action{
			declaredIn("kiosk", "link", nil, "//services/kiosk:go.compile"),
			declaredIn("kiosk", "compile", nil, "//services/shared:go.compile"),
			// shared is no entity's: kiosk requires what it needs.
			declaredIn("shared", "compile", nil, "//services/greet:go.compile"),
			declaredIn("greet", "compile", nil),
			// What only greet's test and vet need is not what ships.
			declaredIn("greet", "compile-test", nil, "//services/tested:go.compile"),
			declaredIn("greet", "test", test, "//services/greet:go.compile-test"),
			declaredIn("greet", "vet-dependencies", nil),
			declaredIn("greet", "vet", check, "//services/greet:go.vet-dependencies"),
			declaredIn("tested", "compile", nil),
		},
	}
	produced := productionOf(evaluated)
	var shipped []string
	for _, action := range produced.actions["services/greet"] {
		shipped = append(shipped, action.Label.Name)
	}
	if !slices.Equal(shipped, []string{"compile"}) {
		t.Errorf("what greet ships is made by %v", shipped)
	}
	if got := produced.requires()[releasable("kiosk")]; !slices.Equal(got, []entity.Ref{releasable("greet")}) {
		t.Errorf("kiosk requires %v", got)
	}
	if got := produced.requires()[releasable("greet")]; len(got) != 0 {
		t.Errorf("greet requires %v, which only its tests need", got)
	}
	if got := produced.closure([]entity.Ref{releasable("kiosk")}); !slices.Equal(got, []string{"services/greet", "services/kiosk", "services/shared"}) {
		t.Errorf("kiosk's closure is %v", got)
	}
	// What a place is given is its own: a file it selects changes it,
	// and one it does not select does not.
	files := func(source string) func(string) []vcs.File {
		return func(string) []vcs.File {
			return []vcs.File{{Path: "greet/README.md", Mode: "100644", Object: source}, {Path: "greet/greet.go", Mode: "100644", Object: "a"}}
		}
	}
	one, err := produced.inputs("services/greet", files("x"))
	if err != nil {
		t.Fatal(err)
	}
	if other, _ := produced.inputs("services/greet", files("y")); other != one {
		t.Error("a file no action is given changed what greet is built from")
	}
	// What sorts between a directory and what is within it, as greet-x
	// and greet.go do between greet and greet/, hides nothing within it.
	between := func(string) []vcs.File {
		return []vcs.File{{Path: "greet-x/a.go", Mode: "100644", Object: "c"}, {Path: "greet.go", Mode: "100644", Object: "c"}, {Path: "greet/greet.go", Mode: "100644", Object: "a"}}
	}
	if other, _ := produced.inputs("services/greet", between); other != one {
		t.Error("files beside greet's directory changed what greet is built from, or hid what is within it")
	}
	changed := func(string) []vcs.File { return []vcs.File{{Path: "greet/greet.go", Mode: "100644", Object: "b"}} }
	if other, _ := produced.inputs("services/greet", changed); other == one {
		t.Error("the control: a file greet is given changed, and what it is built from did not")
	}
}

// A shared action (a fetch, the standard library's build) is no
// entity's: an entity at the repository's root does not own it, so
// needing it requires no one, and what it is given is an input of each
// place that needs it. The control is a root entity's own action, which
// what needs it does require.
func TestASharedActionIsRequiredOfNoOne(t *testing.T) {
	shared := plan.Action{Label: model.Label{Path: "services", Plugin: "go", Name: "std"}, Repository: "services", Declared: &pluginv1.Action{Name: "std", Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}}, Sources: []pattern.Group{{Directory: "", Patterns: []string{"go.work"}}}}
	evaluated := evaluate.Evaluation{
		Entities: []record.Located{{Ref: releasable("app"), Repository: "services", Root: ""}, {Ref: releasable("lib"), Repository: "services", Root: "lib"}},
		Actions: []plan.Action{
			shared,
			declaredIn("lib", "compile", nil, "//services:go.std"),
			{Label: model.Label{Path: "services", Plugin: "go", Name: "link"}, Repository: "services", Declared: &pluginv1.Action{Name: "link"}, Needs: []model.Label{{Path: "services/lib", Plugin: "go", Name: "compile"}}},
		},
	}
	produced := productionOf(evaluated)
	if got := produced.requires()[releasable("lib")]; len(got) != 0 {
		t.Errorf("lib, needing what is shared, requires %v", got)
	}
	if got := produced.requires()[releasable("app")]; !slices.Equal(got, []entity.Ref{releasable("lib")}) {
		t.Errorf("the control: app requires %v", got)
	}
	one, _ := produced.inputs("services/lib", func(string) []vcs.File { return []vcs.File{{Path: "go.work", Mode: "100644", Object: "a"}} })
	other, _ := produced.inputs("services/lib", func(string) []vcs.File { return []vcs.File{{Path: "go.work", Mode: "100644", Object: "b"}} })
	if one == other {
		t.Error("what the shared action lib needs is given changed, and what lib is built from did not")
	}
}

func TestReleaseInputsFollowSharedBuildsTransitively(t *testing.T) {
	shared := func(name string, needs ...model.Label) plan.Action {
		return plan.Action{
			Label:      model.Label{Path: "services", Plugin: "go", Name: name},
			Repository: "services", Needs: needs,
			Declared: &pluginv1.Action{Name: name, Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}},
		}
	}
	base := shared("compile/base")
	base.Sources = []pattern.Group{{Patterns: []string{"sdk/lib.go"}, Committed: true}}
	left, right := shared("compile/left", base.Label), shared("compile/right", base.Label)
	produced := productionOf(evaluate.Evaluation{Actions: []plan.Action{
		base, left, right,
		declaredIn("one", "compile", nil, left.Label.String(), right.Label.String()),
		declaredIn("two", "compile", nil, left.Label.String()),
		declaredIn("other", "compile", nil),
	}})
	for at, count := range map[string]int{"services/one": 3, "services/two": 2, "services/other": 0} {
		if got := len(produced.shared[at]); got != count {
			t.Errorf("%s has %d shared inputs, want %d", at, got, count)
		}
		fingerprint := func(object string) string {
			digest, err := produced.inputs(at, func(string) []vcs.File {
				return []vcs.File{{Path: "sdk/lib.go", Mode: "100644", Object: object}}
			})
			if err != nil {
				t.Fatal(err)
			}
			return digest
		}
		if changed := fingerprint("a") != fingerprint("b"); changed != (count > 0) {
			t.Errorf("%s fingerprint changed on sdk/lib.go edit = %t", at, changed)
		}
	}
}

// What differs is said by its cause: a requirement whose own inputs
// differ is named, though the unit is handed them too; a requirement the
// unit gained, as itself, is the unit's own change, and names none.
func TestWhatDiffersIsSaidByItsCause(t *testing.T) {
	entities := []record.Located{{Ref: releasable("b"), Repository: "services", Root: "b"}, {Ref: releasable("d"), Repository: "services", Root: "d"}}
	handed := func(needs bool) evaluate.Evaluation {
		b := declaredIn("b", "compile", nil)
		if needs {
			b.Needs = []model.Label{{Path: "services/d", Plugin: "go", Name: "compile"}}
			b.Handed = []plan.Handed{{Repository: "services", Root: "d", Patterns: []string{"**/*.go"}}}
		}
		return evaluate.Evaluation{Entities: entities, Actions: []plan.Action{b, declaredIn("d", "compile", nil)}}
	}
	files := func(d string) func(string) []vcs.File {
		return func(string) []vcs.File {
			return []vcs.File{{Path: "b/b.go", Mode: "100644", Object: "b"}, {Path: "d/d.go", Mode: "100644", Object: d}}
		}
	}
	b := []entity.Ref{releasable("b")}
	then, now := productionOf(handed(true)), productionOf(handed(true))
	said, on, err := compared(then, now, then.closure(b), now.closure(b), b, files("1"), files("2"), "b/v1.0.0")
	if err != nil || on != releasable("d") {
		t.Errorf("d changed, and b is said to differ by %q, on %v, %v", said, on, err)
	}
	if said, _, _ := compared(then, now, then.closure(b), now.closure(b), b, files("1"), files("1"), "b/v1.0.0"); said != "" {
		t.Errorf("nothing changed, and b is said to differ by %q", said)
	}
	// d is there on both sides unchanged; b now requires it.
	before := productionOf(handed(false))
	said, on, err = compared(before, now, before.closure(b), now.closure(b), b, files("1"), files("1"), "b/v1.0.0")
	if err != nil || said == "" || on != (entity.Ref{}) {
		t.Errorf("b gained d, and is said to differ by %q, on %v, %v", said, on, err)
	}
}
