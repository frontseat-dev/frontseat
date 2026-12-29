package embedded

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/filesystem"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
)

type countedFiles struct{ calls int }

func (f *countedFiles) GetFile(_ context.Context, _ digest.Digest, dir filesystem.Directory, name path.Component, executable bool) error {
	f.calls++
	mode := os.FileMode(0444)
	if executable {
		mode = 0555
	}
	w, err := dir.OpenAppend(name, filesystem.CreateExcl(mode))
	if err != nil {
		return err
	}
	if _, err = w.Write([]byte("abc")); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

func TestEmbeddedInputsArePrivateAndReused(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("APFS clones")
	}
	base := &countedFiles{}
	pool := newInputs(base, 2)
	one, release, err := pool.acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if name := filepath.Base(pool.root); name[0] != '.' || filepath.Ext(name) != ".noindex" {
		t.Errorf("input cache is visible to browsing: %q", name)
	}
	two, done, err := pool.acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := pool.acquire(ctx, false); err == nil {
		t.Fatal("cancelled wait admitted")
	}
	root := t.TempDir()
	dir, err := action.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	id := digest.MustNewDigest("", re.DigestFunction_SHA256, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", 3)
	if err := one.GetFile(t.Context(), id, dir, path.MustNewComponent("a"), false); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(root, "a")
	if err := os.Chmod(a, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := two.GetFile(t.Context(), id, dir, path.MustNewComponent("b"), false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "b")); err != nil || string(got) != "abc" || base.calls != 1 {
		t.Fatalf("read %q, %v, fetched %d times", got, err, base.calls)
	}
	if err := two.GetFile(t.Context(), id, dir, path.MustNewComponent("x"), true); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "x")); err != nil || info.Mode()&0111 == 0 || base.calls != 2 {
		t.Fatalf("mode separation: %v %v calls %d", info, err, base.calls)
	}
}

func TestOversizedInputsBypassTheCloneCache(t *testing.T) {
	base := &countedFiles{}
	pool := newInputs(base, 1)
	files, done, err := pool.acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	dir, err := action.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	id := digest.MustNewDigest("", re.DigestFunction_SHA256, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", (4<<30)+1)
	for _, name := range []string{"first", "second"} {
		if err := files.GetFile(t.Context(), id, dir, path.MustNewComponent(name), false); err != nil {
			t.Fatal(err)
		}
	}
	if base.calls != 2 {
		t.Fatalf("oversized file fetched %d times", base.calls)
	}
}

func TestRecordedInputsOnlyReserveASlot(t *testing.T) {
	base := &countedFiles{}
	pool := newInputs(base, 1)
	files, release, err := pool.acquire(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if files != base || pool.root != "" || pool.active != 0 {
		t.Fatal("recorded action created a native clone cache")
	}
	if pool.slots.TryAcquire(1) {
		t.Fatal("recorded action did not reserve its slot")
	}
}
