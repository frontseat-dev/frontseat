package testrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testrequired"
)

// Places bounds how many tests use a shared provider at once: each
// makes what it makes there, named by its own id, and one gateway and
// one container runtime make it all. It bounds them twice: those of one
// program, to its own number; and those of every program on this
// machine, to the stack's (StackAtOnce). The gate runs each package's
// tests in a program of its own, beside the other packages', and another
// checkout's gate may run against the same stack meanwhile: a bound of
// one program alone lets all of them at the provider together, which
// then answers each slower than its tests wait for.
type Places struct {
	program chan struct{}
	machine machine
}

// StackAtOnce is how many tests of every program on this machine use
// the local stack at once. At six, concurrent fixture setups blocked the
// gateway database and PostgreSQL sometimes had no socket by its deadline.
const StackAtOnce = 3

// stack is the machine's places of the local stack: lock files in a
// directory every program of this user on this machine names alike,
// whatever temporary directory each was given, since every one of them
// asks the one stack.
var stack = machine{dir: filepath.Join("/tmp", "frontseat-stack-places-"+strconv.Itoa(os.Getuid())), places: StackAtOnce}

// AtOnce is places for so many tests of this program beside each other,
// within the machine's places of the local stack.
func AtOnce(tests int) Places { return Places{program: make(chan struct{}, tests), machine: stack} }

// Beside runs the test beside others (t.Parallel), once one of this
// program's places is free and then one of the machine's, and keeps
// both until the test and its cleanup, the ending of what it made among
// it, have ended. Where the gate runs with no stack, which such a test
// skips for, it waits for no place of the machine's. How long the test took is counted by Go from when it
// was let run beside the others, the wait for a place within it: the
// test logs that wait, so that a time of a minute is read as the
// queue's or as its own. It bounds the tests running at once, not what
// the provider holds: what is still ending after its delete is the
// provider's for a while.
func (p Places) Beside(t *testing.T) {
	t.Helper()
	t.Parallel()
	asked := time.Now()
	p.program <- struct{}{}
	t.Cleanup(func() { <-p.program })
	if p.machine != stack || !testrequired.Stackless() {
		held, err := p.machine.take()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = held.Close() })
	}
	if waited := time.Since(asked); waited >= time.Second {
		t.Logf("waited %s for a place beside the others, which is in the time this test is said to have taken", waited.Round(time.Second))
	}
}

// machine is places every program on this machine shares: each is a
// file in one directory, held by its lock (flock(2)), which the system
// lets go of when the process holding it ends, however it ends, so that
// a test killed in its place leaves it free.
type machine struct {
	dir    string
	places int
}

// again is how long a test that found every place of the machine held
// waits before it looks again.
const again = 100 * time.Millisecond

// take holds one of the machine's places, waiting for as long as every
// one is held, and returns what gives it back.
func (m machine) take() (*place, error) {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, fmt.Errorf("the machine's places: %w", err)
	}
	// The directory is this user's own: one another made where this one
	// is named, or a link, is no place of this user's tests.
	if info, err := os.Lstat(m.dir); err != nil {
		return nil, fmt.Errorf("the machine's places: %w", err)
	} else if stat, ok := info.Sys().(*syscall.Stat_t); !info.IsDir() || !ok || int(stat.Uid) != os.Getuid() {
		return nil, fmt.Errorf("the machine's places: %s is not a directory of this user's", m.dir)
	}
	for {
		for n := range m.places {
			path := filepath.Join(m.dir, strconv.Itoa(n))
			file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				return nil, fmt.Errorf("the machine's place %s: %w", path, err)
			}
			err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				return &place{file: file}, nil
			}
			_ = file.Close()
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, fmt.Errorf("the machine's place %s: %w", path, err)
			}
		}
		time.Sleep(again)
	}
}

// place is one of the machine's places, held by its file's lock.
type place struct{ file *os.File }

// Close lets go of the lock, and then closes its file: a program this
// process starts is forked holding the file too, until it executes, and
// closed alone the place would be held as long as that (flock(2)), as
// core/lockfile lets go of its lock.
func (p *place) Close() error {
	unlocked := syscall.Flock(int(p.file.Fd()), syscall.LOCK_UN)
	return errors.Join(unlocked, p.file.Close())
}
