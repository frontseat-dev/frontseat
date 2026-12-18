package build

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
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
