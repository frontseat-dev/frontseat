//go:build !frontseat_observation

package reapi

import (
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"go.opentelemetry.io/otel/trace"
)

func traceFilesystem(trace.Span, description, *repb.ActionResult) {}
