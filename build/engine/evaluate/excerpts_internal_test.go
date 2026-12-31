package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// toExcerpt is a file to excerpt, by what it holds.
func toExcerpt(path, content string) plan.Whole {
	sum := sha256.Sum256([]byte(content))
	return plan.Whole{Path: path, Hash: hex.EncodeToString(sum[:])}
}

// The Go plugin says what of a Go file the go command reads: as far as
// its imports. What it said of a file that held what it holds is kept,
// and the file is not read again; one that holds otherwise is read and
// asked about, and one that changed as it was read is refused. The
// control is a plugin that excerpts nothing, which is refused by name.
func TestWhatAPluginExcerptedIsKeptByTheContentItHeld(t *testing.T) {
	excerpts := &Excerpts{Plugins: []*pluginhost.Plugin{loadedPlugin(t, "go"), loadedPlugin(t, "container")}}
	files := map[string]string{
		"app/a.go":  "package a\n\nimport \"fmt\"\n\nfunc A() { fmt.Println() }\n",
		"app/go.go": "package a\n\nfunc B() {}\n",
	}
	var reads atomic.Int64
	read := func(path string) ([]byte, error) {
		reads.Add(1)
		return []byte(files[path]), nil
	}
	asked := []plan.Whole{toExcerpt("app/a.go", files["app/a.go"]), toExcerpt("app/go.go", files["app/go.go"])}
	said, err := excerpts.Excerpt(t.Context(), "go", asked, read)
	if err != nil {
		t.Fatal(err)
	}
	if string(said[0]) != "package a\n\nimport \"fmt\"\n\n" || string(said[1]) != "package a\n\n" || reads.Load() != 2 {
		t.Fatalf("excerpted %q after %d reads", said, reads.Load())
	}
	// Asked again of the same content: nothing is read.
	if _, err := excerpts.Excerpt(t.Context(), "go", asked, read); err != nil || reads.Load() != 2 {
		t.Errorf("asked again of what it excerpted, it read %d files, %v; want none read", reads.Load()-2, err)
	}
	// A body changed: read again, and its excerpt is the same.
	files["app/a.go"] = "package a\n\nimport \"fmt\"\n\nfunc A() { fmt.Println(\"a\") }\n"
	said, err = excerpts.Excerpt(t.Context(), "go", []plan.Whole{toExcerpt("app/a.go", files["app/a.go"])}, read)
	if err != nil || string(said[0]) != "package a\n\nimport \"fmt\"\n\n" || reads.Load() != 3 {
		t.Errorf("of a body changed, excerpted %q after %d reads, %v", said, reads.Load(), err)
	}
	// What was read is not what the run knew of the file.
	if _, err := excerpts.Excerpt(t.Context(), "go", []plan.Whole{toExcerpt("app/a.go", "package a\n")}, read); err == nil || !strings.Contains(err.Error(), "changed as it was read") {
		t.Errorf("a file read otherwise than the run knew it was excerpted: %v", err)
	}
	// The control: a plugin that excerpts nothing.
	if _, err := excerpts.Excerpt(t.Context(), "container", []plan.Whole{toExcerpt("app/b.go", "package b\n")}, func(string) ([]byte, error) { return []byte("package b\n"), nil }); err == nil || !errors.Is(err, pluginhost.ErrUnsupported) {
		t.Errorf("a plugin that excerpts nothing was not refused by name: %v", err)
	}
}

// BenchmarkExcerptsKept measures what a build pays for the excerpts of
// two thousand files its plugin said before: nothing read, nothing
// asked.
func BenchmarkExcerptsKept(b *testing.B) {
	excerpts := &Excerpts{Plugins: []*pluginhost.Plugin{{Description: &pluginv1.DescribeResponse{Name: "go"}, Digest: "module"}}}
	files := make([]plan.Whole, 2000)
	for i := range files {
		files[i] = toExcerpt(fmt.Sprintf("app/p%d/f.go", i), strings.Repeat("x", i))
		excerpts.keep("module", files[i].Path, files[i].Hash, []byte("package p\n"))
	}
	read := func(string) ([]byte, error) { return nil, errors.New("read") }
	for b.Loop() {
		if _, err := excerpts.Excerpt(b.Context(), "go", files, read); err != nil {
			b.Fatal(err)
		}
	}
}

// `go test -run '^$' -bench '^BenchmarkExcerptsKept$' -benchmem
// -count=3 ./build/engine/evaluate` measured 54 us and one
// allocation for two thousand files on 2026-12-12.
func TestBudgetOfExcerptsKept(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: time.Millisecond, Allocs: 5}, BenchmarkExcerptsKept)
}

// A call is asked of each path once and of so much content, in the order
// the files were queued, and of one file larger than that alone; what is
// left waits for the next. The control is a queue of small files of
// paths of their own, which one call takes whole.
func TestACallOfAPluginIsAskedOfEachPathOnceAndOfSoMuch(t *testing.T) {
	queued := func(path string, size int64) *excerptWaited {
		return &excerptWaited{of: excerptAsked{path: path, hash: path + fmt.Sprint(size)}, size: size}
	}
	paths := func(batch []*excerptWaited) (out []string) {
		for _, each := range batch {
			out = append(out, fmt.Sprintf("%s:%d", each.of.path, each.size))
		}
		return out
	}
	calls := &excerptCalls{queued: []*excerptWaited{queued("a.go", 1), queued("b.go", 2), queued("c.go", 3)}}
	if got := fmt.Sprint(paths(calls.take())); got != "[a.go:1 b.go:2 c.go:3]" || len(calls.queued) != 0 {
		t.Errorf("the control took %s and left %d", got, len(calls.queued))
	}
	calls.queued = []*excerptWaited{queued("main.go", 1), queued("big.go", excerptBatch), queued("main.go", 2), queued("c.go", 3)}
	if got := fmt.Sprint(paths(calls.take())); got != "[main.go:1 c.go:3]" {
		t.Errorf("the first call took %s", got)
	}
	if got := fmt.Sprint(paths(calls.take())); got != "[big.go:16777216]" {
		t.Errorf("the second call took %s", got)
	}
	if got := fmt.Sprint(paths(calls.take())); got != "[main.go:2]" || len(calls.queued) != 0 {
		t.Errorf("the third call took %s and left %d", got, len(calls.queued))
	}
}

func TestExcerptBatchesOverlapAndJoinBeforeReportingTheFirstError(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("requires two workers")
	}
	synctest.Test(t, func(t *testing.T) {
		large := make([]byte, 1<<20)
		files := []*pluginv1.File{{Content: large}, {Content: large}, {Content: large}}
		started := make(chan int, len(files))
		release := make(chan struct{})
		done := make(chan error, 1)
		first := errors.New("first")
		go func() {
			done <- excerptBatches(t.Context(), files, func(start, end int) error {
				started <- start
				if start == 0 {
					<-release
					return first
				}
				return errors.New("later")
			})
		}()
		synctest.Wait()
		n := len(started)
		early := len(done) > 0
		close(release)
		if err := <-done; err != first || early || n < 2 || len(started) != len(files) {
			t.Fatalf("overlap %d, early %v, batches %d, error %v", n, early, len(started), err)
		}
	})
}

func TestExcerptBatchesKeepSmallRequestsTogetherAndLargeFilesWhole(t *testing.T) {
	files := []*pluginv1.File{{Content: []byte("a")}, {Content: []byte("b")}, {Content: make([]byte, 2<<20)}, {Content: []byte("c")}}
	ends := make([]int, len(files))
	err := excerptBatches(t.Context(), files, func(start, end int) error { ends[start] = end; return nil })
	if err != nil || fmt.Sprint(ends) != "[2 0 3 4]" {
		t.Fatalf("batch ends %v, error %v", ends, err)
	}
}

func TestQueuedExcerptBatchesStopOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		workers := runtime.GOMAXPROCS(0)
		files := make([]*pluginv1.File, workers+1)
		large := &pluginv1.File{Content: make([]byte, 1<<20)}
		for i := range files {
			files[i] = large
		}
		started := make(chan struct{}, len(files))
		done := make(chan error, 1)
		go func() {
			done <- excerptBatches(ctx, files, func(_, _ int) error {
				started <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || len(started) != workers {
			t.Fatalf("started %d groups with %d workers, error %v", len(started), workers, err)
		}
	})
}

func TestParallelExcerptsPreserveOrderAndCacheDistinctVersions(t *testing.T) {
	e := &Excerpts{Plugins: retainedPlugins(t)}
	body := strings.Repeat("x", 600<<10)
	contents := map[string]string{"a.go": "package a\n\nfunc F() {} // " + body, "b.go": "package b\n\nfunc F() {} // " + body}
	a, b := toExcerpt("a.go", contents["a.go"]), toExcerpt("b.go", contents["b.go"])
	a.Size, b.Size = int64(len(contents["a.go"])), int64(len(contents["b.go"]))
	var reads atomic.Int64
	read := func(path string) ([]byte, error) { reads.Add(1); return []byte(contents[path]), nil }
	check := func(want string, n int) {
		t.Helper()
		got, err := e.Excerpt(t.Context(), "go", []plan.Whole{b, a, b}, read)
		if err != nil || reads.Load() != int64(n) || len(got) != 3 || string(got[0]) != "package b\n\n" || string(got[1]) != want || string(got[2]) != string(got[0]) {
			t.Fatalf("read %d files, %d results, error %v", reads.Load(), len(got), err)
		}
	}
	check("package a\n\n", 2)
	check("package a\n\n", 2)
	original := a
	contents["a.go"] = "package c\n\nfunc F() {} // " + body
	a = toExcerpt("a.go", contents["a.go"])
	a.Size = original.Size
	check("package c\n\n", 3)
	a = original
	check("package a\n\n", 3)
}

func TestExcerptReadsOverlapWithinWorkerLimitAndJoin(t *testing.T) {
	limit := runtime.GOMAXPROCS(0)
	if limit < 2 {
		t.Skip("requires two workers")
	}
	synctest.Test(t, func(t *testing.T) {
		batch := make([]*excerptWaited, limit+1)
		started := make(chan struct{}, len(batch))
		release := make(chan struct{})
		for i := range batch {
			path := fmt.Sprint(i)
			batch[i] = &excerptWaited{of: excerptAsked{path: path}, read: func(name string) ([]byte, error) {
				started <- struct{}{}
				<-release
				return nil, errors.New(name)
			}}
		}
		done := make(chan error, 1)
		go func() { done <- new(Excerpts).call(t.Context(), nil, batch) }()
		synctest.Wait()
		n, early := len(started), len(done) > 0
		close(release)
		if err := <-done; err != nil || early || n != limit {
			t.Fatalf("active reads %d, want %d, early %v, error %v", n, limit, early, err)
		}
		for _, file := range batch {
			if file.err == nil || file.err.Error() != file.of.path || file.asked {
				t.Fatalf("file %s, error %v, asked %v", file.of.path, file.err, file.asked)
			}
		}
	})
}

func TestExcerptRetriesOnlyTheFailedMiddleRead(t *testing.T) {
	e := &Excerpts{Plugins: retainedPlugins(t)}
	files := []plan.Whole{
		toExcerpt("a.go", "package a\n"),
		toExcerpt("b.go", "package b\n"),
		toExcerpt("c.go", "package c\n"),
	}
	failure := errors.New("cannot read b.go")
	_, err := e.Excerpt(t.Context(), "go", files, func(path string) ([]byte, error) {
		if path == "b.go" {
			return nil, failure
		}
		return []byte("package " + path[:1] + "\n"), nil
	})
	if !errors.Is(err, failure) {
		t.Fatalf("expected middle read failure, got %v", err)
	}
	got, err := e.Excerpt(t.Context(), "go", files, func(path string) ([]byte, error) {
		if path != "b.go" {
			return nil, fmt.Errorf("unexpected reread of %s", path)
		}
		return []byte("package b\n"), nil
	})
	if err != nil || len(got) != len(files) {
		t.Fatalf("got %q, error %v", got, err)
	}
	for i, file := range files {
		if string(got[i]) != "package "+file.Path[:1]+"\n" {
			t.Errorf("%s received %q", file.Path, got[i])
		}
	}
}

func TestGoTestDiscoveryRetainsSignaturesAndSkipsBodies(t *testing.T) {
	e := &Excerpts{Plugins: []*pluginhost.Plugin{loadedPlugin(t, "go")}}
	excerpt := func(name, body string) string {
		t.Helper()
		src := "package p\nimport \"testing\"\nfunc " + name + "(t *testing.T) { " + body + " }\n"
		other := strings.Replace(src, name, "TestOther", 1)
		files := []plan.Whole{toExcerpt("a_test.go", src), toExcerpt("a.go", src), toExcerpt("b_test.go", other)}
		got, err := e.Excerpt(t.Context(), "go", files, func(path string) ([]byte, error) {
			if path == "b_test.go" {
				return []byte(other), nil
			}
			return []byte(src), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got[0]), name+"(t *testing.T)") || !strings.Contains(string(got[2]), "TestOther(t *testing.T)") || strings.Contains(string(got[1]), name) {
			t.Fatalf("wrong excerpts in mixed batch: %q", got)
		}
		return string(got[0])
	}
	first := excerpt("TestA", "t.Log(1)")
	if first != excerpt("TestA", "t.Log(2)") || first == excerpt("TestB", "t.Log(1)") {
		t.Fatal("discovery must distinguish test names and ignore body-only edits")
	}
}
