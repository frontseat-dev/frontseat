// Package lockfile takes a directory for one process by the lock of a
// file in it, which the system lets go of when the process ends,
// however it ends: a build daemon's state directory and the directory
// it keeps its builds in.
package lockfile

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

// Moment is how long Take waits for a lock that is held: long enough
// for whoever holds one for an instant and is no owner of it, never so
// long that a command waits on a directory that is another's.
const Moment = 100 * time.Millisecond

// Try opens the file, making it where it is not, and takes its lock for
// this process alone. Where another holds it, it says so and returns no
// file. The lock is held until the file is closed.
func Try(path string) (lock *os.File, held bool, err error) {
	lock, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("the lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, true, nil
	}
	return lock, false, nil
}

// Take takes the file's lock as Try does, and where it is held asks
// again for a Moment before it says so. A lock is held for an instant
// by what is no owner of it: by whoever asks whether it is held, which
// takes it to know; and by a program this process or its owner's is
// starting, which is forked holding every file its parent has open,
// the lock's among them, until it executes, so that a directory let go
// of a moment ago is held still by a program that knows nothing of it.
func Take(path string) (lock *os.File, held bool, err error) {
	for begun := time.Now(); ; time.Sleep(2 * time.Millisecond) {
		lock, held, err = Try(path)
		if err != nil || !held || time.Since(begun) > Moment {
			return lock, held, err
		}
	}
}
