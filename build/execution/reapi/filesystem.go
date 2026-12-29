//go:build frontseat_observation

package reapi

import (
	"strings"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// Diagnostic counts only. Presence in the original input tree says nothing
// about whether the command read a file before overwriting it.
func traceFilesystem(span trace.Span, made description, done *repb.ActionResult) {
	if !span.IsRecording() {
		return
	}
	for _, item := range done.GetExecutionMetadata().GetAuxiliaryMetadata() {
		var s structpb.Struct
		if !item.MessageIs(&s) || len(item.Value) > 64<<10 || item.UnmarshalTo(&s) != nil {
			continue
		}
		report := s.Fields["frontseat.filesystem.v1"].GetStructValue()
		if report == nil {
			continue
		}
		local := stagedRoot{made: inputBlobs(made.blobs)}
		top, err := local.directory(made.root)
		if err != nil {
			return
		}
		counts, ok := filesystemCounts(top, report)
		if ok {
			span.SetAttributes(
				attribute.Int("filesystem.staged", counts.staged),
				attribute.Int("filesystem.unstaged", counts.unstaged),
				attribute.Int("filesystem.missing", counts.missing),
				attribute.Int("filesystem.unknown", counts.unknown),
				attribute.Int("filesystem.read_before_write", counts.before),
				attribute.Int("filesystem.written", counts.written),
				attribute.Int("filesystem.read_after_write", counts.after),
				attribute.Int("filesystem.mapped", counts.mapped),
				attribute.Int("filesystem.mapped_writable", counts.writable),
				attribute.Int("filesystem.read_order_unknown", counts.uncertain),
				attribute.Int("filesystem.attempted_mutation", counts.attempted),
				attribute.Int("filesystem.renamed", counts.renamed),
				attribute.Int("filesystem.missing_mutation", counts.missingMutation),
				attribute.Int("filesystem.directory_mutation", counts.directoryMutation),
				attribute.Int("filesystem.uncertain_mutation", counts.failed),
				attribute.Int("filesystem.attempted_exec", counts.programs),
			)
		}
		return
	}
}

type pathCounts struct {
	staged, unstaged, missing, unknown                    int
	before, written, after                                int
	mapped, writable, uncertain                           int
	attempted, renamed, missingMutation, failed, programs int
	directoryMutation                                     int
}

func filesystemCounts(top execution.Staged, report *structpb.Struct) (pathCounts, bool) {
	var counts pathCounts
	// Count each name once for successful operations, separately from misses.
	type event struct{ name, kind string }
	seen := map[event]bool{}
	root := execution.NewAccessTree(top)
	for kind, list := range report.Fields {
		if list.GetListValue() == nil {
			return pathCounts{}, false
		}
		switch kind {
		case "renamed", "linked":
			if len(list.GetListValue().Values)%2 != 0 {
				return pathCounts{}, false
			}
			if kind == "renamed" {
				counts.renamed = len(list.GetListValue().Values) / 2
			}
		case "opened", "listed", "lookedUp", "resolvedDirectory":
			kind = "present"
		case "rootedLookup", "directoryMutation", "notDirectory", "uncertainLookup", "unresolvedParent", "missing", "readBeforeWrite", "written", "readAfterWrite", "mapped", "mappedWritable", "readOrderUnknown", "attemptedMutation", "missingMutation", "uncertainMutation", "attemptedExec":
		default:
			return pathCounts{}, false
		}
		for _, v := range list.GetListValue().Values {
			name := v.GetStringValue()
			if name == "" || (name != "." && !plainPath(name)) || strings.IndexByte(name, 0) >= 0 {
				return pathCounts{}, false
			}
			// Rooted lookups qualify an existing open or miss.
			if kind == "renamed" || kind == "linked" || kind == "rootedLookup" {
				continue
			}
			key := event{name, kind}
			if seen[key] {
				continue
			}
			seen[key] = true
			switch kind {
			case "directoryMutation":
				counts.directoryMutation++
				continue
			case "unresolvedParent", "notDirectory", "uncertainLookup":
				counts.unknown++
				continue
			case "attemptedExec":
				counts.programs++
				continue
			case "attemptedMutation":
				counts.attempted++
				continue
			case "missingMutation":
				counts.missingMutation++
				continue
			case "uncertainMutation":
				counts.failed++
				continue
			case "mapped":
				counts.mapped++
				continue
			case "mappedWritable":
				counts.writable++
				continue
			case "readOrderUnknown":
				counts.uncertain++
				continue
			case "readBeforeWrite":
				counts.before++
				continue
			case "written":
				counts.written++
				continue
			case "readAfterWrite":
				counts.after++
				continue
			}
			missing := kind == "missing"
			found, known := root.Present(name)
			switch {
			case !known || (missing && found):
				counts.unknown++
			case missing:
				counts.missing++
			case found:
				counts.staged++
			default:
				counts.unstaged++
			}
		}
	}
	return counts, true
}
