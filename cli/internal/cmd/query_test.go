package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// graphed is a workspace's build daemon whose graph is three components:
// gateway needs ledger, which needs money, in another repository; both
// gateway and money require cobra, from outside the workspace. It keeps
// what it was asked to build.
type graphed struct {
	buildv1alpha1connect.UnimplementedGraphServiceHandler
	buildv1alpha1connect.UnimplementedBuildServiceHandler
	built []*buildv1.CreateBuildRequest
	// failed has money's evaluation fail: it is listed with why, and
	// provides nothing, so what ledger requires of it is from outside.
	failed bool
}

func component(name string) *typev1.EntityRef {
	return &typev1.EntityRef{Kind: "component", Namespace: "default", Name: name}
}

func (g *graphed) ListEntities(context.Context, *buildv1.ListEntitiesRequest) (*buildv1.ListEntitiesResponse, error) {
	return &buildv1.ListEntitiesResponse{Entities: []*buildv1.Entity{
		{Ref: component("gateway"), Repository: "platform", Commit: standing["platform"], Roots: []string{"gateway"}, DependsOn: []*typev1.EntityRef{component("ledger")}},
		{Ref: component("ledger"), Repository: "platform", Commit: standing["platform"], Roots: []string{"ledger"}, DependsOn: []*typev1.EntityRef{component("money")}},
		{Ref: component("money"), Repository: "libs", Commit: standing["libs"], Roots: []string{"money"}},
	}}, nil
}

func (g *graphed) ListProjects(context.Context, *buildv1.ListProjectsRequest) (*buildv1.ListProjectsResponse, error) {
	listed := g.projects()
	if g.failed {
		listed[1].Requires[0].ProviderProject = nil
		listed[2].Failure, listed[2].Requires = "its evaluation //libs/money:go.evaluate failed: it exited 1", nil
	}
	return &buildv1.ListProjectsResponse{Projects: listed}, nil
}

// projects are the graphed daemon's projects, as it lists them.
func (g *graphed) projects() []*buildv1.Project {
	return []*buildv1.Project{
		{Ref: &buildv1.ProjectRef{Repository: "platform", Root: "gateway", Plugin: "go"}, Kind: "go-module", Name: "example.com/gateway", Owner: component("gateway"), Requires: []*buildv1.ProjectRequirement{
			{Coordinate: "go:example.com/ledger", Origin: &typev1.SourceLocation{Repository: "platform", Path: "gateway/go.mod", Line: 5}, ProviderProject: &buildv1.ProjectRef{Repository: "platform", Root: "ledger", Plugin: "go"}},
			{Coordinate: "go:github.com/spf13/cobra", Origin: &typev1.SourceLocation{Repository: "platform", Path: "gateway/go.mod", Line: 6}, Version: "v1.9.1"},
		}},
		{Ref: &buildv1.ProjectRef{Repository: "platform", Root: "ledger", Plugin: "go"}, Kind: "go-module", Name: "example.com/ledger", Owner: component("ledger"), Requires: []*buildv1.ProjectRequirement{
			{Coordinate: "go:example.com/money", Origin: &typev1.SourceLocation{Repository: "platform", Path: "ledger/go.mod", Line: 4}, ProviderProject: &buildv1.ProjectRef{Repository: "libs", Root: "money", Plugin: "go"}},
		}},
		{Ref: &buildv1.ProjectRef{Repository: "libs", Root: "money", Plugin: "go"}, Kind: "go-module", Name: "example.com/money", Owner: component("money"), Requires: []*buildv1.ProjectRequirement{
			{Coordinate: "go:github.com/spf13/cobra", Origin: &typev1.SourceLocation{Repository: "libs", Path: "money/go.mod", Line: 3}, Version: "v1.8.0"},
		}},
	}
}

func (g *graphed) CreateBuild(_ context.Context, request *buildv1.CreateBuildRequest) (*buildv1.CreateBuildResponse, error) {
	g.built = append(g.built, request)
	return &buildv1.CreateBuildResponse{Build: &buildv1.Build{Id: "build_1"}}, nil
}

func (g *graphed) StreamBuildEvents(_ context.Context, _ *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{Id: "build_1", ExitCode: buildv1.ExitCode_EXIT_CODE_TESTS_FAILED}}}}}})
}

// asking runs the command line against the graphed daemon, inside its
// workspace's sandbox: where a command that asks a daemon is run.
func asking(t *testing.T, g *graphed, args ...string) (string, int, error) {
	t.Helper()
	return runAt(t, context.Background(), serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterGraphServiceHandler(api, g)
		buildv1alpha1connect.RegisterBuildServiceHandler(api, g)
	}), args...)
}

// query with nothing named lists every entity, where it is and what it
// depends on.
func TestQueryListsTheEntitiesAndWhatEachDependsOn(t *testing.T) {
	printed, code, err := asking(t, &graphed{}, "query")
	want := "gateway  platform  gateway\n  depends on ledger\nledger  platform  ledger\n  depends on money\nmoney  libs  money\n"
	if err != nil || code != 0 || printed != want {
		t.Errorf("query ended %d, %v, printing\n%s\nwant\n%s", code, err, printed, want)
	}
}

// query of an entity says what it depends on, what depends on it, and
// each of its projects with what it requires, where that is said and
// what in the workspace provides it.
func TestQueryOfAnEntitySaysWhatItNeedsAndWhatNeedsIt(t *testing.T) {
	printed, code, err := asking(t, &graphed{}, "query", "projects", "ledger")
	want := "ledger  platform  ledger\n  depends on money\n  needed by gateway\n" +
		"  go-module example.com/ledger  platform/ledger\n    go:example.com/money  platform/ledger/go.mod:4  money\n"
	if err != nil || code != 0 || printed != want {
		t.Errorf("query ledger ended %d, %v, printing\n%s\nwant\n%s", code, err, printed, want)
	}
	// A path is the projects at or beneath it.
	printed, _, err = asking(t, &graphed{}, "query", "projects", "libs/")
	if want := "  go-module example.com/money  libs/money  money\n    go:github.com/spf13/cobra  libs/money/go.mod:3 at v1.8.0\n"; err != nil || printed != want {
		t.Errorf("query of a path: %v, printing\n%s\nwant\n%s", err, printed, want)
	}
}

// query says of a project whose evaluation failed why, where a query of
// the whole graph evaluated it, and lists the others as usual: what
// another requires of it is provided by no project. The control is the
// same workspace with nothing failed, which says nothing failed.
func TestQuerySaysWhyAProjectCouldNotBePlanned(t *testing.T) {
	printed, code, err := asking(t, &graphed{failed: true}, "query", "projects", "ledger")
	want := "ledger  platform  ledger\n  depends on money\n  needed by gateway\n" +
		"  go-module example.com/ledger  platform/ledger\n    go:example.com/money  platform/ledger/go.mod:4\n"
	if err != nil || code != 0 || printed != want {
		t.Errorf("query ledger ended %d, %v, printing\n%s\nwant\n%s", code, err, printed, want)
	}
	printed, _, err = asking(t, &graphed{failed: true}, "query", "projects", "libs/")
	if want := "  go-module example.com/money  libs/money  money\n    failed: its evaluation //libs/money:go.evaluate failed: it exited 1\n"; err != nil || printed != want {
		t.Errorf("query of a path: %v, printing\n%s\nwant\n%s", err, printed, want)
	}
	printed, _, err = asking(t, &graphed{}, "query", "projects", "libs/")
	if strings.Contains(printed, "failed:") || err != nil {
		t.Errorf("a query of nothing that failed says something failed: %v\n%s", err, printed)
	}
}

// reasoned is why one entity of the graphed daemon's depends on another,
// as query answers it of repositories that stand at the commits given.
func reasoned(t *testing.T, from, to string, commits map[string]string) plain.Answer {
	t.Helper()
	g := &graphed{}
	entities, _ := g.ListEntities(context.Background(), nil)
	projects, _ := g.ListProjects(context.Background(), nil)
	why, err := graphOf(entities.GetEntities(), projects.GetProjects()).why(from, to, commits)
	if err != nil {
		t.Fatal(err)
	}
	return plain.Answer{Why: why}
}

// standing is the commits the repositories of the graphed daemon's
// workspace stand at.
var standing = map[string]string{"platform": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "libs": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}

// Why one entity depends on another is the shortest chain between them:
// each step with what is required, the line that says so, and the
// commit the entity required is at in its repository, as the daemon
// says it of each entity.
func TestQueryWhySaysWhyAndAtWhichCommit(t *testing.T) {
	printed, code, err := asking(t, &graphed{}, "query", "why", "gateway", "money")
	want := "gateway -> ledger -> money\n" +
		"  gateway -> ledger  go:example.com/ledger  platform/gateway/go.mod:5  ledger at platform@aaaaaaaaaaaa\n" +
		"  ledger -> money  go:example.com/money  platform/ledger/go.mod:4  money at libs@bbbbbbbbbbbb\n"
	if err != nil || code != 0 || printed != want {
		t.Errorf("query why ended %d, %v, printing\n%s\nwant\n%s", code, err, printed, want)
	}
	var at strings.Builder
	plain.Printer{Out: &at}.Answer(reasoned(t, "gateway", "money", standing))
	want = "gateway -> ledger -> money\n" +
		"  gateway -> ledger  go:example.com/ledger  platform/gateway/go.mod:5  ledger at platform@aaaaaaaaaaaa\n" +
		"  ledger -> money  go:example.com/money  platform/ledger/go.mod:4  money at libs@bbbbbbbbbbbb\n"
	if at.String() != want {
		t.Errorf("why, of repositories at their commits, is printed\n%s\nwant\n%s", &at, want)
	}
	// What the workspace does not hold is named as it is required: each
	// chain to what requires it, the line that says so, and the version
	// the lock resolves it to there, which may differ from one to another.
	printed, code, err = asking(t, &graphed{}, "query", "why", "gateway", "go:github.com/spf13/cobra")
	want = "gateway -> go:github.com/spf13/cobra\n" +
		"  gateway -> go:github.com/spf13/cobra  platform/gateway/go.mod:6 at v1.9.1\n" +
		"gateway -> ledger -> money -> go:github.com/spf13/cobra\n" +
		"  gateway -> ledger  go:example.com/ledger  platform/gateway/go.mod:5  ledger at platform@aaaaaaaaaaaa\n" +
		"  ledger -> money  go:example.com/money  platform/ledger/go.mod:4  money at libs@bbbbbbbbbbbb\n" +
		"  money -> go:github.com/spf13/cobra  libs/money/go.mod:3 at v1.8.0\n"
	if err != nil || code != 0 || printed != want {
		t.Errorf("query why of a requirement ended %d, %v, printing\n%s\nwant\n%s", code, err, printed, want)
	}
	at.Reset()
	plain.Printer{Out: &at}.Answer(reasoned(t, "gateway", "go:github.com/spf13/cobra", standing))
	want = "gateway -> go:github.com/spf13/cobra\n" +
		"  gateway -> go:github.com/spf13/cobra  platform/gateway/go.mod:6 at v1.9.1\n" +
		"gateway -> ledger -> money -> go:github.com/spf13/cobra\n" +
		"  gateway -> ledger  go:example.com/ledger  platform/gateway/go.mod:5  ledger at platform@aaaaaaaaaaaa\n" +
		"  ledger -> money  go:example.com/money  platform/ledger/go.mod:4  money at libs@bbbbbbbbbbbb\n" +
		"  money -> go:github.com/spf13/cobra  libs/money/go.mod:3 at v1.8.0\n"
	if at.String() != want {
		t.Errorf("why of a requirement, of repositories at their commits, is printed\n%s\nwant\n%s", &at, want)
	}
	// One that does not depend on the other says so, and exits 1: the
	// control is the other way round, above.
	printed, code, err = asking(t, &graphed{}, "query", "why", "money", "gateway")
	if err != nil || code != 1 || printed != "money does not depend on gateway\n" {
		t.Errorf("query why of what is not depended on ended %d, %v, printing %q", code, err, printed)
	}
	// What names nothing of the workspace is refused, and so is an
	// action, which is a build's.
	for _, args := range [][]string{{"query", "why", "gateway", "nothing-here"}, {"query", "projects", "nothing-here"}, {"query", "projects", "//platform/gateway:go.test"}, {"query", "why", "money"}} {
		if _, _, err := asking(t, &graphed{}, args...); err == nil {
			t.Errorf("%v was answered", args)
		}
	}
}

// With --output json, query writes one JSON document, for a program to read:
// the same answer, in a form that is kept stable.
func TestQueryWritesJSONForAProgram(t *testing.T) {
	printed, _, err := asking(t, &graphed{}, "query", "why", "gateway", "money", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Why struct {
			From  string `json:"from"`
			To    string `json:"to"`
			Paths [][]struct {
				From    string `json:"from"`
				To      string `json:"to"`
				Because []struct {
					Coordinate string `json:"coordinate"`
					Origin     string `json:"origin"`
				} `json:"because"`
				Repository string `json:"repository"`
				Commit     string `json:"commit"`
			} `json:"paths"`
		} `json:"why"`
	}
	if err := json.Unmarshal([]byte(printed), &got); err != nil {
		t.Fatalf("%v: %s", err, printed)
	}
	if got.Why.From != "component:default/gateway" || got.Why.To != "component:default/money" || len(got.Why.Paths) != 1 || len(got.Why.Paths[0]) != 2 {
		t.Fatalf("query --output json wrote %s", printed)
	}
	last := got.Why.Paths[0][1]
	if last.From != "component:default/ledger" || last.To != "component:default/money" || last.Commit != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || last.Repository != "libs" || last.Because[0].Origin != "platform/ledger/go.mod:4" {
		t.Errorf("the last step is %+v", last)
	}
	// Where the commits are known, a step says its repository's, by
	// this name.
	if raw, err := json.Marshal(reasoned(t, "gateway", "money", standing)); err != nil || !strings.Contains(string(raw), `"repository":"libs","commit":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"`) {
		t.Errorf("why, of repositories at their commits, is written %s (%v)", raw, err)
	}
	// What is required from outside says the version its lock resolves
	// it to, for a program too.
	printed, _, err = asking(t, &graphed{}, "query", "why", "gateway", "go:github.com/spf13/cobra", "--output", "json")
	var versioned struct {
		Why struct {
			Paths [][]struct {
				Because []struct {
					Version string `json:"version"`
				} `json:"because"`
			} `json:"paths"`
		} `json:"why"`
	}
	if err != nil || json.Unmarshal([]byte(printed), &versioned) != nil || len(versioned.Why.Paths) != 2 || versioned.Why.Paths[0][0].Because[0].Version != "v1.9.1" || versioned.Why.Paths[1][2].Because[0].Version != "v1.8.0" {
		t.Errorf("query why --output json of a requirement: %v, wrote %s", err, printed)
	}
	printed, _, err = asking(t, &graphed{}, "query", "-o", "json")
	var listed struct {
		Entities []struct {
			Ref       string   `json:"ref"`
			DependsOn []string `json:"dependsOn"`
		} `json:"entities"`
	}
	if err != nil || json.Unmarshal([]byte(printed), &listed) != nil || len(listed.Entities) != 3 || listed.Entities[0].DependsOn[0] != "component:default/ledger" {
		t.Errorf("query --output json of everything: %v, wrote %s", err, printed)
	}
	if strings.Count(printed, "\n") != 1 {
		t.Errorf("query --output json wrote more than one line: %q", printed)
	}
}

// test builds what the tests need and runs every test action: the build
// it asks for keeps the actions that run tests, as their plugins say,
// whatever they are named, of what it is pointed at, with the profile
// given, and it exits as the build did. The control is build, which
// keeps every action.
func TestTestRunsTheTestActionsOfWhatItIsPointedAt(t *testing.T) {
	g := &graphed{}
	printed, code, err := asking(t, g, "test", "gateway", "platform/", "--config", "production")
	if err != nil || code != 3 || !strings.Contains(printed, "TESTS_FAILED") {
		t.Fatalf("test ended %d, %v, printing\n%s", code, err, printed)
	}
	if len(g.built) != 1 || (g.built[0].GetOperation() != buildv1.BuildOperation_BUILD_OPERATION_TEST) || len(g.built[0].GetOnly()) != 0 || strings.Join(g.built[0].GetTargets(), ",") != "gateway,platform/" || g.built[0].GetConfig() != typev1.Profile_PROFILE_PRODUCTION || g.built[0].GetFix() {
		t.Errorf("test asked for %v", g.built)
	}
	if _, _, err := asking(t, g, "build", "gateway"); err != nil || len(g.built) != 2 || len(g.built[1].GetOnly()) != 0 || (g.built[1].GetOperation() == buildv1.BuildOperation_BUILD_OPERATION_TEST) {
		t.Errorf("build asked for %v (%v)", g.built, err)
	}
	// --only keeps the tests of a name, as it keeps the actions of build.
	if _, _, err := asking(t, g, "test", "gateway", "--only", "test"); err != nil || len(g.built) != 3 || (g.built[2].GetOperation() != buildv1.BuildOperation_BUILD_OPERATION_TEST) || strings.Join(g.built[2].GetOnly(), ",") != "test" {
		t.Errorf("test --only asked for %v (%v)", g.built, err)
	}
}

// noTests is a daemon whose build of the tests of what it was pointed at
// found none, and ended so, as Bazel's `bazel test` does.
type noTests struct{ graphed }

func (n *noTests) StreamBuildEvents(_ context.Context, _ *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{Id: "build_1", Failure: "nothing ledger points at runs tests", ExitCode: buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND}}}}}})
}

// test of what holds no tests exits 4 and says so, as Bazel does; the
// control above, a build whose tests ran and failed, exits 3.
func TestTestOfWhatHoldsNoTestsExitsFour(t *testing.T) {
	n := &noTests{}
	printed, code, err := runAt(t, context.Background(), serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterBuildServiceHandler(api, n)
	}), "test", "ledger")
	if err != nil || code != 4 || !strings.Contains(printed, "NO_TESTS_FOUND") || !strings.Contains(printed, "runs tests") || len(n.built) != 1 || (n.built[0].GetOperation() != buildv1.BuildOperation_BUILD_OPERATION_TEST) {
		t.Errorf("test of what holds no tests ended %d, %v, printing\n%s", code, err, printed)
	}
}

// ambiguous is a daemon whose graph holds two components of one name, in
// two namespaces, and a project of a daemon given one directory, whose repository
// has no name.
type ambiguous struct{ graphed }

func (a *ambiguous) ListEntities(ctx context.Context, r *buildv1.ListEntitiesRequest) (*buildv1.ListEntitiesResponse, error) {
	listed, _ := a.graphed.ListEntities(ctx, r)
	listed.Entities = append(listed.Entities, &buildv1.Entity{Ref: &typev1.EntityRef{Kind: "component", Namespace: "other", Name: "money"}, Repository: "libs"})
	return listed, nil
}

func (a *ambiguous) ListProjects(context.Context, *buildv1.ListProjectsRequest) (*buildv1.ListProjectsResponse, error) {
	return &buildv1.ListProjectsResponse{Projects: []*buildv1.Project{{Ref: &buildv1.ProjectRef{Root: "cli", Plugin: "go"}, Kind: "go-module", Name: "example.com/cli"}}}, nil
}

// askingAmbiguous runs the command line against an ambiguous daemon.
func askingAmbiguous(t *testing.T) func(args ...string) (string, int, error) {
	a := &ambiguous{}
	return func(args ...string) (string, int, error) {
		t.Helper()
		return runAt(t, context.Background(), serving(t, func(api *connect.Server) {
			buildv1alpha1connect.RegisterGraphServiceHandler(api, a)
		}), args...)
	}
}

// A name of two entities is refused as such, and not taken for a
// requirement; written with its namespace it is one, which is the
// control. A
// path of a daemon given one directory is the project's directory.
func TestQuerySaysWhereANameIsOfTwoEntities(t *testing.T) {
	ask := askingAmbiguous(t)
	if _, _, err := ask("query", "why", "gateway", "money"); err == nil || strings.Contains(err.Error(), "require") {
		t.Errorf("a name of two entities: %v, want it said to be ambiguous", err)
	}
	if short, code, err := ask("query", "projects", "other/money"); err != nil || code != 0 || !strings.HasPrefix(short, "component:other/money") {
		t.Errorf("namespace/name: %q, %d, %v", short, code, err)
	}
	if _, code, err := ask("query", "why", "gateway", "default/money"); err != nil || code != 0 {
		t.Errorf("a name written with its kind: %d, %v", code, err)
	}
	if printed, _, err := ask("query", "projects", "cli/"); err != nil || !strings.Contains(printed, "go-module example.com/cli  cli") {
		t.Errorf("a project of a repository with no name: %v, printed %q", err, printed)
	}
}

// What query prints of an entity is read again as that entity: one of a
// namespace of its own is said with its kind, and not taken for a path
// when it is pasted back, and a name two namespaces hold is said of
// each in full. The control is an entity whose name is its own, said
// by its name alone.
func TestWhatQueryPrintsOfAnEntityIsReadAgainAsIt(t *testing.T) {
	ask := askingAmbiguous(t)
	listed, _, err := ask("query")
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, line := range strings.Split(listed, "\n") {
		if strings.HasPrefix(line, "ledger") || strings.HasPrefix(line, "component:") {
			said = append(said, strings.Fields(line)[0])
		}
	}
	if strings.Join(said, " ") != "ledger component:default/money component:other/money" {
		t.Fatalf("query printed\n%s\nwant each money said apart", listed)
	}
	for _, each := range said {
		printed, code, err := ask("query", "projects", each)
		if err != nil || code != 0 || !strings.HasPrefix(printed, each+"  ") {
			t.Errorf("query %s, as query printed it: %d, %v, printing\n%s", each, code, err, printed)
		}
	}
}

// A build is followed to the event that says how it ended: events that
// end before it are said to, and not taken for a build that passed.
func TestABuildWhoseEventsEndBeforeItIsNoPass(t *testing.T) {
	g := &cutShort{}
	_, code, err := runAt(t, context.Background(), serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterBuildServiceHandler(api, g)
	}), "execution", "events", "build_1")
	if err == nil || code != ExitUnanswered || !strings.Contains(err.Error(), "ended before it did") {
		t.Errorf("events that ended before the build: %d, %v", code, err)
	}
}

// cutShort sends one event of a build, and ends the stream.
type cutShort struct{ graphed }

func (*cutShort) StreamBuildEvents(_ context.Context, _ *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_PASSED, Label: "//x:go.compile"}}}}}})
}

func TestRuleCommandsUseTheBuildAPI(t *testing.T) {
	for _, tc := range []struct {
		args []string
		fix  bool
	}{
		{[]string{"check", "gateway"}, false}, {[]string{"lint", "gateway"}, false}, {[]string{"lint", "gateway", "--fix"}, true}, {[]string{"format", "gateway"}, true}, {[]string{"format", "gateway", "--check"}, false},
	} {
		g := &graphed{}
		if _, code, err := asking(t, g, tc.args...); err != nil || code != 3 || len(g.built) != 1 || g.built[0].GetOperation().String() != "BUILD_OPERATION_"+strings.ToUpper(tc.args[0]) || g.built[0].GetFix() != tc.fix || strings.Join(g.built[0].GetTargets(), ",") != "gateway" {
			t.Errorf("%v: %v %v %v", tc.args, code, err, g.built)
		}
	}
}
func TestDirectionalQueries(t *testing.T) {
	for verb, want := range map[string]string{"dependencies": "money", "dependents": "gateway"} {
		got, _, err := asking(t, &graphed{}, "query", verb, "ledger")
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("%s: %v %q", verb, err, got)
		}
	}
}

func (g *graphed) ListPlannedActions(context.Context, *buildv1.ListPlannedActionsRequest) (*buildv1.ListPlannedActionsResponse, error) {
	return &buildv1.ListPlannedActionsResponse{Actions: []*buildv1.PlannedAction{{Label: "//:go.compile"}, {Label: "//:go.format", Rule: &buildv1.Rule{Id: "go/format", Policy: buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_WARN}}}}, nil
}

func TestQueryRulesNamesThePolicyInJSON(t *testing.T) {
	out, code, err := asking(t, &graphed{}, "query", "rules", "--output", "json")
	var rows []struct{ Rule struct{ Id, Policy string } }
	if err != nil || code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0].Rule.Id != "go/format" || rows[0].Rule.Policy != "RULE_POLICY_COMPLIANCE_WARN" {
		t.Fatalf("query rules got %s (%d, %v)", out, code, err)
	}
}
