package embedded

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-remote-execution/pkg/builder"
	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	mounts "github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual/configuration"
	config "github.com/buildbarn/bb-remote-execution/pkg/proto/configuration/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/program"
	"github.com/buildbarn/bb-storage/pkg/util"
	"google.golang.org/protobuf/types/known/durationpb"
)

func recordingAvailable() bool { return probeMount() }

// Pass the action its private path directly. Crawlers enumerating the volume
// must not trigger reads in the action directory.
type privateRoot struct {
	virtual.Directory
	public virtual.Directory
}

func (r privateRoot) VirtualReadDir(ctx context.Context, cookie uint64, mask virtual.AttributesMask, report virtual.DirectoryEntryReporter) virtual.Status {
	return r.public.VirtualReadDir(ctx, cookie, mask, report)
}

// The marker belongs to the mounted volume, outside the recorded trees.
// An empty virtual file has no chunks to fetch from storage.
func volumeRoot(handles virtual.StatefulHandleAllocator, slots map[path.Component]virtual.DirectoryChild) virtual.Directory {
	name := path.MustNewComponent(".metadata_never_index")
	empty := digest.MustNewFunction("", re.DigestFunction_SHA256).NewGenerator(0).Sum()
	factory := virtual.NewBlobAccessCASFileFactory(context.Background(), cas.ReadInfo{}, util.DefaultErrorLogger)
	marker := virtual.DirectoryChild{}.FromLeaf(handles.New().AsLinkableLeaf(factory.LookupFile(empty, false, nil)))
	slots[name] = marker
	return privateRoot{
		Directory: virtual.NewStaticDirectory(virtual.CaseSensitiveComponentNormalizer, slots),
		public:    virtual.NewStaticDirectory(virtual.CaseSensitiveComponentNormalizer, map[path.Component]virtual.DirectoryChild{name: marker}),
	}
}

func withMount(ctx context.Context, run mountedAction) error {
	return withVolume(ctx, func(root string, top virtual.PrepopulatedDirectory, h virtual.StatefulHandleAllocator, o virtual.DefaultAttributesSetter) error {
		return (&volume{root, top, h, o}).run(run)
	})
}

func withVolume(ctx context.Context, run mountedAction) (err error) {
	// Keep the socket path short enough for sockaddr_un.
	tmp, err := scratchDirectory("/private/tmp", "frontseat-darwin-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(tmp)) }()
	root := tmp + "/inputs.noindex"
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(root)) }()
	return mountAction(ctx, root, tmp+"/nfs", run)
}

// Refresh the root on every lookup so removed slots disappear immediately.
// Each child has a unique path and may cache attributes briefly.
func newActionMount(root, socket string) (mounts.Mount, virtual.StatefulHandleAllocator, error) {
	short := mounts.ShortAttributeCaching
	return mounts.NewMountFromConfiguration(&config.MountConfiguration{
		MountPath: root, Backend: &config.MountConfiguration_Nfsv4{Nfsv4: &config.NFSv4MountConfiguration{
			OperatingSystem:   &config.NFSv4MountConfiguration_Darwin{Darwin: &config.NFSv4DarwinMountConfiguration{SocketPath: socket}},
			EnforcedLeaseTime: durationpb.New(2 * time.Minute), AnnouncedLeaseTime: durationpb.New(time.Minute),
		}}}, "frontseat", mounts.NoAttributeCaching, short, short, true)
}

func mountAction(ctx context.Context, root, socket string, run mountedAction) (err error) {
	mount, handles, err := newActionMount(root, socket)
	if err != nil {
		return err
	}
	dir, owner := actionDirectory(handles)
	display := slotDirectory{Directory: volumeRoot(handles, map[path.Component]virtual.DirectoryChild{}), slots: dir}
	return program.RunLocal(ctx, func(_ context.Context, _, deps program.Group) error {
		if err := mount.Expose(deps, handles.New().AsStatelessDirectory(display)); err != nil {
			return fmt.Errorf("mounting embedded action: %w", err)
		}
		return run(root, dir, handles, owner)
	})
}

// Route private lookups only. Listings and mutations use the static root.
type slotDirectory struct {
	virtual.Directory
	slots virtual.Directory
}

func (d slotDirectory) VirtualGetAttributes(ctx context.Context, mask virtual.AttributesMask, out *virtual.Attributes) {
	d.slots.VirtualGetAttributes(ctx, mask, out)
}

func (d slotDirectory) VirtualLookup(ctx context.Context, name path.Component, mask virtual.AttributesMask, out *virtual.Attributes) (virtual.DirectoryChild, virtual.Status) {
	if name.String() == ".metadata_never_index" {
		return d.Directory.VirtualLookup(ctx, name, mask, out)
	}
	return d.slots.VirtualLookup(ctx, name, mask, out)
}

type volume struct {
	root    string
	top     virtual.PrepopulatedDirectory
	handles virtual.StatefulHandleAllocator
	owner   virtual.DefaultAttributesSetter
}

func (v *volume) run(run mountedAction) (err error) {
	name := path.MustNewComponent(rand.Text())
	dir, err := v.top.CreateAndEnterPrepopulatedDirectory(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, v.top.RemoveAll(name)) }()
	return run(v.root+"/"+name.String(), dir, v.handles, v.owner)
}

type runnerMounts struct {
	mu     sync.Mutex
	active sync.WaitGroup
	volume *volume
	shared builder.LocalBuildExecutorOption
	cancel context.CancelFunc
	done   chan error
	closed bool
}

// The mount and its immutable handles live until the runner closes. An
// individual cancellation releases only that action's directory.
func (d *Runner) withActionMount(ctx context.Context, run mountedAction) error {
	m := &d.mounts
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return os.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.volume == nil {
		if err := d.startVolume(); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	m.active.Add(1)
	m.mu.Unlock()
	defer m.active.Done()
	return m.volume.run(run)
}

func (d *Runner) startVolume() error {
	m := &d.mounts
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan *volume)
	done := make(chan error, 1)
	go func() {
		done <- withVolume(ctx, func(root string, top virtual.PrepopulatedDirectory, h virtual.StatefulHandleAllocator, o virtual.DefaultAttributesSetter) error {
			ready <- &volume{root, top, h, o}
			<-ctx.Done()
			return nil
		})
	}()
	select {
	case v := <-ready:
		m.volume, m.cancel, m.done = v, cancel, done
		m.shared = builder.WithSharedExecutables(ctx, d.reads, v.handles)
		return nil
	case err := <-done:
		cancel()
		return err
	}
}

func (d *Runner) Close() error {
	m := &d.mounts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.cancel == nil {
		return nil
	}
	m.active.Wait()
	m.cancel()
	return <-m.done
}
