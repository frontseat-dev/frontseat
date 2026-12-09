package lockfile_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/core/lockfile"
)

// A lock is one holder's at a time: taken where it is free, the file
// made, said held where another has it, and free again once that one
// has closed its file.
func TestALockIsOneHoldersAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, held, err := lockfile.Try(path)
	if err != nil || held {
		t.Fatalf("a lock no one holds: held %v, %v", held, err)
	}
	if again, held, err := lockfile.Try(path); err != nil || !held || again != nil {
		t.Fatalf("a lock another holds: held %v, a file %v, %v", held, again != nil, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	after, held, err := lockfile.Try(path)
	if err != nil || held {
		t.Fatalf("a lock let go of: held %v, %v", held, err)
	}
	after.Close()
}

// A lock that cannot be opened is an error, and is not said held.
func TestALockThatCannotBeOpenedIsNotSaidHeld(t *testing.T) {
	for name, take := range map[string]func(string) (bool, error){
		"tried": func(path string) (bool, error) { _, held, err := lockfile.Try(path); return held, err },
		"taken": func(path string) (bool, error) { _, held, err := lockfile.Take(path); return held, err },
	} {
		if held, err := take(filepath.Join(t.TempDir(), "no directory", "lock")); err == nil || held {
			t.Errorf("%s: held %v, %v; want an error", name, held, err)
		}
	}
}

// A lock held for an instant is waited for and taken, where trying it
// once is refused (the control); one that stays held is said held once
// a moment has passed, and not before.
func TestALockHeldForAnInstantIsWaitedForAndOneThatStaysHeldIsNot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	holder, _, err := lockfile.Try(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, held, _ := lockfile.Try(path); !held {
		t.Fatal("the control: a lock that is held was taken at the first try")
	}
	letGo := time.AfterFunc(lockfile.Moment/5, func() { holder.Close() })
	defer letGo.Stop()
	lock, held, err := lockfile.Take(path)
	if err != nil || held {
		t.Fatalf("a lock let go of within the moment: held %v, %v", held, err)
	}
	begun := time.Now()
	if _, held, err := lockfile.Take(path); err != nil || !held {
		t.Fatalf("a lock that stays held: held %v, %v", held, err)
	}
	if waited := time.Since(begun); waited < lockfile.Moment {
		t.Errorf("a lock that stays held was said held after %s, before the moment (%s) had passed", waited, lockfile.Moment)
	}
	lock.Close()
}
