package plan

import "github.com/frontseat-dev/frontseat/build/engine/pattern"

import (
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"slices"
	"testing"
)

func TestGeneratedRootAuthorityCannotOverlapChild(t *testing.T) {
	for _, root := range []string{".", "root"} {
		t.Run(root, func(t *testing.T) {
			producer := model.Label{Path: "producer", Plugin: "fixture", Name: "generate"}
			childProducer := model.Label{Path: "other", Plugin: "fixture", Name: "generate"}
			child := "child"
			if root != "." {
				child = "root/child"
			}
			actions := []Action{{Label: producer}, {Label: childProducer},
				{Label: model.Label{Path: root, Plugin: "go", Name: "compile"}, ProjectRoot: root, Sources: []pattern.Group{{Directory: root, Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}},
				{Label: model.Label{Path: child, Plugin: "go", Name: "compile"}, ProjectRoot: child, Sources: []pattern.Group{{Directory: child, Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}},
			}
			claims := []GeneratedSource{{Producer: producer, Directory: root, Output: "out/", Patterns: []string{"**/*.go"}}, {Producer: childProducer, Directory: child, Output: "out/", Patterns: []string{"**/*.go"}}}
			if err := BindGenerated(actions, claims); err == nil {
				t.Fatal("accepted overlapping root and child generated authority")
			}
		})
	}
	t.Run("separate directories control", func(t *testing.T) {
		a := model.Label{Path: "p", Plugin: "x", Name: "a"}
		b := model.Label{Path: "p", Plugin: "x", Name: "b"}
		actions := []Action{{Label: a}, {Label: b}, {Label: model.Label{Path: "one", Plugin: "go", Name: "compile"}, ProjectRoot: "one", Sources: []pattern.Group{{Directory: "one", Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}}, {Label: model.Label{Path: "two", Plugin: "go", Name: "compile"}, ProjectRoot: "two", Sources: []pattern.Group{{Directory: "two", Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}}}
		if err := BindGenerated(actions, []GeneratedSource{{Producer: a, Directory: "one", Output: "out/", Patterns: []string{"**/*.go"}}, {Producer: b, Directory: "two", Output: "out/", Patterns: []string{"**/*.go"}}}); err != nil {
			t.Fatal(err)
		}
	})
}

// A claim beneath a module's root binds to that module and to what is
// handed it, its files placed where the claim is in it; a module nearer
// the repository's root that leaves the module out of what it selects,
// as the Go plugin leaves out a nested module, and a neighbour whose name
// begins as the module's, are not bound; a claim that only holds a root,
// never beneath one, binds nothing.
func TestAGeneratedClaimBindsToEachRootThatTakesIt(t *testing.T) {
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate/lib"}
	module := func(root string, nested ...string) Action {
		patterns := []string{"**/*.go"}
		for _, each := range nested {
			patterns = append(patterns, "!"+each+"/**")
		}
		return Action{Label: model.Label{Path: root, Plugin: "go", Name: "compile"}, ProjectRoot: root, Sources: []pattern.Group{{Directory: root, Patterns: patterns, Generated: []pattern.Selection{{patterns}}}}}
	}
	selected := []pattern.Selection{{{"**/*.go"}}}
	actions := []Action{{Label: producer}, module(".", "lib", "libx", "app"), module("lib"), module("libx"),
		{Label: model.Label{Path: "app", Plugin: "go", Name: "compile"}, ProjectRoot: "app", Handed: []Handed{{Root: "lib", Into: ".frontseat/go/lib", Patterns: []string{"**/*.go"}, Generated: selected}}}}
	claim := GeneratedSource{Producer: producer, ProjectRoot: "api", Directory: "lib/gen", Output: ".gen-lib/lib/gen/", Patterns: []string{"**/*.pb.go"}}
	if err := BindGenerated(actions, []GeneratedSource{claim}); err != nil {
		t.Fatal(err)
	}
	for _, each := range actions[1:] {
		bound := len(each.Artifacts) > 0
		switch each.Label.Path {
		case "lib":
			if !bound || each.Artifacts[0].Within != "gen" || each.Artifacts[0].Into != "." || !slices.Contains(each.Needs, producer) {
				t.Errorf("lib is bound %+v, needs %v", each.Artifacts, each.Needs)
			}
		case "app":
			if !bound || each.Artifacts[0].Within != "gen" || each.Artifacts[0].Into != ".frontseat/go/lib" {
				t.Errorf("app is bound %+v", each.Artifacts)
			}
		default:
			if bound || slices.Contains(each.Needs, producer) {
				t.Errorf("%s is bound %+v, needs %v", each.Label, each.Artifacts, each.Needs)
			}
		}
	}
	// A root beneath the claim does not hold it, and is not bound.
	inner := []Action{{Label: producer}, module("lib/gen/inner")}
	if err := BindGenerated(inner, []GeneratedSource{claim}); err != nil || len(inner[1].Artifacts) != 0 {
		t.Fatalf("a claim bound to a root beneath it: %v, %+v", err, inner[1].Artifacts)
	}
	// Where a root is the claim's directory, it is bound, and a module
	// that leaves it out is not.
	exact := []Action{{Label: producer}, module("lib", "gen"), module("lib/gen")}
	if err := BindGenerated(exact, []GeneratedSource{claim}); err != nil {
		t.Fatal(err)
	}
	if len(exact[1].Artifacts) != 0 || len(exact[2].Artifacts) != 1 || exact[2].Artifacts[0].Within != "" {
		t.Fatalf("lib %+v, lib/gen %+v", exact[1].Artifacts, exact[2].Artifacts)
	}
}

// A claim in a package of a JavaScript workspace binds to the package and
// to the workspace's root whose TypeScript configuration includes the
// package's source: each selects it, and each is given it where the
// claim is in it. The control is a root whose selection leaves the
// package out, which is not bound.
func TestAGeneratedClaimInAPackageBindsToThePackageAndToTheRootThatIncludesIt(t *testing.T) {
	producer := model.Label{Path: "apis", Plugin: "buf", Name: "generate/portal"}
	project := func(root string, patterns ...string) Action {
		return Action{Label: model.Label{Path: root, Plugin: "typescript", Name: "check"}, ProjectRoot: root, Sources: []pattern.Group{{Directory: root, Patterns: patterns, Generated: []pattern.Selection{{patterns}}}}}
	}
	claim := GeneratedSource{Producer: producer, ProjectRoot: "apis", Directory: "portal/packages/api/src/gen", Output: ".gen/", Patterns: []string{"**/*_pb.ts"}}
	actions := []Action{{Label: producer}, project("portal", "**"), project("portal/packages/api", "**")}
	if err := BindGenerated(actions, []GeneratedSource{claim}); err != nil {
		t.Fatal(err)
	}
	for at, within := range map[int]string{1: "packages/api/src/gen", 2: "src/gen"} {
		if got := actions[at].Artifacts; len(got) != 1 || got[0].Within != within || got[0].Into != "." || !slices.Contains(actions[at].Needs, producer) {
			t.Errorf("%s is bound %+v, needs %v; want it given the claim at %s", actions[at].Label, got, actions[at].Needs, within)
		}
	}

	control := []Action{{Label: producer}, project("portal", "**", "!packages/**"), project("portal/packages/api", "**")}
	if err := BindGenerated(control, []GeneratedSource{claim}); err != nil {
		t.Fatal(err)
	}
	if len(control[1].Artifacts) != 0 || len(control[2].Artifacts) != 1 {
		t.Errorf("the control: the root that leaves the package out is bound %+v, the package %+v", control[1].Artifacts, control[2].Artifacts)
	}
}

// An action takes a claim where BindGenerated would give it what the
// claim generates: a workspace's root whose selection includes its
// packages takes a claim in a package, as the package does, and so does
// what is handed the package; a root that leaves the package out, and a
// neighbour, do not.
func TestAnActionTakesAClaimWhereItWouldBeGivenIt(t *testing.T) {
	selected := []pattern.Selection{{{"**/*.ts"}}}
	group := func(root string, patterns ...string) []pattern.Group {
		return []pattern.Group{{Directory: root, Patterns: patterns, Generated: []pattern.Selection{{patterns}}}}
	}
	claim := GeneratedSource{Directory: "web/packages/client/src/gen", Patterns: []string{"**/*.ts"}}
	root := Action{ProjectRoot: "web", Sources: group("web", "**/*.ts")}
	pkg := Action{ProjectRoot: "web/packages/client", Sources: group("web/packages/client", "**/*.ts")}
	handed := Action{ProjectRoot: "app", Handed: []Handed{{Root: "web/packages/client", Patterns: []string{"**/*.ts"}, Generated: selected}}}
	leaves := Action{ProjectRoot: "web", Sources: group("web", "**/*.ts", "!packages/**")}
	neighbour := Action{ProjectRoot: "web/packages/server", Sources: group("web/packages/server", "**/*.ts")}
	for name, c := range map[string]struct {
		action Action
		takes  bool
	}{"the root": {root, true}, "the package": {pkg, true}, "what is handed it": {handed, true}, "a root that leaves it out": {leaves, false}, "a neighbour": {neighbour, false}} {
		if Takes(c.action, claim) != c.takes {
			t.Errorf("%s takes the claim: %t; want %t", name, !c.takes, c.takes)
		}
	}
}
