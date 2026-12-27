package cmd

import (
	"context"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// recorded is a daemon that keeps one build that failed, and one run.
type recorded struct {
	programs
	from      int64
	cancelled string
}

func (r *recorded) DescribeBuild(_ context.Context, req *buildv1.DescribeBuildRequest) (*buildv1.DescribeBuildResponse, error) {
	return &buildv1.DescribeBuildResponse{Build: &buildv1.Build{Id: req.GetBuildId(), State: buildv1.Build_STATE_FAILED, ExitCode: buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE, Failure: "1 action failed"}}, nil
}

func (r *recorded) ListBuildActions(context.Context, *buildv1.ListBuildActionsRequest) (*buildv1.ListBuildActionsResponse, error) {
	return &buildv1.ListBuildActionsResponse{Actions: []*buildv1.ActionResult{
		{Label: "//greeter:go.compile", Outcome: buildv1.Outcome_OUTCOME_FAILED, ExitCode: 1},
		{Label: "//greeter:go.test", Outcome: buildv1.Outcome_OUTCOME_SKIPPED, Message: "//greeter:go.compile failed"},
	}}, nil
}

func (r *recorded) StreamBuildLogs(_ context.Context, req *buildv1.StreamBuildLogsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildLogsServerStream) error {
	if req.GetLabel() != "//greeter:go.compile" {
		return connect.NewError(connect.CodeNotFound, "the build has planned no such action")
	}
	return stream.Send(&buildv1.StreamBuildLogsResponse{Lines: []*typev1.LogLine{{Text: "main.go:14:9: undefined: greet"}}})
}

func (r *recorded) StreamBuildEvents(_ context.Context, req *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	r.from = req.GetFromSequence()
	return r.programs.StreamBuildEvents(context.Background(), req, stream)
}

func (r *recorded) DescribeRun(_ context.Context, req *buildv1.DescribeRunRequest) (*buildv1.DescribeRunResponse, error) {
	return &buildv1.DescribeRunResponse{Run: &buildv1.Run{Id: req.GetRunId(), Target: "//x:go.run/x", State: buildv1.Run_STATE_SUCCEEDED, ExitCode: 2}}, nil
}

func (r *recorded) DescribeRelease(_ context.Context, req *buildv1.DescribeReleaseRequest) (*buildv1.DescribeReleaseResponse, error) {
	return &buildv1.DescribeReleaseResponse{Release: &buildv1.Release{Id: req.GetReleaseId(), BuildId: "build_7", State: buildv1.Release_STATE_FAILED, Failure: "missing tag"}}, nil
}
func (r *recorded) CancelRelease(_ context.Context, req *buildv1.CancelReleaseRequest) (*buildv1.CancelReleaseResponse, error) {
	r.cancelled = req.GetReleaseId()
	return &buildv1.CancelReleaseResponse{Release: &buildv1.Release{Id: r.cancelled}}, nil
}
func TestExecutionDescribesBuildsRunsAndReleases(t *testing.T) {
	r := &recorded{programs: programs{prints: []string{"hello"}}}
	at := serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterRunServiceHandler(api, r)
		buildv1alpha1connect.RegisterBuildServiceHandler(api, r)
		buildv1alpha1connect.RegisterReleaseServiceHandler(api, r)
	})
	if _, _, err := runAt(t, context.Background(), at, "execution", "cancel", "rel_7"); err != nil || r.cancelled != "rel_7" {
		t.Fatalf("cancelled %q: %v", r.cancelled, err)
	}
	if _, _, err := runAt(t, context.Background(), at, "execution", "logs", "build_7"); err == nil || !strings.Contains(err.Error(), "execution logs build_7 //greeter:go.compile") {
		t.Fatalf("missing action suggestion: %v", err)
	}
	for want, args := range map[string][]string{
		"rel_7  FAILED: missing tag\n  build  build_7\n":                                                     {"execution", "describe", "rel_7"},
		"build_7  BUILD_FAILURE\n  1 action failed\n":                                                        {"execution", "describe", "build_7"},
		"FAILED  //greeter:go.compile  exit 1  0s\nskipped //greeter:go.test  //greeter:go.compile failed\n": {"execution", "actions", "build_7"},
		"main.go:14:9: undefined: greet\n":                                                                   {"execution", "logs", "build_7", "//greeter:go.compile"},
		"run_3  exited 2  //x:go.run/x\n":                                                                    {"execution", "describe", "run_3"},
		"hello\n":                                                                                            {"execution", "logs", "run_3"},
	} {
		printed, code, err := runAt(t, context.Background(), at, args...)
		if err != nil || code != 0 || printed != want {
			t.Errorf("%v printed %q, exit %d, %v; want %q", args, printed, code, err, want)
		}
	}
	if _, _, err := runAt(t, context.Background(), at, "execution", "logs", "build_7", "//greeter:go.test"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("the logs of an action the build did not plan: %v", err)
	}
	if _, _, err := runAt(t, context.Background(), at, "execution", "events", "build_7", "--from", "12"); err != nil || r.from != 12 {
		t.Errorf("execution events --from 12 asked from %d: %v", r.from, err)
	}
}
