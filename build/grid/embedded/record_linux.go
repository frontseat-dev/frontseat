package embedded

import (
	"context"
	"errors"
	"fmt"
	"os"

	mounts "github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual/configuration"
	config "github.com/buildbarn/bb-remote-execution/pkg/proto/configuration/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/program"
	"golang.org/x/sys/unix"
)

// A direct mount needs both the FUSE device and mount permission. A
// device passed into an otherwise unprivileged container is insufficient.
func recordingAvailable() bool {
	var capabilities [2]unix.CapUserData
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if unix.Capget(&header, &capabilities[0]) != nil || capabilities[0].Effective&(1<<unix.CAP_SYS_ADMIN) == 0 {
		return false
	}
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	// Container security policies can still reject mount(2). Probe once
	// before advertising this capability to staging.
	return probeMount()
}
func withMount(ctx context.Context, run mountedAction) (err error) {
	root, err := os.MkdirTemp("", "frontseat-mount-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(root)) }()
	mount, handles, err := mounts.NewMountFromConfiguration(&config.MountConfiguration{
		MountPath: root, Backend: &config.MountConfiguration_Fuse{Fuse: &config.FUSEMountConfiguration{
			MountMethod: config.FUSEMountConfiguration_DIRECT, DisableReaddirplus: true,
		}},
	}, "frontseat", mounts.ShortAttributeCaching, mounts.LongAttributeCaching, mounts.LongAttributeCaching, true)
	if err != nil {
		return err
	}
	dir, owner := actionDirectory(handles)
	err = program.RunLocal(ctx, func(_ context.Context, _, deps program.Group) (runErr error) {
		if err := mount.Expose(deps, dir); err != nil {
			return fmt.Errorf("mounting embedded action: %w", err)
		}
		defer func() { runErr = errors.Join(runErr, unix.Unmount(root, unix.MNT_DETACH)) }()
		return run(root, dir, handles, owner)
	})
	return err
}

func (d *Runner) withActionMount(ctx context.Context, run mountedAction) error {
	return withMount(ctx, run)
}
