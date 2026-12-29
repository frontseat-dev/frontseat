package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type toolLookup struct {
	execution.Executor
	calls int
}

func (l *toolLookup) Find(_ context.Context, dir execution.Held, paths []string) (map[string]execution.Held, error) {
	l.calls++
	found := map[string]execution.Held{}
	for _, name := range paths {
		if name == "1.2/bin/tool" || name == "1.2/config" {
			found[name] = execution.Held{Digest: dir.Digest, Executable: name == "1.2/bin/tool"}
		}
	}
	return found, nil
}

func TestToolFileSelectionSharesOnlyIdenticalLookups(t *testing.T) {
	l := &toolLookup{}
	p := Provisioner{Executor: l}
	defer p.Join()
	for i, tc := range []struct {
		hash  string
		files []string
		calls int
	}{
		{"a", []string{"bin/tool", "config"}, 1},
		{"a", []string{"bin/tool", "config"}, 1},
		{"a", []string{"bin/tool"}, 2},
		{"b", []string{"bin/tool"}, 3},
	} {
		tree := execution.Held{Directory: true, Digest: execution.Digest{Hash: strings.Repeat(tc.hash, 64)}}
		held := map[string]execution.Held{"sdk": tree, "other": tree}
		if err := p.selectFiles(t.Context(), held, "sdk", "1.2", tc.files); err != nil {
			t.Fatal(err)
		}
		if l.calls != tc.calls || len(held) != len(tc.files)+1 || held["other"] != tree || !held["sdk/1.2/bin/tool"].Executable || held["sdk/1.2/bin/tool"].Digest != tree.Digest {
			t.Fatalf("selection %d after %d calls: %v", i, l.calls, held)
		}
		if _, ok := held["sdk"]; ok {
			t.Fatal("retained full installation")
		}
		if len(tc.files) == 2 && (held["sdk/1.2/config"].Digest != tree.Digest || held["sdk/1.2/config"].Executable) {
			t.Fatal("lost config or changed mode")
		}
	}
	held := map[string]execution.Held{"sdk": {Directory: true}}
	for _, version := range []string{"", ".", "..", "../bin", "a/b"} {
		if err := p.selectFiles(t.Context(), held, "sdk", version, []string{"bin/tool"}); err == nil || l.calls != 3 {
			t.Fatalf("invalid version %q reached lookup or was accepted: %v", version, err)
		}
	}
	if err := p.selectFiles(t.Context(), held, "sdk", "1.2", []string{"missing"}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing tool file: %v", err)
	}
}
