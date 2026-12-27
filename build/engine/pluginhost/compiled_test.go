package pluginhost_test

import (
	"context"
	"crypto/rand"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
)

// A plugin is compiled once in a process: a host made after another
// loaded it, and closed, loads it without compiling it again, as every
// daemon a test starts does. The control: the first load of a module no
// host has loaded compiles it, and allocates for each of its functions.
func TestAPluginCompiledOnceIsNotCompiledAgainByAnotherHost(t *testing.T) {
	t.Parallel()
	if !compilingInMemory(t) {
		return
	}
	ctx := context.Background()
	base, err := testmodule.Plugin("npm")
	if err != nil {
		t.Fatal(err)
	}
	// A custom section of random bytes, which wasm ignores, makes a
	// module of a digest of its own each time the test runs.
	module := append(append([]byte{}, base...), 0, 25, 8, 'c', 'o', 'm', 'p', 'i', 'l', 'e', 'd')
	module = append(module, rand.Text()[:16]...)
	first := loadAllocations(t, ctx, module)
	again := loadAllocations(t, ctx, module)
	t.Logf("first load %d allocations, again in another host %d", first, again)
	// A load of what the process compiled makes about 900 allocations, a
	// compiling one about 60,000.
	if first < 25000 {
		t.Fatalf("the first load made %d allocations: it compiled nothing", first)
	}
	// What is left of a load of what the process compiled is
	// instantiating it and asking what it is
	// (TestAModuleTheProcessCompiledIsNotDecodedAgain).
	if again*3 > first {
		t.Fatalf("a second host's load made %d allocations, the first's %d: it compiled the module again", again, first)
	}
}

// loadAllocations is what a new host allocates loading the module, the
// host closed after.
func loadAllocations(t *testing.T, ctx context.Context, module []byte) uint64 {
	t.Helper()
	host, err := pluginhost.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	at := time.Now()
	plugin, err := host.Load(ctx, module)
	took := time.Since(at)
	runtime.ReadMemStats(&after)
	t.Logf("a load took %v", took)
	if err != nil {
		t.Fatal(err)
	}
	if err := plugin.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := host.Close(ctx); err != nil {
		t.Fatal(err)
	}
	return after.Mallocs - before.Mallocs
}

// A module the process compiled is read no further by a load after: it
// is neither decoded nor validated again, which costs for each of its
// functions, and what is left of a load is an instance and what the
// module says it is. The control is the first load, which does all of it.
func TestAModuleTheProcessCompiledIsNotDecodedAgain(t *testing.T) {
	t.Parallel()
	if !compilingInMemory(t) {
		return
	}
	ctx := context.Background()
	module := fresh(t, "npm")
	first := loadAllocations(t, ctx, module)
	again := loadAllocations(t, ctx, module)
	t.Logf("first load %d allocations, again in another host %d", first, again)
	if first < 25000 {
		t.Fatalf("the control: the first load made %d allocations: it compiled nothing", first)
	}
	// Decoding and validating npm's module alone made some 10,800
	// allocations of a load's 11,700; the instance and the two calls that
	// are left make about 900.
	if again > 2000 {
		t.Fatalf("a load of a module the process compiled made %d allocations: it read the module again", again)
	}
}

// Two modules of other content are each compiled, however alike: what is
// compiled is held by the digest of a module's bytes, so a module written
// again otherwise is compiled anew. The control: the first of them,
// loaded again, is not.
func TestTwoModulesOfOtherContentAreEachCompiled(t *testing.T) {
	t.Parallel()
	if !compilingInMemory(t) {
		return
	}
	ctx := context.Background()
	one, other := fresh(t, "npm"), fresh(t, "npm")
	first := loadAllocations(t, ctx, one)
	second := loadAllocations(t, ctx, other)
	again := loadAllocations(t, ctx, one)
	t.Logf("one %d allocations, another %d, the first again %d", first, second, again)
	if first < 25000 || second < 25000 {
		t.Fatalf("two modules of other content made %d and %d allocations: one was not compiled", first, second)
	}
	if again*3 > first {
		t.Fatalf("the control: the first loaded again made %d allocations", again)
	}
}

// Loads of one module at once compile it once, whichever hosts load it:
// the others wait for the one that compiles. The control is one load of
// a module like it, alone.
func TestLoadsOfOneModuleAtOnceCompileItOnce(t *testing.T) {
	t.Parallel()
	if !compilingInMemory(t) {
		return
	}
	ctx := context.Background()
	alone := loadAllocations(t, ctx, fresh(t, "npm"))
	module := fresh(t, "npm")
	const loads = 8
	hosts := make([]*pluginhost.Host, loads)
	for i := range hosts {
		host, err := pluginhost.New(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer host.Close(ctx)
		hosts[i] = host
	}
	failures := make([]error, loads)
	var loading sync.WaitGroup
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i, host := range hosts {
		loading.Go(func() { _, failures[i] = host.Load(ctx, module) })
	}
	loading.Wait()
	runtime.ReadMemStats(&after)
	for _, err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	together := after.Mallocs - before.Mallocs
	t.Logf("one load alone %d allocations, %d loads of one module at once %d", alone, loads, together)
	if together > 2*alone {
		t.Fatalf("%d loads of one module at once made %d allocations, and one alone %d: it was compiled more than once", loads, together, alone)
	}
}

// A host that is closed loads nothing and its plugins answer nothing,
// while the plugin another host loaded of the same module answers still:
// what the two share is what the module compiled to, and nothing a host
// ends.
func TestAClosedHostAnswersNothingAndAnotherHostsPluginAnswers(t *testing.T) {
	t.Parallel()
	if !compilingInMemory(t) {
		return
	}
	ctx := context.Background()
	module := fresh(t, "npm")
	closed, err := pluginhost.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	open, err := pluginhost.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close(ctx)
	theirs, err := closed.Load(ctx, module)
	if err != nil {
		t.Fatal(err)
	}
	ours, err := open.Load(ctx, module)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(ctx); err != nil {
		t.Fatal(err)
	}
	describe := func(p *pluginhost.Plugin) error {
		_, err := p.Call(ctx, nil, "Describe", &pluginv1.DescribeRequest{}, &pluginv1.DescribeResponse{})
		return err
	}
	if err := describe(theirs); err == nil || !strings.Contains(err.Error(), "the host is closed") {
		t.Errorf("a plugin of a closed host answered: %v", err)
	}
	if _, err := closed.Load(ctx, module); err == nil || !strings.Contains(err.Error(), "the host is closed") {
		t.Errorf("a closed host loaded a module: %v", err)
	}
	if err := describe(ours); err != nil {
		t.Errorf("the control: a plugin of a host that is open: %v", err)
	}
}

// A module that does not compile is refused for what it is, though its
// caller has gone: plugins loaded together are stopped by the first that
// fails, and each of the others that fails says its own reason still
// (LoadAll). Only a load that waits for another's compile gives way to
// its caller.
func TestAModuleThatDoesNotCompileIsRefusedForWhatItIsThoughItsCallerHasGone(t *testing.T) {
	t.Parallel()
	host, err := pluginhost.New(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close(context.Background())
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		if _, err := host.Load(gone, []byte("no module")); err == nil || !strings.Contains(err.Error(), "invalid magic number") {
			t.Fatalf("a module that does not compile, loaded by a caller that has gone: %v", err)
		}
	}
}
