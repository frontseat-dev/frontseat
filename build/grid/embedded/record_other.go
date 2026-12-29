//go:build !linux && !darwin

package embedded

import (
	"context"
	"errors"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	rcas "github.com/buildbarn/bb-remote-execution/pkg/cas"
)

func recordingAvailable() bool { return false }

func (*Runner) record(context.Context, rcas.BlobUploader, executeAction) (*re.ActionResult, error) {
	return nil, errors.New("embedded recording is unsupported on this platform")
}

// Without a host memory probe, admit a single default action at a time.
func physicalMemory() int64 { return 1 << 30 }
