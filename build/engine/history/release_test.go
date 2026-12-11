package history_test

import (
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/history"
)

// A directory of runs let go of (Release) is taken again at once by the
// same process, beside goroutines that start programs too: a program
// forked while the lock's file was open has it open until it executes,
// and the lock is let go of before its file is closed (lockfile.Lock),
// so that program holds nothing. Closed without letting go, the lock
// was held that long, and the directory refused, "where another daemon
// keeps its builds", once in some three thousand times under load
// beside Open's wait (lockfile.Take), and some two hundred times
// without it. The control is the same with no program started.
func TestADirectoryLetGoOfIsTakenAgainBesideProgramsThatStart(t *testing.T) {
	refusedOf := func(starters int) (refused int, started int64) {
		dir := t.TempDir()
		var stop atomic.Bool
		var count atomic.Int64
		var wg sync.WaitGroup
		for range starters {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stop.Load() {
					_ = exec.Command("/usr/bin/true").Run()
					count.Add(1)
				}
			}()
		}
		for range 3000 {
			store, err := history.Open(dir)
			if err != nil {
				refused++
				continue
			}
			store.Release()
		}
		stop.Store(true)
		wg.Wait()
		return refused, count.Load()
	}
	if refused, _ := refusedOf(0); refused != 0 {
		t.Fatalf("the control: refused %d times with no program started", refused)
	}
	refused, started := refusedOf(4)
	t.Logf("beside %d programs started, the directory this process had let go of was refused it %d times of 3000", started, refused)
	if refused != 0 {
		t.Errorf("a directory let go of was refused %d times: a started program held its lock until it executed", refused)
	}
}
