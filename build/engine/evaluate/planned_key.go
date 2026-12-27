package evaluate

import (
	"context"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// toldContext is what a project's Plan is told of where it is, with the
// root of this evaluation, and it encoded, once for every round.
type toldContext struct {
	context *pluginv1.Context
	encoded []byte
}

// told is what the Plan of the project at ref is told of where it is:
// what analysis told it, at this evaluation's root. It is made once and
// never changed, so every request of the project shares it.
func (p *planner) told(ref model.ProjectRef) (*toldContext, error) {
	if told := p.contexts[ref]; told != nil {
		return told, nil
	}
	context := proto.CloneOf(p.st.projects[ref].context)
	if context == nil {
		context = &pluginv1.Context{}
	}
	context.Root = p.out.Root
	context.ExecutionPlatform = p.out.ExecutionPlatform
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(context)
	if err != nil {
		return nil, err
	}
	told := &toldContext{context: context, encoded: encoded}
	p.contexts[ref] = told
	return told, nil
}

// planKey is the request as it is kept and known by (keyOf), encoded as
// proto.MarshalOptions{Deterministic: true} encodes it, from its
// context already encoded: the same bytes, without encoding the context
// again or copying what its evaluations left.
func planKey(context []byte, request *pluginv1.PlanRequest) []byte {
	size := protowire.SizeTag(1) + protowire.SizeBytes(len(context))
	if root := request.GetRoot(); root != "" {
		size += protowire.SizeTag(2) + protowire.SizeBytes(len(root))
	}
	for _, each := range request.GetEvaluations() {
		size += protowire.SizeTag(3) + protowire.SizeBytes(evaluationKeySize(each))
	}
	key := make([]byte, 0, size)
	key = protowire.AppendTag(key, 1, protowire.BytesType)
	key = protowire.AppendBytes(key, context)
	if root := request.GetRoot(); root != "" {
		key = protowire.AppendTag(key, 2, protowire.BytesType)
		key = protowire.AppendString(key, root)
	}
	for _, each := range request.GetEvaluations() {
		key = protowire.AppendTag(key, 3, protowire.BytesType)
		key = protowire.AppendVarint(key, uint64(evaluationKeySize(each)))
		key = appendString(key, 1, each.GetRoot())
		key = appendString(key, 2, each.GetAction())
		key = appendString(key, 3, each.GetSha256())
		if each.GetSize() != 0 {
			key = protowire.AppendTag(key, 4, protowire.VarintType)
			key = protowire.AppendVarint(key, each.GetSize())
		}
		key = appendString(key, 6, each.GetPath())
	}
	return key
}

// evaluationKeySize is how long what an evaluation left is, as a Plan
// request is kept by it: its root, action, digest, size and the path of
// a file its directory held.
func evaluationKeySize(each *pluginv1.EvaluationResult) int {
	size := 0
	for number, value := range []string{each.GetRoot(), each.GetAction(), each.GetSha256()} {
		if value != "" {
			size += protowire.SizeTag(protowire.Number(number+1)) + protowire.SizeBytes(len(value))
		}
	}
	if each.GetSize() != 0 {
		size += protowire.SizeTag(4) + protowire.SizeVarint(each.GetSize())
	}
	if path := each.GetPath(); path != "" {
		size += protowire.SizeTag(6) + protowire.SizeBytes(len(path))
	}
	return size
}

// appendString appends a string field as proto encodes it: nothing
// where it is empty.
func appendString(key []byte, number protowire.Number, value string) []byte {
	if value == "" {
		return key
	}
	key = protowire.AppendTag(key, number, protowire.BytesType)
	return protowire.AppendString(key, value)
}

// keyedRequest is a request with the bytes it is kept by, which whoever
// made it already knows.
type keyedRequest struct {
	request proto.Message
	key     []byte
}

type keyedKey struct{}

// keyed tells whoever answers request, through ctx, the bytes it is kept
// by (keyOf), so that they are not encoded again.
func keyed(ctx context.Context, request proto.Message, key []byte) context.Context {
	return context.WithValue(ctx, keyedKey{}, keyedRequest{request: request, key: key})
}

// askedOf is the bytes request is kept by: what ctx says of this very
// request, else it encoded.
func askedOf(ctx context.Context, request proto.Message) ([]byte, error) {
	if told, ok := ctx.Value(keyedKey{}).(keyedRequest); ok && told.request == request {
		return told.key, nil
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(keyOf(request))
}
