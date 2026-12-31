package pluginhost

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A WASI command with a single 64KiB memory, fd_read and fd_write. The iovec
// starts at zero. Reading the input length into its second word lets the same
// iovec write just those bytes. Keep this fixture independent of a compiler.
func metadataFixture(body string) []byte {
	const wasi = "\x16wasi_snapshot_preview1"
	return []byte("\x00asm\x01\x00\x00\x00" +
		"\x01\x0c\x02\x60\x04\x7f\x7f\x7f\x7f\x01\x7f\x60\x00\x00" +
		"\x02\x44\x02" + wasi + "\x07fd_read\x00\x00" + wasi + "\x08fd_write\x00\x00" +
		"\x03\x02\x01\x01\x05\x03\x01\x00\x01" +
		"\x07\x13\x02\x06memory\x02\x00\x06_start\x00\x02" +
		"\x0a" + string([]byte{byte(len(body) + 4), 1, byte(len(body) + 2), 0}) + body + "\x0b")
}

func TestEmbeddedProviderIsolatedPerManifest(t *testing.T) {
	h, base := hostAndModule(t, "npm")
	const echo = "\x41\x00\x41\x10\x36\x02\x00" + // iov.base=16
		"\x41\x04\x41\x20\x36\x02\x00" + // iov.len=32
		"\x41\x00\x41\x00\x41\x01\x41\x04\x10\x00\x1a" + // fd_read
		"\x41\x01\x41\x00\x41\x01\x41\x08\x10\x01\x1a" // fd_write
	section := func(code []byte) []byte {
		const key = "frontseat.metadata.echo"
		b := binary.AppendUvarint([]byte{0}, uint64(1+len(key)+len(code)))
		b = append(b, byte(len(key)))
		b = append(b, key...)
		return append(b, code...)
	}
	load := func(sections ...[]byte) (*Plugin, error) {
		t.Helper()
		module := append([]byte{}, base...)
		for _, code := range sections {
			module = append(module, section(code)...)
		}
		p, err := h.Load(t.Context(), module)
		if err != nil {
			t.Fatal(err)
		}
		p.Description.Metadata = []*pluginv1.MetadataProvider{{Filename: "example", Embedded: "echo"}}
		return p, p.loadProviders(t.Context(), &held{})
	}
	if _, err := load(base); err == nil || !strings.Contains(err.Error(), "outside WASI") {
		t.Fatalf("plugin imports: %v", err)
	}
	code := metadataFixture(echo)
	if _, err := load(); err == nil {
		t.Fatal("accepted missing provider")
	}
	if _, err := load(code, code); err == nil {
		t.Fatal("accepted duplicate provider")
	}
	p, err := load(code)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("split overflowing replies", func(t *testing.T) {
		// For each one-byte request, echo its byte padded to 2 MiB.
		// Two replies fit individually but their framing exceeds the limit.
		const expand = "\x41\x20\x40\x00\x1a" + // grow memory by 32 pages
			"\x41\x00\x41\x10\x36\x02\x00" + // iov.base=16
			"\x03\x40" + // loop
			"\x41\x04\x41\x05\x36\x02\x00" + // iov.len=5
			"\x41\x00\x41\x00\x41\x01\x41\x08\x10\x00\x1a" + // fd_read
			"\x41\x08\x28\x02\x00\x45\x04\x40\x0f\x0b" + // return at EOF
			"\x41\x10\x41\x80\x80\x80\x01\x36\x02\x00" + // frame length
			"\x41\x04\x41\x84\x80\x80\x01\x36\x02\x00" + // iov.len=2 MiB+4
			"\x41\x01\x41\x00\x41\x01\x41\x08\x10\x01\x1a" + // fd_write
			"\x0c\x00\x0b" // repeat
		p, err := load(metadataFixture(expand))
		if err != nil {
			t.Fatal(err)
		}
		batch := []manifestInput{{"first", []byte("a")}, {"second", []byte("b")}}
		if _, err := p.parseBatch(t.Context(), "echo", batch); !errors.Is(err, errMetadataOverflow) {
			t.Fatalf("combined replies: %v", err)
		}
		if err := p.warmBatch(t.Context(), "echo", batch); err != nil {
			t.Fatal(err)
		}
		for _, item := range batch {
			got, ok := p.providers["echo"].cached(item.digest)
			if !ok || len(got) != 2<<20 || got[0] != item.content[0] {
				t.Fatalf("wrong cached reply for %s (size %d)", item.digest, len(got))
			}
		}
	})
	t.Run("excerpt provider contract", func(t *testing.T) {
		req := &pluginv1.ExcerptRequest{Files: []*pluginv1.File{{Path: "a", Content: []byte("first")}, {Path: "b", Content: []byte("second")}}}
		delegated := func(path, name string) *pluginv1.FileExcerpt {
			return &pluginv1.FileExcerpt{Path: path, Value: &pluginv1.FileExcerpt_Embedded{Embedded: name}}
		}
		check := func(b *pluginv1.FileExcerpt) ([][]byte, error) {
			return p.ResolveExcerpts(t.Context(), req, &pluginv1.ExcerptResponse{Files: []*pluginv1.FileExcerpt{delegated("a", "echo"), b}})
		}
		for _, bad := range []*pluginv1.FileExcerpt{nil, {Path: "b"}, delegated("a", "echo"), delegated("b", "unknown")} {
			if got, err := check(bad); err == nil || got != nil {
				t.Fatalf("accepted invalid second excerpt %v: %q, %v", bad, got, err)
			}
		}
		got, err := check(delegated("b", "echo"))
		if err != nil || string(got[0]) != "first" || string(got[1]) != "second" {
			t.Fatalf("valid batch: %q, %v", got, err)
		}
		req.Files[1].Content = make([]byte, 32)
		if got, err := check(delegated("b", "echo")); err == nil || got != nil {
			t.Fatalf("partial excerpt result: %q, %v", got, err)
		}
		req.Files[1].Content = make([]byte, ReadAtMost+1)
		got, err = check(delegated("b", "echo"))
		if err != nil || string(got[0]) != "first" || len(got[1]) != ReadAtMost+1 {
			t.Fatalf("oversized input should stay whole: %v", err)
		}
	})
	for _, in := range []string{"one", "other", "", "a\x00b"} {
		got, err := p.runProvider(t.Context(), "echo", []byte(in))
		if err != nil || string(got) != in {
			t.Fatalf("%q: %q, %v", in, got, err)
		}
	}
	batch := []manifestInput{{"first", []byte("one")}, {"second", make([]byte, 32)}}
	// The fixture echoes at most 32 bytes, truncating the second frame.
	if _, err := p.parseBatch(t.Context(), "echo", batch); err == nil {
		t.Fatal("accepted truncated second reply")
	}
	if _, ok := p.providers["echo"].cached("first"); ok {
		t.Fatal("published a partial batch")
	}
	batch[1].content = []byte("two")
	if _, err := p.parseBatch(t.Context(), "echo", batch); err != nil {
		t.Fatal(err)
	}
	for _, item := range batch {
		if got, ok := p.providers["echo"].cached(item.digest); !ok || string(got) != string(item.content) {
			t.Fatalf("cached %s as %q", item.digest, got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.runProvider(ctx, "echo", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	loop, err := load(metadataFixture("\x03\x40\x0c\x00\x0b"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := loop.runProvider(t.Context(), "echo", nil); done <- err }()
	for {
		h.mu.Lock()
		running := len(h.running) > 0
		h.mu.Unlock()
		if running {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("provider stopped before close: %v", err)
		default:
			runtime.Gosched()
		}
	}
	if err := h.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, errClosed) {
		t.Fatalf("closed provider returned %v", err)
	}
}

func TestMetadataOutputIsBounded(t *testing.T) {
	var w metadataOutput
	if _, err := w.Write(make([]byte, ReadAtMost+4)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte{1}); err == nil || !w.overflow {
		t.Fatal("accepted excessive output")
	}
}
