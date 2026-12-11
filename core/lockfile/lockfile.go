// Package lockfile takes a directory for one process by the lock of a
// file in it, which the system lets go of when the process ends,
// however it ends: a build daemon's state directory and the directory
// it keeps its builds in.
package lockfile

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// Moment is how long Take waits for a lock that is held: long enough
// for whoever holds one for an instant and is no owner of it, never so
// long that a command waits on a directory that is another's.
const Moment = 100 * time.Millisecond

// A Lock is a file's lock, held by this process until Close.
type Lock struct{ file *os.File }

// Try opens the file, making it where it is not, and takes its lock for
// this process alone. Where another holds it, it says so and returns no
// lock.
func Try(path string) (lock *Lock, held bool, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("the lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, true, nil
	}
	return &Lock{file: file}, false, nil
}

// Close lets go of the lock, and then closes its file. The lock is the
// open file's, which a program this process starts is forked holding
// too, and keeps until it executes: closed without letting go first,
// the lock would be held as long as that, by a program that knows
// nothing of it. Let go of, it is free at once, for every holder of the
// file (flock(2)), as Go's own lockedfile and Buck2's daemon lock let
// go of theirs.
func (l *Lock) Close() error {
	unlocked := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return errors.Join(unlocked, l.file.Close())
}

// Take takes the file's lock as Try does, and where it is held asks
// again for a Moment before it says so. A lock is held for an instant
// by what is no owner of it: by whoever asks whether it is held, which
// takes it to know; and, after a process that held it ended without
// letting go, by a program it was starting, which was forked holding
// the lock's file and keeps it until it executes.
func Take(path string) (lock *Lock, held bool, err error) {
	for begun := time.Now(); ; time.Sleep(2 * time.Millisecond) {
		lock, held, err = Try(path)
		if err != nil || !held || time.Since(begun) > Moment {
			return lock, held, err
		}
	}
}
