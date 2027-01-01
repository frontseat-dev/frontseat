package evaluate

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"google.golang.org/protobuf/encoding/protowire"
)

// A shared fetch is labelled with its repository's directory, which an
// entity at the repository's root owns. Needing the fetch makes no
// entity depend on that one: what an entity depends on is what its
// projects require. The control: the same need, of an action that is not
// shared, does.
func TestNeedingASharedFetchDependsOnNoEntity(t *testing.T) {
	root := record.Located{Ref: entity.New("component", "default", "root"), Repository: "lab"}
	tool := record.Located{Ref: entity.New("component", "default", "tool"), Repository: "lab", Root: "tool"}
	for _, shared := range []bool{false, true} {
		fetch := plan.Action{
			Label:    model.Label{Path: "lab", Plugin: "go", Name: "fetch/example.com/dep@v1.0.0"},
			Declared: &pluginv1.Action{Name: "fetch/example.com/dep@v1.0.0", Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
		}
		if shared {
			fetch.Declared.Kind = &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}
		}
		compile := plan.Action{
			Label:    model.Label{Path: "lab/tool", Plugin: "go", Name: "compile"},
			Declared: &pluginv1.Action{Name: "compile"},
			Needs:    []model.Label{fetch.Label},
		}
		on := dependsOn(&graph.Graph{}, nil, []record.Located{root, tool}, []plan.Action{fetch, compile})
		if depends := len(on[tool.Ref]) > 0; depends == shared {
			t.Errorf("shared %v: tool depends on %v", shared, on[tool.Ref])
		}
	}
}

// Two projects of a repository that declare one shared fetch alike share
// it; two that declare it differently are refused, and both are named.
func TestASharedFetchIsTakenOnceAndOnlyAlike(t *testing.T) {
	declared := func(sum string) *pluginv1.Action {
		return &pluginv1.Action{Name: "fetch/example.com/dep@v1.0.0", Files: []*pluginv1.File{{Path: "go.sum", Content: []byte(sum)}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}}
	}
	var out Evaluation
	for _, root := range []string{"tool", "tool/kit"} {
		if err := out.share("lab", "go", root, declared("a")); err != nil {
			t.Fatalf("declared alike by %s: %v", root, err)
		}
	}
	if len(out.Actions) != 1 || out.Actions[0].Label.String() != "//lab:go.fetch/example.com/dep@v1.0.0" {
		t.Fatalf("taken as %v, want one action of the repository", out.Actions)
	}
	err := out.share("lab", "go", "other", declared("b"))
	if err == nil || !contains(err.Error(), `"lab/other"`, `"lab/tool"`) {
		t.Errorf("declared differently: %v, want both projects named", err)
	}
}

// A shared fetch's directory is where the repository's tool pins are
// staged; a file of its own there is refused, and one beside them is not.
func TestASharedFetchIsGivenNoFileWhereThePinsAre(t *testing.T) {
	for _, at := range []string{"mise.toml", "./mise.lock", "mise.toml.d/go.sum"} {
		var out Evaluation
		err := out.share("lab", "go", "tool", &pluginv1.Action{Name: "fetch/a.com/x@v1.0.0", Files: []*pluginv1.File{{Path: at}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}})
		if beside := at == "mise.toml.d/go.sum"; beside != (err == nil) {
			t.Errorf("a file at %s: %v", at, err)
		}
	}
}

func contains(s string, all ...string) bool {
	for _, each := range all {
		if !strings.Contains(s, each) {
			return false
		}
	}
	return true
}

// Two modules that declare one shared build alike are given one action
// of their repository; one that declares it with another flag is
// refused, naming both, so that no project is given what was built
// otherwise than it asked. The control is the same build declared alike.
func TestASharedBuildIsTakenOnceAndOnlyAlike(t *testing.T) {
	declared := func(flags string) *pluginv1.Action {
		return &pluginv1.Action{
			Name:    "compile/std",
			Kind:    &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
			Command: &pluginv1.Command{Arguments: []string{"go", "build", "-trimpath", flags, "std"}},
			Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}},
			Tools:   []string{"go"},
		}
	}
	// Each project is admitted as the evaluation admits what its plugin
	// answered, its own lint beside the shared build.
	admitted := func(out *Evaluation, root string, std *pluginv1.Action) error {
		found := graph.Project{Repository: "lab", Root: root, Plugin: "go"}
		lint := &pluginv1.Action{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"go", "vet"}}}
		project := &pluginv1.Project{Root: root, Actions: []*pluginv1.Action{std, lint}}
		return admit(found, project, false, &pluginv1.Context{}, out, 0)
	}
	var out Evaluation
	for _, root := range []string{"cli", "core"} {
		if err := admitted(&out, root, declared("-tags=")); err != nil {
			t.Fatalf("declared alike by %s: %v", root, err)
		}
	}
	var shared []plan.Action
	for _, action := range out.Actions {
		if action.IsShared() {
			shared = append(shared, action)
		}
	}
	if len(out.Actions) != 3 {
		t.Errorf("admitted %d actions, want each lint and one shared build", len(out.Actions))
	}
	out.Actions = shared
	if len(out.Actions) != 1 || out.Actions[0].Label.String() != "//lab:go.compile/std" || !out.Actions[0].IsShared() {
		t.Fatalf("taken as %v, want one shared action of the repository", out.Actions)
	}
	err := admitted(&out, "grid", declared("-race"))
	if err == nil || !contains(err.Error(), `"lab/cli"`, `"lab/grid"`, "shared build") {
		t.Errorf("declared with another flag: %v, want both projects named", err)
	}
}

// Two declarations of one shared action that are alike as messages are
// shared though their encodings differ: fields the host does not know,
// as a plugin built for a later contract may send, kept in another
// order. So they are when a project is admitted again as planning
// admits it (planner.fresh), its own actions taken out first, which
// moves the shared action among the rest. The control is the same two
// with one such field of another value, which are not alike and are
// refused.
func TestASharedActionAlikeAsAMessageIsSharedWhateverItsEncoding(t *testing.T) {
	declared := func(unknown ...[]byte) *pluginv1.Action {
		action := &pluginv1.Action{
			Name:    "compile/std",
			Kind:    &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
			Command: &pluginv1.Command{Arguments: []string{"go", "build", "std"}},
			Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}},
		}
		action.ProtoReflect().SetUnknown(slices.Concat(unknown...))
		return action
	}
	field := func(number protowire.Number, value uint64) []byte {
		return protowire.AppendVarint(protowire.AppendTag(nil, number, protowire.VarintType), value)
	}
	// Each project's own lint is declared before the shared build.
	admitted := func(out *Evaluation, root string, std *pluginv1.Action) error {
		found := graph.Project{Repository: "lab", Root: root, Plugin: "go"}
		lint := &pluginv1.Action{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"go", "vet"}}}
		project := &pluginv1.Project{Root: root, Actions: []*pluginv1.Action{lint, std}}
		return admit(found, project, false, &pluginv1.Context{}, out, 0)
	}
	ordered, reordered := declared(field(100, 1), field(101, 2)), declared(field(101, 2), field(100, 1))
	var out Evaluation
	if err := admitted(&out, "cli", ordered); err != nil {
		t.Fatal(err)
	}
	if err := admitted(&out, "core", reordered); err != nil {
		t.Errorf("alike as messages, in another order: %v", err)
	}
	// Planned, as planning admits them again: each project's own
	// actions taken out, and the project admitted again.
	for _, root := range []string{"cli", "core"} {
		out.Actions = slices.DeleteFunc(out.Actions, func(action plan.Action) bool {
			return !action.IsShared() && action.ProjectRoot == root
		})
		std := ordered
		if root == "core" {
			std = reordered
		}
		if err := admitted(&out, root, std); err != nil {
			t.Errorf("admitted again, as planned, %s: %v", root, err)
		}
	}
	if err := admitted(&out, "grid", declared(field(101, 3), field(100, 1))); err == nil {
		t.Error("the control: a field of another value was shared")
	}
}

// What a shared build leaves is read by its name alone, as plan.Resolve
// looks a catalog's reference up, so a catalog's reference by place at
// the repository's root, where a Plan is still to declare what leaves
// that place, waits for that Plan though a shared build there leaves it
// too. The control: an action of a project that leaves it answers it.
func TestACatalogsReferenceByPlaceWaitsForAPlanThoughASharedBuildLeavesThere(t *testing.T) {
	leaving := func(kind *pluginv1.Action) []plan.Action {
		kind.Name = "compile/std"
		kind.Outputs = []*pluginv1.Output{{Path: "~/.cache/go-build/"}}
		return []plan.Action{{Label: model.Label{Path: "lab", Plugin: "go", Name: "compile/std"}, Declared: kind}}
	}
	ref := plan.Reference{Reference: model.Reference{Path: "lab", Rest: "~/.cache/go-build/", Written: ":~/.cache/go-build/"}}
	planning := func(plan.Reference) []string { return []string{"go"} }
	if !waitsForPlan(leaving(&pluginv1.Action{Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}}), planning)(ref) {
		t.Error("a reference by the place a shared build leaves is taken for answered before the Plan")
	}
	if waitsForPlan(leaving(&pluginv1.Action{Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}), planning)(ref) {
		t.Error("the control: a reference by the place a project's action leaves waits for the Plan")
	}
}

func TestSharedBuildResolvesRepositoryInputsOnce(t *testing.T) {
	var out Evaluation
	for _, root := range []string{"a", "b", "conflict"} {
		file := "sdk/lib.rs"
		if root == "conflict" {
			file = "sdk/other.rs"
		}
		build := &pluginv1.Action{Name: "compile/sdk", Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: file}}, {Kind: &pluginv1.Input_Output{Output: "fetch/sdk"}}}}
		err := out.share("lab", "cargo", root, build)
		if root == "conflict" {
			if err == nil {
				t.Fatal("shared different inputs")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	fetch := &pluginv1.Action{Name: "fetch/sdk", Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}, Outputs: []*pluginv1.Output{{Path: "~/sdk/"}}}
	if err := out.share("lab", "cargo", "a", fetch); err != nil {
		t.Fatal(err)
	}
	if err := plan.Resolve(out.Actions); err != nil {
		t.Fatal(err)
	}
	a := out.Actions[0]
	if len(out.Actions) != 2 || len(a.Sources) != 1 || a.Sources[0].Directory != "" || !slices.Equal(a.Sources[0].Patterns, []string{"sdk/lib.rs"}) || len(a.Reads) != 1 || a.Reads[0].From != out.Actions[1].Label {
		t.Fatalf("sources %v, reads %v", a.Sources, a.Reads)
	}
}
