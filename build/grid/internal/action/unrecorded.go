//go:build !frontseat_observation || !linux || (!arm64 && !amd64)

package action

import (
	"context"
	"os/exec"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
)

type recording struct{}

func (*bridge) attach(*exec.Cmd) error                           { return nil }
func (*recording) finish(context.Context, *pb.RunResponse) error { return nil }
func (*recording) closeRecording()                               {}
