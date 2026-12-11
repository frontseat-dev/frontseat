package pluginhost

import (
	"strings"
	"testing"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/anypb"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An action its plugin refuses says its name, its kind and why, why as a
// call's failure says it, and is a build, a test, a check or a package;
// one that says more, of another kind, or whose why breaks a failure's
// rules is refused, by what it broke. The control: a refused test that
// says no more, beside a compile, is answered, and so said of the
// workspace's repository.
func TestARefusedActionSaysWhyAndNothingElse(t *testing.T) {
	t.Parallel()
	why := func() *statuspb.Status {
		return &statuspb.Status{Code: int32(codes.Unimplemented), Message: "app/angular.json: the tests run in Karma", Details: []*anypb.Any{
			errorDetail(t, &errdetails.ErrorInfo{Reason: "KARMA_NOT_SERVED", Domain: "angular.plugins.frontseat.dev"}),
			errorDetail(t, &typev1.Diagnostic{RuleId: "angular/karma-not-served", Message: "the tests run in Karma", SourceLocation: &typev1.SourceLocation{Path: "app/angular.json"}}),
		}}
	}
	test := func() *pluginv1.Action {
		return &pluginv1.Action{Name: "test/web", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}, Refusal: why()}
	}
	compile := &pluginv1.Action{Name: "compile/web", Command: &pluginv1.Command{Arguments: []string{"ng", "build"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}
	check := func(action *pluginv1.Action) error {
		project := &pluginv1.Project{Root: "app", Kind: "angular-workspace", Name: "app", Manifest: "app/angular.json", Actions: []*pluginv1.Action{compile, action}}
		return checkProject("angular", "app", project, map[string]bool{})
	}
	if err := check(test()); err != nil {
		t.Fatalf("the control was refused: %v", err)
	}
	bound, err := Refusal("angular", "lab", why())
	if err != nil || !strings.HasPrefix(bound.GetMessage(), "lab/app/angular.json") {
		t.Errorf("the refusal is said %q (%v), want it of the workspace's repository", bound.GetMessage(), err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Action)
		says   string
	}{
		"a command":  {func(a *pluginv1.Action) { a.Command = compile.GetCommand() }, "says more than its name, its kind and why"},
		"an output":  {func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "dist/"}} }, "says more than its name, its kind and why"},
		"a tool":     {func(a *pluginv1.Action) { a.Tools = []string{"node"} }, "says more than its name, its kind and why"},
		"a fetch":    {func(a *pluginv1.Action) { a.Name, a.Kind = "fetch", &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}} }, "is no build, test, check or package"},
		"no reason":  {func(a *pluginv1.Action) { a.Refusal.Details = a.Refusal.Details[1:] }, "no ErrorInfo detail"},
		"no message": {func(a *pluginv1.Action) { a.Refusal.Message = "" }, "no message"},
		"another's why": {func(a *pluginv1.Action) {
			a.Refusal.Details[0] = errorDetail(t, &errdetails.ErrorInfo{Reason: "KARMA_NOT_SERVED", Domain: "vite.plugins.frontseat.dev"})
		}, "domain is not angular.plugins.frontseat.dev"},
	} {
		refused := test()
		c.change(refused)
		if err := check(refused); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it refused saying %q", name, err, c.says)
		}
	}
}
