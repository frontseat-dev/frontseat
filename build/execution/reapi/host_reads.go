package reapi

import "sync"

// hostReads batches callers queued behind a read of the same path. A new
// caller must never take a hash whose read started before it arrived:
// the executable could already have been replaced. No hash is retained.
type hostReads struct {
	mu   sync.Mutex
	tail map[string]*hostRead
}

type hostRead struct {
	started bool
	done    chan struct{}
	hash    string
	err     error
}

func (r *hostReads) hash(path string, read func(string) (string, error)) (string, error) {
	r.mu.Lock()
	previous := r.tail[path]
	if previous != nil && !previous.started {
		r.mu.Unlock()
		<-previous.done
		return previous.hash, previous.err
	}
	if r.tail == nil {
		r.tail = make(map[string]*hostRead)
	}
	current := &hostRead{started: previous == nil, done: make(chan struct{})}
	r.tail[path] = current
	r.mu.Unlock()
	if previous != nil {
		<-previous.done
		r.mu.Lock()
		current.started = true
		r.mu.Unlock()
	}
	current.hash, current.err = read(path)
	r.mu.Lock()
	if r.tail[path] == current {
		delete(r.tail, path)
	}
	close(current.done)
	r.mu.Unlock()
	return current.hash, current.err
}
