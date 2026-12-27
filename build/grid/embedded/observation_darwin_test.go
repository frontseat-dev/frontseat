//go:build darwin && frontseat_observation

// Run explicitly with go test -tags frontseat_observation ./build/grid/embedded.
// This experiment mounts a private NFS volume using the local Buildbarn library.
// It does not enable observation or cache reuse for production actions.
package embedded_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	v "github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	conf "github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual/configuration"
	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/configuration/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/program"
	"github.com/buildbarn/bb-storage/pkg/util"
	"google.golang.org/protobuf/types/known/durationpb"
)

type group []program.Routine

func (g *group) Go(f program.Routine) { *g = append(*g, f) }

type record struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (r *record) note(s string) { r.mu.Lock(); defer r.mu.Unlock(); r.seen[s] = true }

// Hide slots from crawlers. The daemon passes each child its private path directly.
type mountRoot struct {
	v.Directory
	public v.Directory
}

func (m mountRoot) VirtualReadDir(c context.Context, cookie uint64, a v.AttributesMask, out v.DirectoryEntryReporter) v.Status {
	return m.public.VirtualReadDir(c, cookie, a, out)
}

type directory struct {
	v.Directory
	r *record
}

func (d directory) VirtualLookup(c context.Context, n path.Component, m v.AttributesMask, a *v.Attributes) (v.DirectoryChild, v.Status) {
	x, s := d.Directory.VirtualLookup(c, n, m, a)
	d.r.note("lookup:" + n.String())
	return x, s
}

func (d directory) VirtualReadDir(c context.Context, cookie uint64, m v.AttributesMask, report v.DirectoryEntryReporter) v.Status {
	d.r.note("listing")
	return d.Directory.VirtualReadDir(c, cookie, m, report)
}

type file struct {
	v.LinkableLeaf
	r    *record
	name string
}

func (f file) VirtualRead(c context.Context, b []byte, off uint64) (int, bool, v.Status) {
	f.r.note("read:" + f.name)
	b, end := v.BoundReadToFileSize(b, off, uint64(len(f.name)))
	if len(b) == 0 {
		return 0, end, v.StatusOK
	}
	return copy(b, f.name[off:]), end, v.StatusOK
}

// TestMountScansDoNotPolluteActionReads checks real child processes.
// A file listing matters independently of a content read, and a failed
// lookup must stay visible even when its name looks like system metadata.
func TestMountScansDoNotPolluteActionReads(t *testing.T) {
	if err := observeMount(t, nil); err != nil {
		t.Fatal(err)
	}
}

func observeMount(t testing.TB, b *testing.B) (err error) {
	tmp, err := os.MkdirTemp("/private/tmp", "frontseat-observe-")
	if err != nil {
		return err
	}
	root := filepath.Join(tmp, "inputs.noindex")
	if err = os.Mkdir(root, 0700); err != nil {
		return err
	}
	cfg := pb.MountConfiguration{MountPath: root, Backend: &pb.MountConfiguration_Nfsv4{Nfsv4: &pb.NFSv4MountConfiguration{
		OperatingSystem:   &pb.NFSv4MountConfiguration_Darwin{Darwin: &pb.NFSv4DarwinMountConfiguration{SocketPath: tmp + "/nfs"}},
		EnforcedLeaseTime: durationpb.New(2 * time.Minute), AnnouncedLeaseTime: durationpb.New(time.Minute),
	}}}
	no := conf.NoAttributeCaching
	m, h, err := conf.NewMountFromConfiguration(&cfg, "frontseat-probe", no, no, no, true)
	if err != nil {
		return err
	}
	factory := v.NewBlobAccessCASFileFactory(context.Background(), cas.ReadInfo{}, util.DefaultErrorLogger)
	records := map[string]*record{}
	slots := map[string]string{}
	dirs := map[path.Component]v.DirectoryChild{}
	ids := []string{"one", "two", "idle"}
	names := []string{"used", "unrelated"}
	if b != nil {
		ids = make([]string, b.N)
		for i := range ids {
			ids[i] = fmt.Sprint(i)
		}
		names = probeNames()
	}
	for _, id := range ids {
		r := &record{seen: map[string]bool{}}
		records[id] = r
		entries := map[path.Component]v.DirectoryChild{}
		for _, name := range names {
			digestOf := digest.MustNewDigest("", re.DigestFunction_SHA256, fmt.Sprintf("%x", sha256.Sum256([]byte(name))), int64(len(name)))
			leaf := file{factory.LookupFile(digestOf, false, nil), r, name}
			entries[path.MustNewComponent(name)] = v.DirectoryChild{}.FromLeaf(h.New().AsLinkableLeaf(leaf))
		}
		dir := directory{v.NewStaticDirectory(v.CaseSensitiveComponentNormalizer, entries), r}
		slots[id] = rand.Text()
		dirs[path.MustNewComponent(slots[id])] = v.DirectoryChild{}.FromDirectory(h.New().AsStatelessDirectory(dir))
	}
	marker := path.MustNewComponent(".metadata_never_index")
	empty := digest.MustNewDigest("", re.DigestFunction_SHA256, fmt.Sprintf("%x", sha256.Sum256(nil)), 0)
	dirs[marker] = v.DirectoryChild{}.FromLeaf(h.New().AsLinkableLeaf(factory.LookupFile(empty, false, nil)))
	public := v.NewStaticDirectory(v.CaseSensitiveComponentNormalizer, map[path.Component]v.DirectoryChild{marker: dirs[marker]})
	dir := mountRoot{v.NewStaticDirectory(v.CaseSensitiveComponentNormalizer, dirs), public}
	var g group
	defer func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for _, fn := range g {
			// macOS can retain a vnode briefly after a subprocess exits.
			deadline := time.Now().Add(2 * time.Second)
			for {
				e := fn(ctx, &g, &g)
				if e == nil {
					break
				}
				if time.Now().After(deadline) {
					err = errors.Join(err, fmt.Errorf("unmount %s: %w", root, e))
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		os.Remove(root)
		os.Remove(tmp + "/nfs")
		os.Remove(tmp)
	}()
	if err = m.Expose(&g, h.New().AsStatelessDirectory(dir)); err != nil {
		return err
	}
	if b != nil {
		if err := measureReads(b, root, ids, slots); err != nil {
			return err
		}
		for id, r := range records {
			r.mu.Lock()
			seen := maps.Clone(r.seen)
			r.mu.Unlock()
			if !seen["listing"] || !seen["lookup:missing"] {
				return fmt.Errorf("slot %s omitted listing or missing lookup", id)
			}
			for _, name := range names {
				if !seen["read:"+name] {
					return fmt.Errorf("slot %s omitted read of %s", id, name)
				}
			}
		}
		return nil
	}
	// Run the scanner as a child of the command holding the action
	// directory open. It should see exactly the mount-level marker.
	for _, id := range []string{"one", "two"} {
		wanted := "used"
		if id == "two" {
			wanted = "unrelated"
		}
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `set -e
 /bin/cat "$1"
 /usr/bin/find "$2" -mindepth 1 -print
 test ! -e missing
 test ! -e .DS_Store
 if [ "$1" = used ];then /bin/ls -1 >/dev/null;fi`, "sh", wanted, root)
		cmd.Dir = root + "/" + slots[id]
		got, e := cmd.CombinedOutput()
		if e != nil || string(got) != wanted+root+"/.metadata_never_index\n" {
			return fmt.Errorf("action or scanner saw unexpected contents: %q %v", got, e)
		}
	}
	for id, want := range map[string]map[string]bool{
		"one":  {"lookup:.DS_Store": true, "lookup:missing": true, "listing": true, "lookup:used": true, "read:used": true},
		"two":  {"lookup:.DS_Store": true, "lookup:missing": true, "lookup:unrelated": true, "read:unrelated": true},
		"idle": {},
	} {
		r := records[id]
		r.mu.Lock()
		got := maps.Clone(r.seen)
		r.mu.Unlock()
		if !maps.Equal(want, got) {
			t.Errorf("directory %s: got %v, want %v", id, got, want)
		}
	}
	return nil
}

func probeNames() []string {
	names := make([]string, 64)
	for i := range names {
		names[i] = fmt.Sprintf("input-%03d", i)
	}
	return names
}

// Each iteration sees a different action directory, even on the same mount.
func BenchmarkActionFileReads(b *testing.B) {
	b.Run("native", func(b *testing.B) {
		root := b.TempDir()
		ids := make([]string, b.N)
		slots := make(map[string]string)
		for i := range ids {
			id := fmt.Sprint(i)
			ids[i] = id
			slots[id] = rand.Text()
			dir := filepath.Join(root, slots[id])
			if err := os.Mkdir(dir, 0700); err != nil {
				b.Fatal(err)
			}
			for _, name := range probeNames() {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
					b.Fatal(err)
				}
			}
		}
		if err := measureReads(b, root, ids, slots); err != nil {
			b.Fatal(err)
		}
	})
	b.Run("observed", func(b *testing.B) {
		if err := observeMount(b, b); err != nil {
			b.Fatal(err)
		}
	})
}

func measureReads(b *testing.B, root string, ids []string, slots map[string]string) error {
	b.ResetTimer()
	defer b.StopTimer()
	for _, id := range ids {
		dir := filepath.Join(root, slots[id])
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 64 {
			return fmt.Errorf("listing %d entries: %v", len(entries), err)
		}
		if _, err = os.Stat(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("missing path: %v", err)
		}
		for _, entry := range entries {
			name := entry.Name()
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || string(data) != name {
				return fmt.Errorf("reading %s: %q %v", name, data, err)
			}
		}
	}
	return nil
}
