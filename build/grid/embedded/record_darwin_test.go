//go:build darwin && frontseat_observation

package embedded

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
)

func TestDarwinMountReleasesListener(t *testing.T) {
	count := func() (int, int) {
		fds, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 4<<20)
		n := runtime.Stack(b, true)
		return len(fds), bytes.Count(b[:n], []byte("configuration.(*nfsv4Mount).mount.func"))
	}
	run := func() {
		if err := withMount(context.Background(), func(_ string, _ virtual.PrepopulatedDirectory, _ virtual.StatefulHandleAllocator, _ virtual.DefaultAttributesSetter) error {
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	run()
	a, b := count()
	for range 5 {
		run()
	}
	c, d := count()
	t.Logf("descriptors %d -> %d, listener goroutines %d -> %d", a, c, b, d)
	if d > b || c > a {
		t.Fatal("mount resources still active")
	}
}

func TestDarwinMountFailureReleasesSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/private/tmp", "frontseat-failure-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	socket := dir + "/nfs"
	if err := mountAction(context.Background(), dir+"/absent", socket, nil); err == nil {
		t.Fatal("mounted a missing directory")
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket still present: %v", err)
	}
}

func TestDarwinMountHidesAction(t *testing.T) {
	err := withMount(context.Background(), func(root string, _ virtual.PrepopulatedDirectory, _ virtual.StatefulHandleAllocator, _ virtual.DefaultAttributesSetter) error {
		if _, err := os.Stat(root); err != nil {
			return err
		}
		volume := filepath.Dir(root)
		entries, err := os.ReadDir(volume)
		if err != nil {
			return err
		}
		if len(entries) != 1 || entries[0].Name() != ".metadata_never_index" {
			t.Errorf("scanner saw %v, want only the volume marker", entries)
		}
		data, err := os.ReadFile(filepath.Join(volume, ".metadata_never_index"))
		if err != nil || len(data) != 0 {
			t.Errorf("volume marker held %q, error %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(root, ".metadata_never_index")); !os.IsNotExist(err) {
			t.Errorf("volume marker leaked into the action, stat error %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDarwinMountCancellationWithOpenDirectory(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var held *os.File
	var tmp string
	err := withMount(ctx, func(root string, _ virtual.PrepopulatedDirectory, _ virtual.StatefulHandleAllocator, _ virtual.DefaultAttributesSetter) error {
		tmp = filepath.Dir(filepath.Dir(root))
		var err error
		held, err = os.Open(root)
		cancel()
		return err
	})
	if held == nil {
		t.Fatalf("open action directory: %v", err)
	}
	defer held.Close()
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Fatalf("mount directory %s still present on cancellation: %v", tmp, err)
	}
}

func TestDarwinRunnerSharesOnlyTheVolume(t *testing.T) {
	d := new(Runner)
	defer d.Close()
	var first string
	run := func(root string, _ virtual.PrepopulatedDirectory, _ virtual.StatefulHandleAllocator, _ virtual.DefaultAttributesSetter) error {
		if _, err := os.Stat(root); err != nil {
			return err
		}
		if first == "" {
			first = root
			return nil
		}
		if first == root || filepath.Dir(first) != filepath.Dir(root) {
			t.Errorf("expected private roots on one mount: %s and %s", first, root)
		}
		if _, err := os.Stat(first); !os.IsNotExist(err) {
			t.Errorf("previous slot visible: %v", err)
		}
		if entries, err := os.ReadDir(filepath.Dir(root)); err != nil || len(entries) != 1 || entries[0].Name() != ".metadata_never_index" {
			t.Errorf("volume listing %v: %v", entries, err)
		}
		return nil
	}
	for range 2 {
		if err := d.withActionMount(t.Context(), run); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(first)); !os.IsNotExist(err) {
		t.Errorf("mount remains: %v", err)
	}
}
