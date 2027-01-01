package dice

// Prerequisite is a shared input required only for execution in one
// evaluation. It contributes no output to the retained result. The
// dispatcher serializes attachment and publication with action releases.
type Prerequisite[K comparable, V any] struct {
	e       *Evaluation[K, V]
	users   []int
	blocked int
	unused  func()
	needed  func()
	done    bool
	err     error
}

// Require attaches an execution prerequisite before Start or after a
// replay miss. In the latter case it returns whether the caller must
// yield its released slot until publication.
func (e *Evaluation[K, V]) Require(i int, p *Prerequisite[K, V]) bool {
	if p.e == nil {
		p.e = e
	}
	if p.e != e || e.requirements[i] != nil || e.state[i] != waiting && !e.state[i].runnable() {
		panic("dice: invalid execution prerequisite")
	}
	e.requirements[i] = p
	if p.done {
		return false
	}
	p.users = append(p.users, i)
	if e.state[i].runnable() {
		p.demand()
	}
	switch e.state[i] {
	case ready:
		e.state[i] = waiting
	case readyChanged:
		e.state[i] = waitingChanged
	}
	return true
}

// Consumer selects a live requester. A failed ordinary input can make
// the prerequisite unnecessary before its worker starts.
func (p *Prerequisite[K, V]) Consumer() (int, bool) {
	for _, i := range p.users {
		if p.e.state[i] == waiting || p.e.state[i] == waitingChanged {
			return i, true
		}
	}
	return 0, false
}

// Publish releases only consumers whose ordinary inputs also succeeded.
// The consumer owns diagnostics and retry policy for execution failures.
func (p *Prerequisite[K, V]) Publish(err error, release func(int)) {
	if p.done {
		panic("dice: repeated prerequisite result")
	}
	p.unused = nil
	p.done, p.err = true, err
	for _, i := range p.users {
		p.e.advance(i, release)
	}
	p.users = nil
}

// PrerequisiteError reports the failure for a released consumer.
func (e *Evaluation[K, V]) PrerequisiteError(i int) error {
	if e.requirements[i] != nil {
		return e.requirements[i].err
	}
	return nil
}

// OnUnused registers cleanup for an in-flight prerequisite. It runs
// under the dispatch lock if the last consumer becomes blocked before
// publication. It must not wait for the worker.
func (p *Prerequisite[K, V]) OnUnused(cancel func()) { p.unused = cancel }

// OnNeeded registers a one-shot notification under the dispatch lock.
// It fires when a consumer has all ordinary inputs but still awaits p.
func (p *Prerequisite[K, V]) OnNeeded(f func()) { p.needed = f }

func (p *Prerequisite[K, V]) demand() {
	if f := p.needed; f != nil {
		p.needed = nil
		f()
	}
}
