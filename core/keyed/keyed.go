// Package keyed holds a lock for each key: whoever locks a key waits for
// whoever holds it, and those that lock different keys wait for no one.
// A key's lock is kept while anyone holds it or waits for it, and let go
// of once the last of them has unlocked it, so that the keys a long-lived
// server ever locked are not kept for as long as it runs.
package keyed

import "sync"

// Locks are a lock for each key. The zero value has none held.
type Locks[K comparable] struct {
	mu   sync.Mutex
	held map[K]*lock
}

// lock is one key's lock, and how many hold it or wait for it.
type lock struct {
	sync.Mutex
	users int
}

// Lock locks a key, waiting while another holds it, and returns what
// unlocks it, which is called once.
func (l *Locks[K]) Lock(key K) (unlock func()) {
	l.mu.Lock()
	if l.held == nil {
		l.held = map[K]*lock{}
	}
	one := l.held[key]
	if one == nil {
		one = &lock{}
		l.held[key] = one
	}
	// Counted before it waits, so that the lock it waits for is not let
	// go of under it.
	one.users++
	l.mu.Unlock()
	one.Lock()
	return func() {
		one.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if one.users--; one.users == 0 {
			delete(l.held, key)
		}
	}
}
