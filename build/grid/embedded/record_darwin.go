package embedded

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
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

func withMount(ctx context.Context, run mountedAction) (err error) {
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

// A fresh mount and random slot isolate each action. Cached attributes
// cannot cross actions here. A grid worker reusing a fixed path cannot
// make that assumption.
func newActionMount(root, socket string) (mounts.Mount, virtual.StatefulHandleAllocator, error) {
	short := mounts.ShortAttributeCaching
	return mounts.NewMountFromConfiguration(&config.MountConfiguration{
		MountPath: root, Backend: &config.MountConfiguration_Nfsv4{Nfsv4: &config.NFSv4MountConfiguration{
			OperatingSystem:   &config.NFSv4MountConfiguration_Darwin{Darwin: &config.NFSv4DarwinMountConfiguration{SocketPath: socket}},
			EnforcedLeaseTime: durationpb.New(2 * time.Minute), AnnouncedLeaseTime: durationpb.New(time.Minute),
		}}}, "frontseat", short, short, short, true)
}

func mountAction(ctx context.Context, root, socket string, run mountedAction) (err error) {
	mount, handles, err := newActionMount(root, socket)
	if err != nil {
		return err
	}
	dir, owner := actionDirectory(handles)
	slot := rand.Text()
	display := volumeRoot(handles, map[path.Component]virtual.DirectoryChild{path.MustNewComponent(slot): virtual.DirectoryChild{}.FromDirectory(dir)})
	return program.RunLocal(ctx, func(_ context.Context, _, deps program.Group) error {
		if err := mount.Expose(deps, handles.New().AsStatelessDirectory(display)); err != nil {
			return fmt.Errorf("mounting embedded action: %w", err)
		}
		return run(root+"/"+slot, dir, handles, owner)
	})
}
