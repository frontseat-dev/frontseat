package pluginhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	"github.com/tetratelabs/wazero"
)

// BenchmarkCompile is what a process pays the first time it loads a
// plugin, the Go plugin's: compiling it as a host does, on a runtime
// configured as the host's runtimes are and sharing nothing they
// compiled.
func BenchmarkCompile(b *testing.B) {
	ctx := compiling(context.Background())
	module, err := testmodule.Plugin("go")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		runtimeCreation.Lock()
		rt := wazero.NewRuntimeWithConfig(ctx, configuration())
		runtimeCreation.Unlock()
		if _, err := rt.CompileModule(ctx, module); err != nil {
			b.Fatal(err)
		}
		if err := rt.Close(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

// Measured 2026-11-28 with `go run ./specs/cmd/gate go-test -count=3
// -run '^$' -bench 'BenchmarkCompile$' -benchmem ./build/engine/pluginhost`
// on an Apple M-series laptop: compiling took 57.4–59.5 ms and
// 32,554–32,562 allocations. A module that grows costs more to compile,
// once in each process now: this holds what loading a plugin was held to
// before a process compiled each one once, at that budget's time
// (280 ms, about five times what was measured) and with allocations about
// a tenth more than measured.
//
// Measured 2026-11-28 the same way once a module's functions came to be
// compiled four at once (compileWorkers): compiling took 19.2–19.9 ms and
// 72,004–72,817 allocations, 42 MB allocated (not the peak), where it had taken 57.4–59.5 ms and
// 32,554, 16.9 MB, each worker holding a compiler of its own; two at once
// took 31.8–32.2 ms and about 50,000. It is paid once on a machine, and
// once by a job on a runner of its own. The allowance for allocations is
// raised to 79,500 (about a tenth more), on the owner's word
// (2026-11-28); the time allowance is unchanged.
//
// Measured 2026-12-17: 77,908 allocations on an Apple M-series laptop,
// and 80,526 on a runner of tenant zero (frontseat's CI, run 50076612834),
// which counts more for the same module. The allowance for allocations is
// raised to 82,000, about 2% above the runner's count, on the owner's word
// (2026-12-17); the time allowance is unchanged.
func TestBudgetOfCompilingAPlugin(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 280 * time.Millisecond, Allocs: 82000}, BenchmarkCompile)
}

// hostAndModule is a host, closed as the test ends, and the module of
// the plugin of a name.
func hostAndModule(t *testing.T, name string) (*Host, []byte) {
	t.Helper()
	host, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	module, err := testmodule.Plugin(name)
	if err != nil {
		t.Fatal(err)
	}
	return host, module
}

// underWay stands in for a compile of a module that is under way on the
// host's runtime, by taking the module's turn, until what it returns is
// called: the compile then ends having compiled nothing.
func underWay(host *Host, module []byte) (ended func()) {
	sum := sha256.Sum256(module)
	digest := hex.EncodeToString(sum[:])
	under := &held{turn: make(chan struct{}, 1), loads: 1}
	under.turn <- struct{}{}
	host.on.mu.Lock()
	host.on.held[digest] = under
	host.on.mu.Unlock()
	return func() {
		<-under.turn
		host.on.letGo(digest, under)
	}
}

// keepingOfItsOwn says whether the test runs in a process that keeps
// what it compiles in a directory of the test's own, and where it does
// not, runs it again in one, given what is added to its environment,
// passing with it: where compiled code is kept is told a process once.
func keepingOfItsOwn(t *testing.T, environment ...string) bool {
	t.Helper()
	const directory = "FRONTSEAT_TEST_COMPILED_OWN_DIRECTORY"
	if os.Getenv(directory) == "" {
		command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		command.Env = append(append(os.Environ(), directory+"="+filepath.Join(t.TempDir(), "compiled")), environment...)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return false
	}
	if err := Compiled(os.Getenv(directory)); err != nil {
		t.Fatal(err)
	}
	return true
}

// A load of one module waits for no load of another: each module has a
// turn of its own. While one is being compiled, which the test stands in
// for by taking its turn, another loads. The control: a load of the
// module whose turn is taken waits, for as long as its caller does.
func TestALoadOfOneModuleWaitsForNoLoadOfAnother(t *testing.T) {
	t.Parallel()
	// Its modules are of random bytes, which no run loads again: they
	// are kept where this process alone keeps what it compiles, and not
	// where every test program of a gate does.
	if !keepingOfItsOwn(t) {
		return
	}
	ctx := context.Background()
	host, base := hostAndModule(t, "npm")
	other := func() []byte {
		return append(append(append([]byte{}, base...), 0, 21, 4, 't', 'u', 'r', 'n'), rand.Text()[:16]...)
	}
	compiling, another := other(), other()
	compiled := underWay(host, compiling)

	if _, err := host.Load(ctx, another); err != nil {
		t.Fatalf("a load of another module, while one is compiled: %v", err)
	}
	waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := host.Load(waiting, compiling); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the control: a load of the module being compiled did not wait for it: %v", err)
	}
	// Once that compile has ended the module is loaded as any is.
	compiled()
	if _, err := host.Load(ctx, compiling); err != nil {
		t.Fatalf("a load of the module once nothing compiles it: %v", err)
	}
}

// A load that waited for another's compile and whose caller gave up says
// nothing of the disk: what is kept there is not given up, nor the
// module compiled in memory, for a caller that has gone. In a process
// of its own, since where compiled code is kept is told once. The
// control: the same module loads from there once its turn is free.
func TestAWaitThatItsCallerGaveUpGivesUpNothingKeptOnDisk(t *testing.T) {
	t.Parallel()
	// On one processor a module is compiled by one worker, which wazero
	// does not end for a caller that has gone: the module would compile
	// in memory, and the disk be given up.
	if !keepingOfItsOwn(t, "GOMAXPROCS=1") {
		return
	}
	ctx := context.Background()
	host, base := hostAndModule(t, "npm")
	module := append(append([]byte{}, base...), 0, 6, 4, 'w', 'a', 'i', 't', 1)
	compiled := underWay(host, module)

	waiting, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := host.Load(waiting, module); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a load that waited until its caller gave up: %v", err)
	}
	if failedOnDisk() {
		t.Fatal("what is kept on disk was given up because a caller that waited gave up")
	}
	compiled()
	if _, err := host.Load(ctx, module); err != nil {
		t.Fatalf("the control: %v", err)
	}
	if kept, err := os.ReadDir(compilations.onDisk); err != nil || len(kept) == 0 || failedOnDisk() {
		t.Fatalf("the control: the module was not kept on disk (%v)", err)
	}
}

// panicking is a runtime whose compiling panics, as wazero's does where
// it cannot map the code it made.
type panicking struct{ wazero.Runtime }

func (panicking) CompileModule(context.Context, []byte) (wazero.CompiledModule, error) {
	panic("no memory to map the code into")
}

// A compile that panics leaves nothing held of the module and its turn
// free, so the next load of it compiles it. The control: the same
// module, on the runtime itself, compiles and is held.
func TestACompileThatPanicsLeavesNothingHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	on, err := holder(shared())
	if err != nil {
		t.Fatal(err)
	}
	module, err := testmodule.Plugin("npm")
	if err != nil {
		t.Fatal(err)
	}
	broken := &holding{rt: panicking{on.rt}, held: map[string]*held{}}
	func() {
		defer func() { _ = recover() }()
		_, _ = broken.take(ctx, "digest", module)
	}()
	if len(broken.held) != 0 {
		t.Fatalf("a compile that panicked left %d modules held", len(broken.held))
	}
	sound := &holding{rt: on.rt, held: map[string]*held{}}
	taken, err := sound.take(ctx, "digest", module)
	if err != nil || len(sound.held) != 1 {
		t.Fatalf("the control: %v, %d held", err, len(sound.held))
	}
	sound.letGo("digest", taken)
}
