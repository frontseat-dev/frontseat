package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	connect "connectrpc.com/connect/v2"

	"github.com/frontseat-dev/frontseat/build/execution/program"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/rules"
)

// buildService serves the contract's BuildService over a daemon's
// builds.
type buildService struct {
	buildv1alpha1connect.UnimplementedBuildServiceHandler
	builds *builds
	// asked are the builds each request id made.
	asked requests
}

var _ buildv1alpha1connect.BuildServiceHandler = (*buildService)(nil)

func (s *buildService) CreateBuild(ctx context.Context, req *buildv1.CreateBuildRequest) (*buildv1.CreateBuildResponse, error) {
	profile, err := profileOf(req.GetConfig())
	if err != nil {
		return nil, refuse(connect.CodeInvalidArgument, "PROFILE_UNKNOWN", err.Error())
	}
	op := req.GetOperation()
	if op == buildv1.BuildOperation_BUILD_OPERATION_UNSPECIFIED {
		op = buildv1.BuildOperation_BUILD_OPERATION_BUILD
	}
	if f := req.GetRules(); f != nil && (op != buildv1.BuildOperation_BUILD_OPERATION_CHECK || f.Type != "" && !rules.ValidType(f.Type)) {
		return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "invalid rule filter")
	}
	if _, ok := buildv1.BuildOperation_name[int32(op)]; !ok {
		return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "unknown build operation")
	}
	if ruleOperation(op) && len(req.GetOnly()) != 0 {
		return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "rule operations do not accept action filters")
	}
	if op == buildv1.BuildOperation_BUILD_OPERATION_TEST && req.GetFix() {
		return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "test does not apply fixes")
	}
	if req.GetRecordCheckout() && (op != buildv1.BuildOperation_BUILD_OPERATION_BUILD || req.GetFix() || len(req.GetOnly()) != 0 || len(req.GetTargets()) != 0) {
		return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "record_checkout requires a full workspace build")
	}
	find := func(id string) (*build, bool) {
		r, err := s.builds.get(id)
		return r, err == nil
	}
	// A build asked for again is the one its request made, whatever the
	// directory is now: only one made is held to it.
	r, err := once(&s.asked, req.GetRequestId(), find, func() (*build, string, error) {
		if _, _, err := sourceOf(s.builds.workspace, nil); err != nil {
			return nil, "", refuse(connect.CodeFailedPrecondition, "WORKSPACE_NOT_READY", err.Error())
		}
		r, err := s.builds.create(ctx, profile, req.GetTargets(), req.GetOnly(), req.GetFix(), op, req.GetRules(), nil, nil, req.GetRecordCheckout())
		switch {
		case errors.Is(err, errStopped):
			return nil, "", refuse(connect.CodeUnavailable, "DAEMON_ENDING", err.Error())
		case err != nil:
			return nil, "", connect.NewError(connect.CodeInternal, err.Error())
		}
		return r, r.snapshot().GetId(), nil
	})
	if err != nil {
		return nil, err
	}
	return &buildv1.CreateBuildResponse{Build: r.snapshot()}, nil
}

func (s *buildService) find(id string) (*build, error) {
	r, err := s.builds.get(id)
	if errors.Is(err, errNotFound) {
		return nil, refuse(connect.CodeNotFound, "BUILD_NOT_FOUND", "no build has the id asked for")
	}
	return r, err
}

func (s *buildService) DescribeBuild(_ context.Context, req *buildv1.DescribeBuildRequest) (*buildv1.DescribeBuildResponse, error) {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return nil, err
	}
	return &buildv1.DescribeBuildResponse{Build: r.snapshot()}, nil
}

func (s *buildService) ListBuilds(_ context.Context, req *buildv1.ListBuildsRequest) (*buildv1.ListBuildsResponse, error) {
	listed, next, err := paged(s.builds.list(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &buildv1.ListBuildsResponse{NextPageToken: next}
	for _, r := range listed {
		out.Builds = append(out.Builds, r.snapshot())
	}
	return out, nil
}

func (s *buildService) CancelBuild(_ context.Context, req *buildv1.CancelBuildRequest) (*buildv1.CancelBuildResponse, error) {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return nil, err
	}
	r.cancel()
	return &buildv1.CancelBuildResponse{Build: r.snapshot()}, nil
}

func (s *buildService) WaitBuild(ctx context.Context, req *buildv1.WaitBuildRequest) (*buildv1.WaitBuildResponse, error) {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return nil, err
	}
	if !r.wait(ctx.Done()) {
		return nil, ctx.Err()
	}
	return &buildv1.WaitBuildResponse{Build: r.snapshot()}, nil
}

func (s *buildService) StreamBuildEvents(ctx context.Context, req *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return err
	}
	next := req.GetFromSequence()
	if next < 1 {
		next = 1
	}
	// Whether it ended and its last event are read together.
	if ran := r.snapshot(); ran.GetState() != buildv1.Build_STATE_RUNNING && next > ran.GetLastSequence() {
		return refuse(connect.CodeOutOfRange, "SEQUENCE_OUT_OF_RANGE", fmt.Sprintf("the build's last event is %d", ran.GetLastSequence()))
	}
	for {
		events, ended, changed := r.since(next)
		for rest := events; len(rest) > 0; {
			sent := rest[:bounded(rest)]
			if err := stream.Send(&buildv1.StreamBuildEventsResponse{Events: sent}); err != nil {
				return err
			}
			next += int64(len(sent))
			rest = rest[len(sent):]
		}
		if ended && len(events) == 0 {
			return nil
		}
		if ended {
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// bounded is how many of the events, from the first, one response holds:
// the first whatever its size, and those after it while they keep the
// response under partAtMost.
func bounded(events []*buildv1.BuildEvent) int {
	size := 0
	for i, e := range events {
		size += inList(e)
		if i > 0 && size > partAtMost {
			return i
		}
	}
	return len(events)
}

func (s *buildService) ListBuildActions(_ context.Context, req *buildv1.ListBuildActionsRequest) (*buildv1.ListBuildActionsResponse, error) {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return nil, err
	}
	listed, next, err := paged(r.actions(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &buildv1.ListBuildActionsResponse{Actions: listed, NextPageToken: next}, nil
}

// part is how much of what an action printed is sent at once, in bytes:
// what Buildbarn sends of a blob at once. A line longer than that is
// sent as several, each a part at most, as program.Lines cuts it.
const part = program.LineAtMost

func (s *buildService) StreamBuildLogs(ctx context.Context, req *buildv1.StreamBuildLogsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildLogsServerStream) error {
	return s.logs(ctx, req, stream.Send)
}

// logs sends what one action printed, in parts of lines. It is read as
// it is sent, so that what is held of it is a part, however much the
// action printed and however long its lines.
func (s *buildService) logs(ctx context.Context, req *buildv1.StreamBuildLogsRequest, send func(*buildv1.StreamBuildLogsResponse) error) error {
	r, err := s.find(req.GetBuildId())
	if err != nil {
		return err
	}
	for _, action := range r.actions() {
		if action.GetLabel() != req.GetLabel() {
			continue
		}
		// Both streams are opened before any of either is sent: an
		// action whose output is not there is an error, and no part of
		// it.
		streams := []struct {
			of     typev1.LogStream
			digest *buildv1.Digest
			from   io.ReadCloser
		}{{of: typev1.LogStream_LOG_STREAM_STDOUT, digest: action.GetStdout()}, {of: typev1.LogStream_LOG_STREAM_STDERR, digest: action.GetStderr()}}
		for i := range streams {
			if streams[i].from, err = r.printed(streams[i].digest); err != nil {
				return refuse(connect.CodeNotFound, "LOG_NOT_KEPT", fmt.Sprintf("what %s printed is no longer kept", action.GetLabel()))
			}
			if streams[i].from != nil {
				defer streams[i].from.Close()
			}
		}
		sending := parts{send: send}
		for _, stream := range streams {
			if stream.from == nil {
				continue
			}
			if err := program.Lines(ctx, stream.from, func(line []byte, continues bool) error { return sending.add(stream.of, line, continues) }); err != nil {
				if errors.Is(err, program.ErrUnread) {
					return connect.NewError(connect.CodeInternal, err.Error())
				}
				return err
			}
		}
		return sending.flush()
	}
	return refuse(connect.CodeNotFound, "ACTION_NOT_FOUND", "the build has no action of that label")
}

// parts gathers lines into parts and sends each as it fills.
type parts struct {
	send func(*buildv1.StreamBuildLogsResponse) error
	held []*typev1.LogLine
	size int
}

// add gathers a line, or a part of one that continues, sending what was
// gathered first where the line would make it more than a part. What of
// the line is not UTF-8, which a message's text has to be, is given as
// U+FFFD, as Docker gives it.
func (p *parts) add(stream typev1.LogStream, text []byte, continues bool) error {
	line := &typev1.LogLine{Stream: stream, Text: strings.ToValidUTF8(string(text), "\uFFFD"), Continues: continues}
	if len(p.held) > 0 && p.size+sent(line) > part {
		if err := p.flush(); err != nil {
			return err
		}
	}
	p.held, p.size = append(p.held, line), p.size+sent(line)
	return nil
}

// flush sends what was gathered, if anything was.
func (p *parts) flush() error {
	if len(p.held) == 0 {
		return nil
	}
	err := p.send(&buildv1.StreamBuildLogsResponse{Lines: p.held})
	p.held, p.size = nil, 0
	return err
}

// sent is no less than the bytes a line is in a message: its text, and
// what names it, its stream and its length.
func sent(line *typev1.LogLine) int { return len(line.GetText()) + 16 }
