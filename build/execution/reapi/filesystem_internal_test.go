//go:build frontseat_observation

package reapi

import (
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestFilesystemTraceUsesOnlyStagedInputs(t *testing.T) {
	root, blobs := inputsOf(t, "home/config", "src/main", "alias->nested/link", "nested/link->../src", "held/data",
		"cycle->cycle", "escape->../src", "absolute->/src", "via->alias/../home", "back->src/..", "dangling->absent")
	// Omit a directory held remotely. Classifying it must not require a grid.
	for i, b := range blobs {
		var dir repb.Directory
		if proto.Unmarshal(b.Contents, &dir) == nil && len(dir.Files) == 1 && dir.Files[0].Name == "data" {
			blobs = append(blobs[:i], blobs[i+1:]...)
			break
		}
	}
	made := description{root: root, blobs: blobs}
	record := func(report map[string]any) map[string]int64 {
		t.Helper()
		payload, err := structpb.NewStruct(map[string]any{"frontseat.filesystem.v1": report})
		if err != nil {
			t.Fatal(err)
		}
		a, err := anypb.New(payload)
		if err != nil {
			t.Fatal(err)
		}
		done := &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{a}}}
		rec := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
		_, span := provider.Tracer("test").Start(t.Context(), "grid")
		traceFilesystem(span, made, done)
		span.End()
		values := map[string]int64{}
		for _, attr := range rec.Ended()[0].Attributes() {
			values[string(attr.Key)] = attr.Value.AsInt64()
		}
		return values
	}
	got := record(map[string]any{
		"opened":       []any{"src/main", "home/config", "home/new", "tmp/object", "alias/main", "held/data", "via/config", "back/src/main"},
		"lookedUp":     []any{"home/config"},
		"rootedLookup": []any{"home/config", "optional.h"},
		"missing":      []any{"home/new", "optional.h", "src/main"},
	})
	for kind, want := range map[string]int64{"staged": 5, "unstaged": 2, "missing": 2, "unknown": 2} {
		if got["filesystem."+kind] != want {
			t.Errorf("%s want %d in %v", kind, want, got)
		}
	}
	parents := record(map[string]any{"resolvedDirectory": []any{"alias", "src"}, "unresolvedParent": []any{"."}, "directoryMutation": []any{"src"}})
	if parents["filesystem.staged"] != 2 || parents["filesystem.unknown"] != 1 || parents["filesystem.directory_mutation"] != 1 {
		t.Errorf("parents: %v", parents)
	}
	unsafeLinks := record(map[string]any{"opened": []any{"cycle/main", "escape/main", "absolute/main"}})
	if unsafeLinks["filesystem.unknown"] != 3 {
		t.Errorf("unsafe links: %v", unsafeLinks)
	}
	links := record(map[string]any{"lookedUp": []any{"dangling"}, "missing": []any{"alias/absent"}})
	if links["filesystem.unknown"] != 1 || links["filesystem.missing"] != 1 {
		t.Errorf("dangling link and absent child: %v", links)
	}
	io := record(map[string]any{"readBeforeWrite": []any{"src/main"}, "written": []any{"src/main", "tmp/object"}, "readAfterWrite": []any{"src/main", "tmp/object"}})
	if io["filesystem.read_before_write"] != 1 || io["filesystem.written"] != 2 || io["filesystem.read_after_write"] != 2 {
		t.Errorf("I/O counts: %v", io)
	}
	mappings := record(map[string]any{"mapped": []any{"src/main", "home/config"}, "mappedWritable": []any{"src/main"}, "readOrderUnknown": []any{"src/main"}})
	if mappings["filesystem.mapped"] != 2 || mappings["filesystem.mapped_writable"] != 1 || mappings["filesystem.read_order_unknown"] != 1 || mappings["filesystem.read_before_write"] != 0 {
		t.Errorf("mapping counts: %v", mappings)
	}
	attempts := record(map[string]any{"attemptedMutation": []any{"src/main", "lock"}, "renamed": []any{"src", "dst", "dst", "final"}, "missingMutation": []any{"absent", "other"}, "uncertainMutation": []any{"bad"}, "attemptedExec": []any{"program"}})
	if attempts["filesystem.attempted_mutation"] != 2 || attempts["filesystem.renamed"] != 2 || attempts["filesystem.missing_mutation"] != 2 || attempts["filesystem.uncertain_mutation"] != 1 || attempts["filesystem.attempted_exec"] != 1 || attempts["filesystem.staged"] != 0 || attempts["filesystem.unstaged"] != 0 {
		t.Errorf("attempts must not imply successful reads: %v", attempts)
	}
	if got := record(map[string]any{"renamed": []any{"src"}}); len(got) != 0 {
		t.Errorf("accepted incomplete rename: %v", got)
	}
	for _, bad := range []any{[]any{"../outside"}, []any{""}, []any{42}, "bad"} {
		if got := record(map[string]any{"opened": bad}); len(got) != 0 {
			t.Errorf("invalid report %v counted as %v", bad, got)
		}
	}
}
