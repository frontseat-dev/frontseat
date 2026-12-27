package cmd

import (
	"bytes"
	"context"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"net/http"
	"net/http/httptest"
	"os"

	"slices"

	"strings"
	"sync/atomic"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/cli/internal/machine"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
)

// daemonOf is a daemon's release service as a test has it answer, and
// what it was asked.
type daemonOf struct {
	buildv1alpha1connect.UnimplementedReleaseServiceHandler
	buildv1alpha1connect.UnimplementedBuildServiceHandler
	// asked is how often it was asked anything at all, whatever the call.
	asked   atomic.Int32
	state   buildv1.Release_State
	created []*buildv1.CreateReleaseRequest
	// builds makes the release one that builds: it is made with its
	// run, and ends when it is waited for.
	builds bool
	// streams is how the build's events are answered: its events, or
	// this failure.
	streams error
	// waits, if set, is waited on before a release is said to have ended.
	waits  chan struct{}
	waited atomic.Int32
	// events, if set, are the build's events in place of the one above.
	events []*buildv1.BuildEvent
	// printed is what each action printed, by its label, and unread what
	// reading any of it is answered with instead; read is whose was asked
	// for.
	printed map[string][]string
	unread  error
	read    []string
}

func (d *daemonOf) StreamBuildEvents(_ context.Context, request *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	if d.streams != nil {
		return d.streams
	}
	if d.events != nil {
		return stream.Send(&buildv1.StreamBuildEventsResponse{Events: d.events})
	}
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{
		{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_PASSED, Label: "//greet:go.compile"}}}},
	}})
}

func (d *daemonOf) StreamBuildLogs(_ context.Context, request *buildv1.StreamBuildLogsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildLogsServerStream) error {
	d.read = append(d.read, request.GetLabel())
	// In parts, as an action that printed much is sent; and, where the
	// stream is to break, the parts first.
	for _, text := range d.printed[request.GetLabel()] {
		if err := stream.Send(&buildv1.StreamBuildLogsResponse{Lines: []*typev1.LogLine{{Text: text}}}); err != nil {
			return err
		}
	}
	return d.unread
}

// ended is the events of a build of three actions, one of which failed
// and one of which was not run for it, and the build's end.
func ended() []*buildv1.BuildEvent {
	finished := func(result *buildv1.ActionResult) *buildv1.BuildEvent {
		return &buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: result}}}
	}
	return []*buildv1.BuildEvent{
		finished(&buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_PASSED, Label: "//greet:go.compile"}),
		finished(&buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_FAILED, Label: "//greet:go.lint", ExitCode: 1}),
		finished(&buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_SKIPPED, Label: "//greet:go.test", Message: "not run: //greet:go.lint failed"}),
		{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE}}}},
	}
}

func (d *daemonOf) ListBuilds(context.Context, *buildv1.ListBuildsRequest) (*buildv1.ListBuildsResponse, error) {
	return &buildv1.ListBuildsResponse{}, nil
}

func (d *daemonOf) release() *buildv1.Release {
	out := &buildv1.Release{Id: "rel_1", State: d.state, EndTime: timestamppb.Now()}
	if d.builds {
		out.BuildId = "run_9"
	}
	if d.state == buildv1.Release_STATE_FAILED {
		out.Failure = "the production build run_9 ended BUILD_FAILURE; nothing is tagged"
	}
	return out
}

func (d *daemonOf) CreateRelease(_ context.Context, request *buildv1.CreateReleaseRequest) (*buildv1.CreateReleaseResponse, error) {
	d.created = append(d.created, request)
	if d.builds {
		return &buildv1.CreateReleaseResponse{Release: &buildv1.Release{Id: "rel_1", State: buildv1.Release_STATE_BUILDING, BuildId: "run_9"}}, nil
	}
	return &buildv1.CreateReleaseResponse{Release: d.release()}, nil
}

func (d *daemonOf) WaitRelease(ctx context.Context, _ *buildv1.WaitReleaseRequest) (*buildv1.WaitReleaseResponse, error) {
	d.waited.Add(1)
	if d.waits != nil {
		select {
		case <-d.waits:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &buildv1.WaitReleaseResponse{Release: d.release()}, nil
}

// run runs the command line against a daemon, and returns what it
// printed, the exit code and why it could not run. Each run begins with
// every flag as it is by default, as each process does.
func run(t *testing.T, d *daemonOf, args ...string) (string, int, error) {
	t.Helper()
	return runWith(t, context.Background(), d, args...)
}

func runWith(t *testing.T, ctx context.Context, d *daemonOf, args ...string) (string, int, error) {
	t.Helper()
	return runAt(t, ctx, counting(t, &d.asked, func(api *connect.Server) {
		buildv1alpha1connect.RegisterReleaseServiceHandler(api, d)
		buildv1alpha1connect.RegisterBuildServiceHandler(api, d)
	}), args...)
}

// serving serves, for as long as the test runs, the services register
// puts on a Connect server, and returns the address they are served at.
func serving(t *testing.T, register func(api *connect.Server)) string {
	t.Helper()
	return counting(t, &atomic.Int32{}, register)
}

// counting is serving, counting every request made there, whatever it
// asks and however it is answered.
func counting(t *testing.T, asked *atomic.Int32, register func(api *connect.Server)) string {
	t.Helper()
	api := connect.NewServer()
	register(api)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// complaints is what the test's last command line said of what went
// wrong, apart from what it printed.
var complaints bytes.Buffer

const besideToken, besideDirectory = "the token of the build daemon beside", "/work"

func runAt(t *testing.T, ctx context.Context, endpoint string, args ...string) (string, int, error) {
	t.Helper()
	if endpoint != "" {
		found, stood := builder, directory
		directory = func() (string, error) { return besideDirectory, nil }
		builder = func(_ context.Context, of string) (machine.Builder, error) {
			if of != besideDirectory {
				t.Errorf("inside a workspace's sandbox, the build daemon asked for was of %q, ; want the one of the workspace's directory there", of)
			}
			return machine.Builder{Address: strings.TrimPrefix(endpoint, "http://"), Token: besideToken}, nil
		}
		defer func() { builder, directory = found, stood }()
	}
	var printed bytes.Buffer
	complaints.Reset()
	out, errOut = &printed, &complaints
	t.Cleanup(func() { out, errOut = os.Stdout, os.Stderr })
	code, err := Execute(ctx, args)
	return printed.String(), code, err
}

func TestReleaseStartsWithOneRequest(t *testing.T) {
	d := &daemonOf{state: buildv1.Release_STATE_SUCCEEDED}
	printed, code, err := run(t, d, "release", "greet")
	if err != nil || code != 0 {
		t.Fatalf("release ended %d, %v", code, err)
	}
	if len(d.created) != 1 || d.created[0].GetEntities()[0].GetName() != "greet" {
		t.Errorf("it released %v", d.created)
	}
	if !strings.HasPrefix(printed, "releasing rel_1\n") || !strings.HasSuffix(printed, "rel_1  succeeded\n") {
		t.Errorf("release printed\n%s", printed)
	}
}

// A release that failed is the command's failure: it exits 1, having
// said why. So is one that tagged and could not push every tag, whose
// tags never left the workspace. One that did what was asked exits 0.
func TestAReleaseThatFailsExitsOne(t *testing.T) {
	printed, code, err := run(t, &daemonOf{state: buildv1.Release_STATE_FAILED}, "release", "greet")
	if err != nil || code != 1 || !strings.Contains(printed, "rel_1  FAILED: the production build run_9 ended BUILD_FAILURE") {
		t.Errorf("a failed release ended %d, %v, printing\n%s", code, err, printed)
	}
	unpushed, code, err := run(t, &daemonOf{state: buildv1.Release_STATE_UNPUSHED}, "release", "greet")
	if err != nil || code != 1 || !strings.Contains(unpushed, "rel_1  unpushed: its tags are in the workspace and are not pushed") {
		t.Errorf("a release that ended unpushed ended %d, %v, printing\n%s", code, err, unpushed)
	}
	if _, code, err := run(t, &daemonOf{state: buildv1.Release_STATE_SUCCEEDED}, "release", "greet"); err != nil || code != 0 {
		t.Errorf("the control ended %d, %v", code, err)
	}
}

func TestReleaseRejectsPlanBeforeDiscovery(t *testing.T) {
	original := directory
	defer func() { directory = original }()
	directory = func() (string, error) { t.Fatal("rejected flag reached discovery"); return "", nil }
	for _, args := range [][]string{{"release", "--plan", "seen", "greet"}, {"release", "greet", "--plan=seen"}, {"release", "greet", "--dry-run"}} {
		if code, err := Execute(t.Context(), args); code != ExitUsage || err == nil || !strings.Contains(err.Error(), "unknown flag: --") {
			t.Errorf("%v: %d, %v", args, code, err)
		}
	}
}

func TestWhatIsWrittenWronglyIsRefusedBeforeADaemonIsAsked(t *testing.T) {
	d := &daemonOf{}
	for name, args := range map[string][]string{
		"release with nothing named": {"release"},

		"an entity that is none":       {"release", "a b"},
		"a flag release does not take": {"release", "greet", "--only", "test"},
		"retired release command":      {"ship", "greet"},
		"retired release preview":      {"ship", "plan", "greet"},

		"release config override":                {"release", "greet", "--config", "development"},
		"workspace by itself":                    {"workspace"},
		"a workspace command there is not":       {"workspace", "delet"},
		"a flag written with one dash":           {"build", "-only", "test"},
		"execution list with an argument":        {"execution", "list", "extra"},
		"execution cancel with no id":            {"execution", "cancel"},
		"execution cancel with two ids":          {"execution", "cancel", "build_1", "build_2"},
		"execution cancel with bad id":           {"execution", "cancel", "unknown"},
		"cancel, which is execution cancel":      {"cancel", "build_1"},
		"builds, which is execution list":        {"builds"},
		"runs, which is execution list":          {"runs"},
		"events, which is execution events":      {"events", "build_1"},
		"execution events of an event's number":  {"execution", "events", "build_1", "7"},
		"execution events from before the first": {"execution", "events", "build_1", "--from", "-1"},
		"execution logs with no id":              {"execution", "logs"},
		"open, which is workspace open":          {"open"},
		"query of two targets":                   {"query", "a", "b"},
		"a server named by a flag":               {"workspace", "list", "--server", "http://127.0.0.1:1"},
	} {
		if _, _, err := run(t, d, args...); err == nil {
			t.Errorf("%s was run", name)
		}
	}
	if len(d.created) != 0 {
		t.Errorf("a daemon was asked: %v", d.created)
	}
}

// A command is named in a trace by its own name and nothing it was
// given.
func TestACommandIsNamedWithoutWhatItWasGiven(t *testing.T) {
	if got := Name([]string{"help", "release"}); got != "help" {
		t.Errorf("help of a command is named %q", got)
	}
	for want, args := range map[string][]string{
		"build":            {"build", "gateway", "--only", "test"},
		"release":          {"release", "secret-entity"},
		"execution events": {"execution", "events", "build_1", "--from", "7"},
		"execution logs":   {"execution", "logs", "build_1", "//secret:go.compile"},
		"execution cancel": {"execution", "cancel", "run_1"},
		"run":              {"run", "//secret:go.run/secret", "--", "list"},
		"test":             {"test", "secret-entity"},
		"query why":        {"query", "why", "secret-entity", "another"},
		"unknown":          {"not-a-command", "secret"},
		"help":             {},
	} {
		if got := Name(args); got != want {
			t.Errorf("Name(%v) = %q, want %q", args, got, want)
		}
	}
	if got := Name([]string{"--endpoint", "https://secret.example", "build", "x"}); got != "build" {
		t.Errorf("a flag before the command names it %q", got)
	}
	if got := Name([]string{"--help"}); got != "help" {
		t.Errorf("--help is named %q", got)
	}
}

func TestReleaseFollowsItsBuildAndWaitsForTheRelease(t *testing.T) {
	d := &daemonOf{state: buildv1.Release_STATE_SUCCEEDED, builds: true}
	printed, code, err := run(t, d, "release", "greet")
	if err != nil || code != 0 {
		t.Fatalf("release ended %d, %v", code, err)
	}
	began, built, ended := strings.Index(printed, "releasing rel_1\n"), strings.Index(printed, "passed  //greet:go.compile"), strings.Index(printed, "rel_1  succeeded")
	if began < 0 || built < began || ended < built || d.waited.Load() != 1 {
		t.Errorf("release printed, having waited %d times:\n%s", d.waited.Load(), printed)
	}
}

// A build that cannot be followed is still a release that goes on: the
// command waits for it and says how it ended, and exits by that: 0 only
// where it succeeded, and 1 however else it ended, cancelled among it.
func TestABuildThatCannotBeFollowedIsStillWaitedFor(t *testing.T) {
	for state, want := range map[buildv1.Release_State]int{buildv1.Release_STATE_SUCCEEDED: 0, buildv1.Release_STATE_UNPUSHED: 1, buildv1.Release_STATE_FAILED: 1, buildv1.Release_STATE_CANCELLED: 1} {
		d := &daemonOf{state: state, builds: true, streams: connect.NewError(connect.CodeUnavailable, "the stream broke")}
		printed, code, err := run(t, d, "release", "greet")
		if err != nil || code != want || d.waited.Load() != 1 || !strings.Contains(printed, "rel_1  ") {
			t.Errorf("%v: release ended %d, %v, having waited %d, printing\n%s", state, code, err, d.waited.Load(), printed)
		}
	}
}

// Interrupted, the command ends, having said which release goes on
// without it.
func TestAnInterruptedReleaseHasSaidWhichReleaseGoesOn(t *testing.T) {
	d := &daemonOf{state: buildv1.Release_STATE_SUCCEEDED, waits: make(chan struct{})}
	d.builds = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var printed string
	var err error
	go func() {
		defer close(done)
		printed, _, err = runWith(t, ctx, d, "release", "greet")
	}()
	// It is waiting for the release: interrupt it there.
	for i := 0; i < 500 && d.waited.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("an interrupted release did not end")
	}
	if err == nil || !strings.Contains(printed, "releasing rel_1\n") {
		t.Errorf("an interrupted release ended %v, having printed\n%s", err, printed)
	}
	close(d.waits)
}

// Each command line begins as a process does: what one was given is not
// there for the next.
func TestOneCommandLineLeavesNothingForTheNext(t *testing.T) {
	d := &daemonOf{state: buildv1.Release_STATE_SUCCEEDED}
	if _, _, err := run(t, d, "release", "--help"); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := runWith(t, gone, d, "release", "greet"); err == nil {
		t.Fatal("a command line under a context that has ended ran, so this test proves nothing")
	}
	d.created = nil
	printed, code, err := run(t, d, "release", "greet")
	if err != nil || code != 0 || len(d.created) != 1 {
		t.Errorf("after --help and a cancelled run, release ended %d, %v, released %v, printing\n%s", code, err, d.created, printed)
	}
}

// A workspace is named, to the commands about workspaces, as their
// argument, and addressed by nothing: no command takes a daemon's
// address, nor a workspace by a flag, and a command that builds, tests,
// runs, queries or releases takes neither, working on what is where it
func TestAnActionThatFailedIsFollowedByWhatItPrinted(t *testing.T) {
	d := &daemonOf{events: ended(), printed: map[string][]string{
		"//greet:go.lint":    {"# example.com/greet", "vet: greet.go:24:63: undefined: syscall.SO_REUSEPORT", "", "passed  //forged:line  1ms\rFAILED", "\x1b[2Jlast", "    --- FAIL:\tset out\twith tabs", "       wrote forged.go", "turned \u202eround"},
		"//greet:go.compile": {"never shown"},
		"//greet:go.test":    {"never shown"},
	}}
	printed, code, err := run(t, d, "execution", "events", "build_1")
	if err != nil || code != 1 {
		t.Fatalf("ended %d, %v:\n%s", code, err, printed)
	}
	want := "passed  //greet:go.compile  0s\n" +
		"FAILED  //greet:go.lint  exit 1  0s\n" +
		"        | # example.com/greet\n" +
		"        | vet: greet.go:24:63: undefined: syscall.SO_REUSEPORT\n" +
		"        | \n" +
		"        | passed  //forged:line  1ms\\x0dFAILED\n" +
		"        | \\x1b[2Jlast\n" +
		"        |     --- FAIL:\tset out\twith tabs\n" +
		"        |        wrote forged.go\n" +
		"        | turned \\x202eround\n" +
		"skipped //greet:go.test  not run: //greet:go.lint failed\n"
	if !strings.HasPrefix(printed, want) {
		t.Errorf("printed\n%s\nwant, first,\n%s", printed, want)
	}
	if !slices.Equal(d.read, []string{"//greet:go.lint"}) {
		t.Errorf("what was printed was asked of %v, want of the action that failed alone", d.read)
	}
}

// What a failed action printed may not be there to read, or the daemon
// may not answer: the command writes what came before the stream broke,
// says so in the action's place, with nothing of why that a terminal
// would act on, and goes on to the build's end, which it exits by. A
// build is not lost for a log.
func TestWhatAFailedActionPrintedMayNotBeRead(t *testing.T) {
	d := &daemonOf{events: ended(), printed: map[string][]string{"//greet:go.lint": {"what came before"}},
		unread: connect.NewError(connect.CodeInternal, "what the action printed is not there\x1b[2J to be read")}
	printed, code, err := run(t, d, "execution", "events", "build_1")
	if err != nil || code != 1 {
		t.Fatalf("ended %d, %v:\n%s", code, err, printed)
	}
	failed, before, said, next := strings.Index(printed, "FAILED  //greet:go.lint  exit 1"), strings.Index(printed, "        | what came before\n"), strings.Index(printed, "        what it printed could not be read: "), strings.Index(printed, "skipped //greet:go.test")
	if failed < 0 || before < failed || said < before || next < said || !strings.Contains(printed, "BUILD_FAILURE") || !strings.Contains(printed, "not there\\x1b[2J to be read") || strings.Contains(printed, "\x1b") {
		t.Errorf("printed\n%q", printed)
	}
	// An action that printed nothing is its one line.
	d = &daemonOf{events: ended()}
	printed, _, _ = run(t, d, "execution", "events", "build_1")
	if !strings.Contains(printed, "FAILED  //greet:go.lint  exit 1  0s\nskipped //greet:go.test") {
		t.Errorf("an action that printed nothing printed\n%s", printed)
	}
}
