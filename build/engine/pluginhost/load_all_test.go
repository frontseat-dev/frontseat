package pluginhost_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
)

// fresh is a module of a digest of its own, which the process has not
// compiled: a custom section of random bytes, which wasm ignores. It is
// loaded in a process that keeps nothing compiled on disk
// (compilingInMemory): kept where the test programs of a gate keep what
// they compile, each run would leave a file of it there for good.
func fresh(t *testing.T, name string) []byte {
	t.Helper()
	base, err := testmodule.Plugin(name)
	if err != nil {
		t.Fatal(err)
	}
	return append(append(append([]byte{}, base...), 0, 21, 4, 'l', 'o', 'a', 'd'), rand.Text()[:16]...)
}

// hostInMemory is a host of a process that keeps nothing compiled on
// disk, closed when the test ends, and none where the test is run again
// in such a process instead (compilingInMemory).
func hostInMemory(t *testing.T, ctx context.Context) *pluginhost.Host {
	t.Helper()
	if !compilingInMemory(t) {
		return nil
	}
	host, err := pluginhost.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close(ctx) })
	return host
}

// Plugins loaded together are the ones given, in the order given,
// whichever compiled first: a later one of a name is the one asked. The
// largest is given first, so it is not the first done.
func TestPluginsLoadedTogetherAreInTheOrderGiven(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := hostInMemory(t, ctx)
	if host == nil {
		return
	}
	names := []string{"backstage", "github", "go", "postgres", "yarn"}
	var modules [][]byte
	for _, name := range names {
		modules = append(modules, fresh(t, name))
	}
	loaded, err := host.LoadAll(ctx, modules)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, plugin := range loaded {
		got = append(got, plugin.Description.GetName())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Fatalf("loaded %v; want %v, in the order given", got, names)
	}
}

// A module that does not load fails them all, by the refusal of the first
// given of those that do not. The control: the same modules without them
// load.
func TestPluginsLoadedTogetherFailByTheOneThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := hostInMemory(t, ctx)
	if host == nil {
		return
	}
	good := [][]byte{fresh(t, "go"), fresh(t, "github")}
	if _, err := host.LoadAll(ctx, good); err != nil {
		t.Fatalf("the control: %v", err)
	}
	first, second := []byte("no module"), []byte("nor this")
	_, err := host.LoadAll(ctx, [][]byte{good[0], first, good[1], second})
	digest := sha256.Sum256(first)
	if err == nil || !strings.Contains(err.Error(), "compiling "+hex.EncodeToString(digest[:])[:12]) {
		t.Fatalf("not refused by the first given that does not load: %v", err)
	}
}
