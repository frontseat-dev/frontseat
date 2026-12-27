package buildclient

import (
	"context"
	"iter"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/internal/transport"
)

// RunRequest is a program to build and run.
type RunRequest struct {
	// Target selects a project with one program (//app), a program by
	// name (//app:server), or a full action label (//app:custom.server).
	Target string
	// Arguments are what the program is given.
	Arguments []string
	// Config is the configuration the program is built with:
	// PROFILE_DEVELOPMENT, the default where it is unspecified, or
	// PROFILE_PRODUCTION.
	Config typev1.Profile
	// RequestID makes the request safe to send again, as
	// BuildRequest.RequestID does a build's: one sent again with the
	// same id is the run the first made.
	RequestID string
}

// Run is one run of a program, by its id: the program is built, then
// run where the daemon is.
type Run struct {
	id string
	// buildID is the id of the build of what the program is made of,
	// where it is known without asking: empty for a run by its id alone.
	buildID string
	client  *Client
}

// ID is the run's id, as the build daemon gave it: "run_" and more.
func (r *Run) ID() string { return r.id }

// BuildID is the id of the build of what the program is made of: as
// Run was answered, or, for a run by its id alone, as the build
// daemon describes it.
func (r *Run) BuildID(ctx context.Context) (string, error) {
	if r.buildID != "" {
		return r.buildID, nil
	}
	said, err := r.Describe(ctx)
	if err != nil {
		return "", err
	}
	return said.GetBuildId(), nil
}

// Run builds a program of the build root and runs it, and returns the
// run at once. The program is the build daemon's: it goes on until it
// ends or the run is cancelled, whether or not it is followed.
func (client *Client) Run(ctx context.Context, request RunRequest) (*Run, error) {
	created, err := client.runs.CreateRun(ctx, &buildv1.CreateRunRequest{Target: request.Target, Arguments: request.Arguments, Config: request.Config, RequestId: request.RequestID})
	if err != nil {
		return nil, err
	}
	run := client.RunByID(created.GetRun().GetId())
	run.buildID = created.GetRun().GetBuildId()
	return run, nil
}

// Runs are the daemon's runs of programs, newest first: each that
// has not ended, and the newest of those that have, asked for a page at
// a time as they are read.
func (client *Client) Runs(ctx context.Context) iter.Seq2[*buildv1.Run, error] {
	return transport.Paged(func(token string) ([]*buildv1.Run, string, error) {
		page, err := client.runs.ListRuns(ctx, &buildv1.ListRunsRequest{PageToken: token})
		return page.GetRuns(), page.GetNextPageToken(), err
	})
}

// RunByID is the daemon's run of an id. Nothing is asked of the
// build daemon until a call is made.
func (client *Client) RunByID(id string) *Run { return &Run{id: id, client: client} }

// Describe returns the run as it is now.
func (r *Run) Describe(ctx context.Context) (*buildv1.Run, error) {
	said, err := r.client.runs.DescribeRun(ctx, &buildv1.DescribeRunRequest{RunId: r.id})
	return said.GetRun(), err
}

// Wait returns the run once it has ended.
func (r *Run) Wait(ctx context.Context) (*buildv1.Run, error) {
	said, err := r.client.runs.WaitRun(ctx, &buildv1.WaitRunRequest{RunId: r.id})
	return said.GetRun(), err
}

// Cancel cancels the run: its build is stopped, or its program ended. It
// returns at once, with the run as it is then; Wait returns once it has
// ended.
func (r *Run) Cancel(ctx context.Context) (*buildv1.Run, error) {
	said, err := r.client.runs.CancelRun(ctx, &buildv1.CancelRunRequest{RunId: r.id})
	return said.GetRun(), err
}

// Logs are the lines the program prints, each as it prints it, to its
// end. Where the stream breaks, the error comes last.
func (r *Run) Logs(ctx context.Context) iter.Seq2[*typev1.LogLine, error] {
	return flattened(func() (stream[*buildv1.StreamRunLogsResponse], error) {
		return r.client.runs.StreamRunLogs(ctx, &buildv1.StreamRunLogsRequest{RunId: r.id})
	}, (*buildv1.StreamRunLogsResponse).GetLines)
}
