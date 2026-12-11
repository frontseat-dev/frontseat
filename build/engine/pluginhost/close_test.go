package pluginhost_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// spinning is a module of the ABI's exports that never returns from
// where it is told to spin: its _initialize, which it then exports, or
// its frontseat_call.
func spinning(initialize bool) []byte {
	spin := []byte{0, 3, 0x40, 0x0c, 0, 0x0b, 0, 0x0b} // loop: br 0; unreachable
	names := []string{"frontseat_abi", "frontseat_alloc", "frontseat_free", "frontseat_call"}
	functions := []byte{4, 0, 1, 2, 3}
	call := spin
	var start []byte
	if initialize {
		names, functions = append(names, "_initialize"), []byte{5, 0, 1, 2, 3, 4}
		call, start = []byte{0, 0x42, 0, 0x0b}, counted(spin)
	}
	exports := []byte{byte(len(names) + 1), 6, 'm', 'e', 'm', 'o', 'r', 'y', 2, 0}
	for i, name := range names {
		exports = append(append(append(exports, byte(len(name))), name...), 0, byte(i))
	}
	code := []byte{functions[0],
		4, 0, 0x41, pluginhost.MaxABI, 0x0b,
		4, 0, 0x41, 8, 0x0b,
		2, 0, 0x0b}
	code = append(append(code, counted(call)...), start...)
	return handWritten(
		[]byte{5,
			0x60, 0, 1, 0x7f,
			0x60, 1, 0x7f, 1, 0x7f,
			0x60, 2, 0x7f, 0x7f, 0,
			0x60, 2, 0x7f, 0x7f, 1, 0x7e,
			0x60, 0, 0},
		functions, []byte{1, 0, 1}, exports, code)
}

// A host that is closed ends a module wherever it is running, where it
// starts too, though its caller never gives it up, and has ended it when
// Close returns. The control: until the host is closed the load goes on.
func TestAHostThatIsClosedEndsAModuleWhereverItRuns(t *testing.T) {
	for name, module := range map[string][]byte{"as it starts": spinning(true), "as it answers": spinning(false)} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			host, err := pluginhost.New(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() {
				_, err := host.Load(ctx, module)
				ended <- err
			}()
			select {
			case err := <-ended:
				t.Fatalf("the control: the load ended before the host was closed: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
			if err := host.Close(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-ended:
				if err == nil || !strings.Contains(err.Error(), "the host is closed") {
					t.Errorf("the load ended otherwise than by the host's closing: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Error("the module ran on after the host was closed")
			}
		})
	}
}

// A host closed while its plugin answers many calls ends each: a call
// answers or says the host is closed, and none goes on after.
func TestAHostClosedWhileItsPluginAnswersEndsEveryCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host, err := pluginhost.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	plugin, err := host.Load(ctx, module)
	if err != nil {
		t.Fatal(err)
	}
	source := files{"go.mod": goMod, "go.sum": goSum}
	var calling sync.WaitGroup
	for range 16 {
		calling.Go(func() {
			for {
				_, err := plugin.Call(ctx, source, "Analyze", &pluginv1.AnalyzeRequest{Context: goContext()}, &pluginv1.AnalyzeResponse{})
				if err != nil {
					if !strings.Contains(err.Error(), "the host is closed") {
						t.Errorf("a call ended otherwise than answered or by the host's closing: %v", err)
					}
					return
				}
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	if err := host.Close(ctx); err != nil {
		t.Fatal(err)
	}
	calling.Wait()
}

// Calls at once, of plugins two hosts loaded of one module, each read
// their own source and are told their own reads: what the hosts share is
// what the module compiled to, and nothing of a call.
func TestCallsAtOnceOfOneModuleAreEachToldTheirOwnReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var plugins []*pluginhost.Plugin
	for range 2 {
		plugin, err := loadModule(t, module)
		if err != nil {
			t.Fatal(err)
		}
		plugins = append(plugins, plugin)
	}
	var calling sync.WaitGroup
	for i := range 32 {
		calling.Go(func() {
			own := fmt.Sprintf("module example.com/hello%d\n\ngo 1.26\n", i)
			sum := sha256.Sum256([]byte(own))
			for range 20 {
				reads, err := plugins[i%2].Call(ctx, files{"go.mod": own, "go.sum": goSum}, "Analyze", &pluginv1.AnalyzeRequest{Context: goContext()}, &pluginv1.AnalyzeResponse{})
				if err != nil {
					t.Error(err)
					return
				}
				read := false
				for _, r := range reads {
					if r.Import == "read" && r.Argument == "go.mod" {
						read = true
						if r.Digest != hex.EncodeToString(sum[:]) {
							t.Errorf("call %d was told a read of another's go.mod", i)
						}
					}
				}
				if !read {
					t.Errorf("call %d was told no read of its go.mod", i)
				}
			}
		})
	}
	calling.Wait()
}
