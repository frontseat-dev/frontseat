package testrun_test

import (
	"bufio"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testrun"
)

// most runs six tests in each of the programs given, each test taking
// its program's place, and returns the most that ran at once of all of
// them. Every test ran.
func most(t *testing.T, programs ...testrun.Places) int32 {
	t.Helper()
	var running, most, ran atomic.Int32
	t.Run("beside", func(t *testing.T) {
		for _, places := range programs {
			for range 6 {
				t.Run("one", func(t *testing.T) {
					places.Beside(t)
					now := running.Add(1)
					for {
						seen := most.Load()
						if now <= seen || most.CompareAndSwap(seen, now) {
							break
						}
					}
					// Long enough for every test with a place to be
					// running at once.
					time.Sleep(100 * time.Millisecond)
					running.Add(-1)
					ran.Add(1)
				})
			}
		}
	})
	if want := int32(6 * len(programs)); ran.Load() != want {
		t.Fatalf("%d of %d tests ran", ran.Load(), want)
	}
	return most.Load()
}

// No more tests of a program run beside each other than it has places,
// and each place is given back when its test has ended: of six tests
// given two places, never more than two are running, and all six run.
// The control is the same six given six places, of which more than two
// run at once.
func TestNoMoreTestsRunBesideEachOtherThanThereArePlaces(t *testing.T) {
	if got := most(t, testrun.OnMachine(2, t.TempDir(), 12)); got > 2 {
		t.Errorf("%d tests ran at once with two places", got)
	}
	if got := most(t, testrun.OnMachine(6, t.TempDir(), 12)); got <= 2 {
		t.Errorf("%d tests ran at once with six places, want more than two: the bound is the places', not the tests'", got)
	}
}

// No more places of a machine are held at once than it has, whoever
// holds them: of six holders on a machine of two places, never more than
// two hold one at once, and each comes to hold one. Each holds its place
// by a lock of its own, as a program does. The control is four holders
// on a machine of four places, who all hold one at the same moment.
func TestNoMoreTestsOfAllProgramsRunBesideEachOtherThanTheMachineHasPlaces(t *testing.T) {
	dir := t.TempDir()
	var holding, most atomic.Int32
	var holders sync.WaitGroup
	for range 6 {
		holders.Go(func() {
			place, err := testrun.Take(dir, 2)
			if err != nil {
				t.Error(err)
				return
			}
			now := holding.Add(1)
			for seen := most.Load(); now > seen && !most.CompareAndSwap(seen, now); seen = most.Load() {
			}
			time.Sleep(20 * time.Millisecond)
			holding.Add(-1)
			if err := place.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	holders.Wait()
	if got := most.Load(); got > 2 {
		t.Errorf("%d places of a machine of two were held at once", got)
	}

	roomy := t.TempDir()
	met := make(chan struct{})
	var arrived atomic.Int32
	for range 4 {
		holders.Go(func() {
			place, err := testrun.Take(roomy, 4)
			if err != nil {
				t.Error(err)
				return
			}
			defer place.Close()
			if arrived.Add(1) == 4 {
				close(met)
			}
			select {
			case <-met:
			case <-time.After(10 * time.Second):
				t.Error("four holders on a machine of four places did not all hold one at once")
			}
		})
	}
	holders.Wait()
}

// holding is set for the program TestAPlaceItsProcessHeldWhenKilledIsFree
// starts: it holds the machine's one place there, says so, and waits to
// be killed.
const holding = "TESTRUN_PLACES_HOLDING"

// A place another process holds is held to this one, until that process
// is killed in it: the system lets go of its lock, and the place is free.
func TestAPlaceItsProcessHeldWhenKilledIsFree(t *testing.T) {
	if dir := os.Getenv(holding); dir != "" {
		held, err := testrun.Take(dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("held\n")
		// Held until it is killed: nothing lets go of it before.
		time.Sleep(time.Hour)
		held.Close()
		return
	}
	dir := t.TempDir()
	other := exec.Command(os.Args[0], "-test.run=^TestAPlaceItsProcessHeldWhenKilledIsFree$")
	other.Env = append(os.Environ(), holding+"="+dir)
	out, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	said := bufio.NewScanner(out)
	for said.Scan() && said.Text() != "held" {
	}
	if said.Text() != "held" {
		t.Fatal("the other process ended without saying it held the place")
	}
	taken := make(chan error, 1)
	go func() {
		place, err := testrun.Take(dir, 1)
		if err == nil {
			err = place.Close()
		}
		taken <- err
	}()
	// The control: held by the other process, the place is not taken.
	select {
	case <-taken:
		t.Fatal("a place another process holds was taken")
	case <-time.After(time.Second):
	}
	if err := other.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-taken:
		if err != nil {
			t.Fatalf("the place of a process killed in it: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the place of a process killed in it was not free")
	}
}
