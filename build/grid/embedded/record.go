//go:build linux || darwin

package embedded

import (
	"context"
	"fmt"
	"os"
	"sort"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-remote-execution/pkg/builder"
	rcas "github.com/buildbarn/bb-remote-execution/pkg/cas"
	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/pool"
	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type mountedAction func(string, virtual.PrepopulatedDirectory, virtual.StatefulHandleAllocator, virtual.DefaultAttributesSetter) error

func probeMount() bool {
	return withMount(context.Background(), func(string, virtual.PrepopulatedDirectory, virtual.StatefulHandleAllocator, virtual.DefaultAttributesSetter) error {
		return nil
	}) == nil
}

func (d *Runner) record(ctx context.Context, upload rcas.BlobUploader, execute executeAction) (result *re.ActionResult, err error) {
	if !d.recording {
		return nil, fmt.Errorf("embedded recording requires a usable virtual filesystem mount")
	}
	// Each action writes to a private sparse file. Unlink it immediately
	// so cancellation cannot leave temporary action contents on disk.
	scratch, err := os.CreateTemp("", "frontseat-writes-")
	if err != nil {
		return nil, err
	}
	defer scratch.Close()
	if err := os.Remove(scratch.Name()); err != nil {
		return nil, err
	}
	const sector = 4096
	files := pool.NewBlockDeviceBackedFilePool(scratch, pool.NewBitmapSectorAllocator(maxCachedBytes/sector), sector)

	err = d.withActionMount(ctx, func(root string, dir virtual.PrepopulatedDirectory, handles virtual.StatefulHandleAllocator, owner virtual.DefaultAttributesSetter) error {
		bd := builder.NewVirtualBuildDirectory(dir, d.directories, d.reads, upload,
			virtual.NewHandleAllocatingSymlinkFactory(virtual.NewBaseSymlinkFactory(owner), handles.New(), path.LocalFormat),
			virtual.NewHandleAllocatingCharacterDeviceFactory(virtual.BaseCharacterDeviceFactory, handles.New()),
			handles, owner, clock.SystemClock)
		var runErr error
		options := []builder.LocalBuildExecutorOption{builder.WithInputRootAccessRecording()}
		if d.mounts.shared != nil {
			options = append(options, d.mounts.shared)
		}
		result, runErr = execute(bd, launcher{root: root}, files, options...)
		return runErr
	})
	return result, err
}

func actionDirectory(handles virtual.StatefulHandleAllocator) (virtual.PrepopulatedDirectory, virtual.DefaultAttributesSetter) {
	uid, gid := uint32(os.Geteuid()), uint32(os.Getegid())
	owner := func(_ virtual.AttributesMask, a *virtual.Attributes) {
		a.SetOwnerUserID(uid)
		a.SetOwnerGroupID(gid)
	}
	dir := virtual.NewInMemoryPrepopulatedDirectory(
		virtual.NewHandleAllocatingFileAllocator(virtual.NewPoolBackedFileAllocator(pool.EmptyFilePool, util.DefaultErrorLogger, owner, virtual.NoNamedAttributesFactory), handles),
		virtual.NewErrorSymlinkFactory(status.Error(codes.PermissionDenied, "symlink outside build directory")),
		util.DefaultErrorLogger, handles, sort.Sort, func(string) bool { return false }, clock.SystemClock,
		virtual.CaseSensitiveComponentNormalizer, owner, virtual.NoNamedAttributesFactory,
	)
	return dir, owner
}
