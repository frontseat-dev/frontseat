package reapi

import (
	"encoding/hex"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/frontseat-dev/frontseat/build/execution"
	"google.golang.org/protobuf/proto"
)

func TestActionIDTracksTheLogicalCommandAndInputRoot(t *testing.T) {
	const marker = "{frontseat.action_id}"
	id := func(contents, flag, env, arch string) string {
		args := []string{"link", flag, marker, marker}
		a := execution.Action{
			Root:              t.TempDir(),
			Arguments:         args,
			ActionIDArguments: []int{2, 3},
			Environment:       map[string]string{"MODE": env},
			Platform:          map[string]string{"Arch": arch},
			Written:           map[string]execution.Written{"main.a": {Content: []byte(contents)}},
		}
		made, err := (&Grid{client: new(client.Client)}).described(t.Context(), &a)
		if err != nil {
			t.Fatal(err)
		}
		var command repb.Command
		if err := proto.Unmarshal(made.command.Contents, &command); err != nil {
			t.Fatal(err)
		}
		got := command.Arguments[2]
		if _, err := hex.DecodeString(got); err != nil || len(got) != 64 || command.Arguments[3] != got || args[2] != marker || a.Arguments[2] != got {
			t.Fatalf("command %q, original %q", command.Arguments, args)
		}
		return got
	}
	first := id("a", "-s", "dev", "arm64")
	if first != id("a", "-s", "dev", "arm64") {
		t.Fatal("ID changed across checkouts")
	}
	for _, other := range []string{id("b", "-s", "dev", "arm64"), id("a", "-w", "dev", "arm64"), id("a", "-s", "prod", "arm64"), id("a", "-s", "dev", "amd64")} {
		if other == first {
			t.Fatal("different actions shared an ID")
		}
	}
}
