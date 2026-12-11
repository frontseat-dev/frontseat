package evaluate

import (
	"bytes"
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// aPlanRequest is a Plan request with every part a key is made of.
func aPlanRequest() *pluginv1.PlanRequest {
	return &pluginv1.PlanRequest{
		Context: &pluginv1.Context{Root: "/slot/build/action/root", Tools: map[string]string{"go": "1.27", "rust": "1.90"}},
		Root:    "app",
		Evaluations: []*pluginv1.EvaluationResult{
			{Root: "app", Action: "evaluate/linux-amd64", Sha256: "aa", Size: 3, Content: []byte("one")},
			{Root: "app", Action: "evaluate/darwin-arm64", Sha256: "bb", Size: 3, Content: []byte("two")},
			{Root: "app", Action: "evaluate/darwin-arm64", Sha256: "cc", Size: 5, Content: []byte("three"), Path: "_evaluated/1a/main-d"},
		},
	}
}

// encodedKey is the key of request made as the planner makes it.
func encodedKey(t *testing.T, request *pluginv1.PlanRequest) []byte {
	t.Helper()
	context, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.GetContext())
	if err != nil {
		t.Fatal(err)
	}
	return planKey(context, request)
}

func TestAPlanRequestsKeyIsItsKeptRequestEncoded(t *testing.T) {
	for name, request := range map[string]*pluginv1.PlanRequest{
		"whole":                    aPlanRequest(),
		"at the repository's root": func() *pluginv1.PlanRequest { r := aPlanRequest(); r.Root = ""; return r }(),
		"told nothing":             func() *pluginv1.PlanRequest { r := aPlanRequest(); r.Context = &pluginv1.Context{}; return r }(),
		"of no evaluation":         func() *pluginv1.PlanRequest { r := aPlanRequest(); r.Evaluations = nil; return r }(),
		"of an evaluation that left nothing": func() *pluginv1.PlanRequest {
			r := aPlanRequest()
			r.Evaluations[0] = &pluginv1.EvaluationResult{}
			return r
		}(),
	} {
		want, err := proto.MarshalOptions{Deterministic: true}.Marshal(keyOf(request))
		if err != nil {
			t.Fatal(err)
		}
		if got := encodedKey(t, request); !bytes.Equal(got, want) {
			t.Errorf("%s: the key is %x, not the kept request encoded, %x", name, got, want)
		}
	}
}

func TestAPlanRequestsKeyChangesWithEachPartItIsKeptBy(t *testing.T) {
	base := encodedKey(t, aPlanRequest())
	for name, change := range map[string]func(*pluginv1.PlanRequest){
		"what it is told":        func(r *pluginv1.PlanRequest) { r.Context.Tools["go"] = "1.26" },
		"the root it is told":    func(r *pluginv1.PlanRequest) { r.Context.Root = "/elsewhere" },
		"its project's root":     func(r *pluginv1.PlanRequest) { r.Root = "lib" },
		"an evaluation's root":   func(r *pluginv1.PlanRequest) { r.Evaluations[1].Root = "lib" },
		"an evaluation's action": func(r *pluginv1.PlanRequest) { r.Evaluations[1].Action = "evaluate/tests/linux-amd64" },
		"an evaluation's digest": func(r *pluginv1.PlanRequest) { r.Evaluations[1].Sha256 = "cc" },
		"an evaluation's size":   func(r *pluginv1.PlanRequest) { r.Evaluations[1].Size = 4 },
		"a file's path":          func(r *pluginv1.PlanRequest) { r.Evaluations[2].Path = "_evaluated/2b/main-d" },
		"a result made a file":   func(r *pluginv1.PlanRequest) { r.Evaluations[1].Path = "_evaluated/b" },
		"an evaluation more":     func(r *pluginv1.PlanRequest) { r.Evaluations = append(r.Evaluations, &pluginv1.EvaluationResult{}) },
		"an evaluation fewer":    func(r *pluginv1.PlanRequest) { r.Evaluations = r.Evaluations[:1] },
		"its evaluations' order": func(r *pluginv1.PlanRequest) { r.Evaluations[0], r.Evaluations[1] = r.Evaluations[1], r.Evaluations[0] },
	} {
		request := aPlanRequest()
		change(request)
		if bytes.Equal(encodedKey(t, request), base) {
			t.Errorf("a request that changed %s has the key it had", name)
		}
	}
	// The control: what an evaluation left is kept by its digest, so its
	// content alone, which the digest says, changes nothing.
	request := aPlanRequest()
	request.Evaluations[1].Content = []byte("else")
	if !bytes.Equal(encodedKey(t, request), base) {
		t.Error("a request whose content alone changed has another key")
	}
}

func TestAKeyToldIsTakenOnlyForTheRequestItIsOf(t *testing.T) {
	request, other := aPlanRequest(), aPlanRequest()
	other.Root = "lib"
	told := []byte("told")
	ctx := keyed(context.Background(), request, told)
	if got, err := askedOf(ctx, request); err != nil || !bytes.Equal(got, told) {
		t.Errorf("the request whose key was told is kept by %q, %v, not %q", got, err, told)
	}
	want, err := proto.MarshalOptions{Deterministic: true}.Marshal(keyOf(other))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := askedOf(ctx, other); err != nil || !bytes.Equal(got, want) {
		t.Errorf("another request is kept by %x, %v, not its own encoding %x", got, err, want)
	}
}
