package keyed

import (
	"sync"
	"testing"
	"time"
)

// kept is how many keys' locks are kept.
func (l *Locks[K]) kept() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.held)
}

// One key is held by one at a time, and once no one holds it or waits
// for it, nothing of it is kept.
func TestAKeyIsHeldByOneAtATimeAndLetGoOfAfter(t *testing.T) {
	var l Locks[string]
	var wg sync.WaitGroup
	holding, most := 0, 0
	var counted sync.Mutex
	for range 50 {
		wg.Go(func() {
			unlock := l.Lock("a")
			counted.Lock()
			holding++
			most = max(most, holding)
			counted.Unlock()
			time.Sleep(time.Millisecond)
			counted.Lock()
			holding--
			counted.Unlock()
			unlock()
		})
	}
	wg.Wait()
	if most != 1 {
		t.Errorf("%d held one key at once", most)
	}
	if n := l.kept(); n != 0 {
		t.Errorf("%d keys are kept with no one holding them", n)
	}
}

// Different keys are held at once: one does not wait for another.
func TestDifferentKeysAreHeldAtOnce(t *testing.T) {
	var l Locks[string]
	unlock := l.Lock("a")
	defer unlock()
	done := make(chan struct{})
	go func() {
		l.Lock("b")()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("another key waited for the one held")
	}
}

// A key whose holder unlocks it while another waits is kept for the one
// waiting: whoever comes next waits for it, and is not let in beside it.
func TestAKeyIsKeptForWhoeverWaitsForIt(t *testing.T) {
	var l Locks[string]
	first := l.Lock("a")
	waiting, second := make(chan struct{}), make(chan func())
	go func() {
		close(waiting)
		second <- l.Lock("a")
	}()
	<-waiting
	for l.users("a") != 2 {
		time.Sleep(time.Millisecond)
	}
	first()
	if n := l.kept(); n != 1 {
		t.Fatalf("with one waiting, %d keys are kept", n)
	}
	unlock := <-second
	third := make(chan struct{})
	go func() {
		l.Lock("a")()
		close(third)
	}()
	select {
	case <-third:
		t.Fatal("a third held the key beside the second")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-third
	if n := l.kept(); n != 0 {
		t.Errorf("%d keys are kept with no one holding them", n)
	}
}

// users is how many hold a key or wait for it.
func (l *Locks[K]) users(key K) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if one := l.held[key]; one != nil {
		return one.users
	}
	return 0
}
