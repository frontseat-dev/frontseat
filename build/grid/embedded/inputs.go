package embedded

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"

	rcas "github.com/buildbarn/bb-remote-execution/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/eviction"
	"github.com/buildbarn/bb-storage/pkg/filesystem"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"golang.org/x/sync/semaphore"

	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
)

const maxCachedBytes = 4 << 30

// Keep private action data out of normal Mac directory browsing and indexing.
func scratchDirectory(parent, prefix string) (string, error) {
	if runtime.GOOS == "darwin" {
		prefix = "." + prefix + "*.noindex"
	}
	return os.MkdirTemp(parent, prefix)
}

// Limit working trees before they start materializing. Overlapping local
// actions share a bounded cache which disappears when the last one ends.
type inputs struct {
	slots  *semaphore.Weighted
	base   rcas.FileFetcher
	mu     sync.Mutex
	active int
	root   string
	dir    *action.Directory
	files  rcas.FileFetcher
}

func newInputs(base rcas.FileFetcher, limit int) *inputs {
	return &inputs{slots: semaphore.NewWeighted(int64(limit)), base: base}
}

func (p *inputs) acquire(ctx context.Context, observed bool) (rcas.FileFetcher, func(), error) {
	if err := p.slots.Acquire(ctx, 1); err != nil {
		return nil, nil, err
	}
	if observed || runtime.GOOS != "darwin" {
		return p.base, func() { p.slots.Release(1) }, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == 0 {
		root, err := scratchDirectory("", "frontseat-inputs-")
		if err != nil {
			p.slots.Release(1)
			return nil, nil, err
		}
		dir, err := action.Open(root)
		if err != nil {
			os.RemoveAll(root)
			p.slots.Release(1)
			return nil, nil, err
		}
		if err := probeClone(dir); err != nil {
			dir.Close()
			os.RemoveAll(root)
			if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOSYS) {
				return p.base, func() { p.slots.Release(1) }, nil
			}
			p.slots.Release(1)
			return nil, nil, err
		}
		p.root, p.dir = root, dir
		// Match the Compose offline worker's file and byte limits.
		p.files = privateFiles{base: p.base, FileFetcher: rcas.NewHardlinkingFileFetcher(
			p.base, cloneDirectory{dir}, 100000, maxCachedBytes, eviction.NewLRUSet[string](),
		)}
	}
	p.active++
	return p.files, p.release, nil
}

// A temporary directory on macOS may be on a volume without copy-on-write.
func probeClone(dir filesystem.Directory) error {
	name, copyName := path.MustNewComponent("probe"), path.MustNewComponent("copy")
	w, err := dir.OpenAppend(name, filesystem.CreateExcl(0600))
	if err != nil {
		return err
	}
	defer dir.Remove(name)
	if err := w.Close(); err != nil {
		return err
	}
	if err := dir.Clonefile(name, dir, copyName); err != nil {
		return err
	}
	return dir.Remove(copyName)
}

func (p *inputs) release() {
	defer p.slots.Release(1)
	p.mu.Lock()
	p.active--
	if p.active != 0 {
		p.mu.Unlock()
		return
	}
	root, dir := p.root, p.dir
	p.root, p.dir, p.files = "", nil, nil
	p.mu.Unlock()
	dir.Close()
	os.RemoveAll(root)
}

// Buildbarn links in both directions. Clone on insertion as well as
// retrieval so even a chmod by the first action cannot mutate the cache.
type cloneDirectory struct{ filesystem.Directory }

func (d cloneDirectory) Link(old path.Component, to filesystem.Directory, name path.Component) error {
	return d.Clonefile(old, to, name)
}

type privateFiles struct {
	rcas.FileFetcher
	base rcas.FileFetcher
}

func (f privateFiles) GetFile(ctx context.Context, id digest.Digest, dir filesystem.Directory, name path.Component, exec bool) error {
	if id.GetSizeBytes() > maxCachedBytes {
		return f.base.GetFile(ctx, id, dir, name, exec)
	}
	return f.FileFetcher.GetFile(ctx, id, cloneDirectory{dir}, name, exec)
}
