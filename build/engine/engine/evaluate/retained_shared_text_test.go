package evaluate

import (
	"bytes"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// modulePlan is what a plugin plans of a module: an action whose command
// holds the module's own path and a script that may be every module's.
func modulePlan(module, script string) *pluginv1.PlanResponse {
	return &pluginv1.PlanResponse{Actions: []*pluginv1.Action{{
		Name: "evaluate/graph",
		Command: &pluginv1.Command{
			Arguments:   []string{"sh", "-c", script, module},
			Environment: map[string]string{"GOCACHE": module + "/_evaluated"},
		},
	}}}
}

// keptAnswer keeps an answer as a plugin that wrote it would have it
// kept.
func keptAnswer(t *testing.T, a *Answers, key string, response *pluginv1.PlanResponse) {
	t.Helper()
	written, err := proto.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	a.keep(key, written, response, nil)
}

// keptOf keeps the plans of two modules and says how many bytes the
// session counts of them.
func keptOf(t *testing.T, first, second string) int64 {
	t.Helper()
	p := &retainedEngine{answers: &Answers{}}
	for i, script := range []string{first, second} {
		keptAnswer(t, p.answers, fmt.Sprint(i), modulePlan(fmt.Sprintf("m%04d", i), script))
	}
	return p.retainedUsage().WireBytes
}

// Two modules whose actions hold the same script keep it, and are
// counted for it, once. The control: two scripts of the same length that
// differ by a letter are each kept and counted.
func TestTwoModulesThatHoldTheSameTextKeepItOnce(t *testing.T) {
	script := strings.Repeat("go list -f '{{.ImportPath}}' ./... \n", 40)
	other := "x" + script[1:]
	same, differ := keptOf(t, script, script), keptOf(t, script, other)
	if differ-same != int64(len(script)) {
		t.Fatalf("the same script is counted %d bytes less than two that differ, not the %d it is long", differ-same, len(script))
	}
}

// What a session keeps of a text many answers hold is in memory once,
// and let go once nothing holds it: the Go heap, and not only the count,
// holds a thousand answers that share a script to about one script, and
// the control, a thousand scripts that differ, to all of them, until
// those answers are let go, when none of the thousand stays.
func TestATextManyAnswersHoldIsInMemoryOnceAndLetGoWithThem(t *testing.T) {
	const answers, long = 1000, 4096
	heap := func() int64 {
		var stats runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	grown := func(script func(int) string) (kept, after int64) {
		before := heap()
		a := &Answers{}
		for i := range answers {
			keptAnswer(t, a, fmt.Sprint(i), modulePlan(fmt.Sprintf("m%04d", i), script(i)))
		}
		kept = heap() - before
		runtime.KeepAlive(a)
		a.kept = nil
		return kept, heap() - before
	}
	shared := strings.Repeat("s", long)
	same, _ := grown(func(int) string { return shared })
	differ, released := grown(func(i int) string { return fmt.Sprintf("%04d", i) + shared[4:] })
	t.Logf("a thousand answers keep %d bytes of the heap sharing a script of %d bytes, %d each holding its own, and %d once let go", same, long, differ, released)
	if same > answers*long/4 {
		t.Errorf("a thousand answers that share a script of %d bytes keep %d bytes of the heap", long, same)
	}
	if differ < answers*long {
		t.Errorf("the control: a thousand scripts of %d bytes that differ keep %d bytes of the heap", long, differ)
	}
	if released > answers*long/4 {
		t.Errorf("once no answer holds them, %d bytes of a thousand scripts of %d bytes are still kept", released, long)
	}
}

// A message kept is given back byte for byte as protobuf wrote it,
// whatever its fields: a text at the length that is shared and one a
// byte shorter, long keys and values of a map, a field of a oneof, bytes,
// a field no type says and a message that ends where it should not.
func TestAMessageKeptIsGivenBackAsItWasWritten(t *testing.T) {
	long := strings.Repeat("k", sharedFrom)
	message := &pluginv1.PlanResponse{Actions: []*pluginv1.Action{
		{
			Name: long[1:],
			Command: &pluginv1.Command{
				Arguments:   []string{long, long[1:], "", long + "x"},
				Environment: map[string]string{long: long, "short": long + "y", long + "z": "short"},
				Directory:   long,
			},
			Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Covers: []*pluginv1.Coverage{{Root: long, Output: long}}}},
		},
		{Name: long, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
	}}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	request, err := proto.Marshal(&pluginv1.PlanRequest{Root: long, Evaluations: []*pluginv1.EvaluationResult{{Root: long, Content: []byte(long)}}})
	if err != nil {
		t.Fatal(err)
	}
	unknown := protowire.AppendString(protowire.AppendTag(slices.Clone(wire), 9999, protowire.BytesType), long)
	broken := append(protowire.AppendTag(slices.Clone(wire), 1, protowire.BytesType), 0x7f, 'x')
	for name, each := range map[string]struct {
		wire   []byte
		desc   protoreflect.MessageDescriptor
		shared int
	}{
		"every kind of field":          {wire, message.ProtoReflect().Descriptor(), 10},
		"bytes":                        {request, (&pluginv1.PlanRequest{}).ProtoReflect().Descriptor(), 3},
		"a field no type says":         {unknown, message.ProtoReflect().Descriptor(), 10},
		"a message that ends too soon": {broken, message.ProtoReflect().Descriptor(), 10},
	} {
		kept := keepWire(each.wire, each.desc)
		if !bytes.Equal(kept.bytes(), each.wire) {
			t.Errorf("%s: kept is given back otherwise", name)
		}
		if len(kept.shared) != each.shared {
			t.Errorf("%s: %d texts are shared, not %d", name, len(kept.shared), each.shared)
		}
	}
}
