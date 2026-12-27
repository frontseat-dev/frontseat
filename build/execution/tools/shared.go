package tools

import (
	"context"
	"errors"
	"sync"
)

// ErrEnded is what a provisioner that was joined answers whatever would
// have it ask the grid again: its run has ended, and the grid it asked
// may be closed.
var ErrEnded = errors.New("the tools of a run that has ended were asked for")

// shared is work several may wait on, done once for all of them, and
// what it answered, kept by a key. The work runs on no waiter's context:
// one that gives up is told so at once and leaves the others their
// answer, and the work is stopped when none waits for it any more, with
// nothing of it kept, so that one that asks later asks anew. An answer
// is kept before the waiters are told: one that comes once the work is
// over finds it kept, and does not ask again. No lock is held while the
// work runs, so work under one key holds up none under another.
//
// Work told to stop has stopped only once it returns, which may be a
// while after: whoever gave up is not kept waiting for it. Whoever is to
// close what the work uses joins it first (join), and no work is begun
// from then on.
type shared[T any] struct {
	mu    sync.Mutex
	kept  map[string]T
	going map[string]*flight[T]
	// running is the work that has not returned yet, stopped or not. It
	// is added to under mu, and only while ended is not set.
	running sync.WaitGroup
	// ended is set by join: no work is begun after it.
	ended bool
}

// join takes no more work, stops the work that is going and returns once
// all of it has returned, whoever waits for it being told it was
// stopped. Work asked for from then on is refused (ErrEnded) and not
// begun, so nothing is begun that join does not wait for; what was
// answered and kept is still given.
func (s *shared[T]) join() {
	s.mu.Lock()
	s.ended = true
	for _, f := range s.going {
		f.stop()
	}
	s.mu.Unlock()
	s.running.Wait()
}

// flight is work being done, and those that wait for it.
type flight[T any] struct {
	done    chan struct{}
	stop    context.CancelFunc
	waiting int
	given   T
	err     error
}

// known returns what was answered for a key and kept, if anything was,
// so that a caller makes the work it would hand do only where nothing
// was.
func (s *shared[T]) known(key string) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	given, there := s.kept[key]
	return given, there
}

// do returns what the work answers for a key: kept, or being done, or
// done now by work, which is given a context of its own. Once joined, it
// begins no work, and answers ErrEnded where it would.
func (s *shared[T]) do(ctx context.Context, key string, work func(context.Context) (T, error)) (T, error) {
	s.mu.Lock()
	if given, there := s.kept[key]; there {
		s.mu.Unlock()
		return given, nil
	}
	f := s.going[key]
	if f == nil {
		if s.ended {
			s.mu.Unlock()
			var none T
			return none, ErrEnded
		}
		doing, stop := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight[T]{done: make(chan struct{}), stop: stop}
		if s.going == nil {
			s.going = map[string]*flight[T]{}
		}
		s.going[key] = f
		s.running.Add(1)
		go func() {
			defer s.running.Done()
			defer stop()
			given, err := work(doing)
			s.mu.Lock()
			// The last waiter may have abandoned this work and a new
			// request may already have published its own answer.
			if err == nil && s.going[key] == f {
				if s.kept == nil {
					s.kept = map[string]T{}
				}
				s.kept[key] = given
			}
			if s.going[key] == f {
				delete(s.going, key)
			}
			f.given, f.err = given, err
			s.mu.Unlock()
			close(f.done)
		}()
	}
	f.waiting++
	s.mu.Unlock()
	select {
	case <-f.done:
		return f.given, f.err
	case <-ctx.Done():
		s.mu.Lock()
		defer s.mu.Unlock()
		if f.waiting--; f.waiting == 0 {
			// None waits for it: it is stopped, and forgotten, so that one
			// that asks later asks anew.
			f.stop()
			if s.going[key] == f {
				delete(s.going, key)
			}
		}
		var none T
		return none, ctx.Err()
	}
}

// onceEach is what is made once for each key, by the first that asks
// for it, while whoever asks meanwhile waits for what it made rather
// than making it again. It waits on nothing of the grid, only on what
// is read and worked out where the daemon is, so a waiter is not let go
// of when it gives up. What failed is not kept: one that asks later
// makes it anew.
type onceEach[T any] struct {
	mu   sync.Mutex
	each map[string]*madeOnce[T]
}

// madeOnce is what is made for one key, once.
type madeOnce[T any] struct {
	once  sync.Once
	given T
	err   error
}

// do returns what work made for a key, made now where it was not.
func (o *onceEach[T]) do(key string, work func() (T, error)) (T, error) {
	o.mu.Lock()
	m := o.each[key]
	if m == nil {
		if o.each == nil {
			o.each = map[string]*madeOnce[T]{}
		}
		m = &madeOnce[T]{}
		o.each[key] = m
	}
	o.mu.Unlock()
	m.once.Do(func() { m.given, m.err = work() })
	if m.err != nil {
		o.mu.Lock()
		if o.each[key] == m {
			delete(o.each, key)
		}
		o.mu.Unlock()
	}
	return m.given, m.err
}
