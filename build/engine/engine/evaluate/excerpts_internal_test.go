package evaluate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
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
	reads := 0
	read := func(path string) ([]byte, error) {
		reads++
		return []byte(files[path]), nil
	}
	asked := []plan.Whole{toExcerpt("app/a.go", files["app/a.go"]), toExcerpt("app/go.go", files["app/go.go"])}
	said, err := excerpts.Excerpt(t.Context(), "go", asked, read)
	if err != nil {
		t.Fatal(err)
	}
	if string(said[0]) != "package a\n\nimport \"fmt\"\n\n" || string(said[1]) != "package a\n\n" || reads != 2 {
		t.Fatalf("excerpted %q after %d reads", said, reads)
	}
	// Asked again of the same content: nothing is read.
	if _, err := excerpts.Excerpt(t.Context(), "go", asked, read); err != nil || reads != 2 {
		t.Errorf("asked again of what it excerpted, it read %d files, %v; want none read", reads-2, err)
	}
	// A body changed: read again, and its excerpt is the same.
	files["app/a.go"] = "package a\n\nimport \"fmt\"\n\nfunc A() { fmt.Println(\"a\") }\n"
	said, err = excerpts.Excerpt(t.Context(), "go", []plan.Whole{toExcerpt("app/a.go", files["app/a.go"])}, read)
	if err != nil || string(said[0]) != "package a\n\nimport \"fmt\"\n\n" || reads != 3 {
		t.Errorf("of a body changed, excerpted %q after %d reads, %v", said, reads, err)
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
// -count=3 ./build/engine/engine/evaluate` measured 54 us and one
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
