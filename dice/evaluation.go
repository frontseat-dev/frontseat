package dice

// Evaluation holds the results of one run of an immutable declared graph.
// Seed, Start and Publish are serialized by the dispatcher. A released
// computation can read its completed prerequisites outside that lock.
// Values belong to this evaluation alone, including failure diagnostics.
type Evaluation[K comparable, V any] struct {
	requirements []*Prerequisite[K, V]
	*Topology[K]
	valid  func(V) bool
	values []V
	next   []int
	state  []phase
}

type phase uint8

const (
	waiting        phase = iota
	waitingChanged       // at least one completed prerequisite changed
	ready
	readyChanged
	blocked
	succeeded
	reused
	failed
)

// NewEvaluation takes a validity predicate that may run concurrently on workers.
func NewEvaluation[K comparable, V any](g *Topology[K], valid func(V) bool) *Evaluation[K, V] {
	n := len(g.needs)
	return &Evaluation[K, V]{Topology: g, requirements: make([]*Prerequisite[K, V], n), valid: valid, values: make([]V, n), next: make([]int, n), state: make([]phase, n)}
}

// Seed installs a member of a prevalidated dependency-closed selection
// before Start. The caller has already checked its prerequisites.
func (e *Evaluation[K, V]) Seed(i int, value V) {
	if e.state[i] != waiting || !e.valid(value) {
		panic("dice: invalid declared seed")
	}
	e.values[i], e.state[i] = value, reused
}

// Start releases roots and computations whose prerequisites were seeded.
func (e *Evaluation[K, V]) Start(release func(int)) {
	for i := range e.state {
		e.advance(i, release)
	}
}

func (e *Evaluation[K, V]) Complete(i int) bool {
	return e.state[i].successful() || e.state[i] == failed
}

// Value returns the immutable result of a completed computation.
func (e *Evaluation[K, V]) Value(i int) V { return e.values[i] }

// BlockedBy identifies the first unsuccessful prerequisite in declared
// order. Later prerequisites may still be running and must not be read.
func (e *Evaluation[K, V]) BlockedBy(i int) (int, bool) {
	if e.state[i] != blocked {
		return 0, false
	}
	return e.needs[i][e.next[i]], true
}

func (p phase) successful() bool { return p == succeeded || p == reused }

func (p phase) runnable() bool { return p == ready || p == readyChanged }

// DependenciesUnchanged reports whether a released computation has only
// unchanged prerequisites. The verdict lasts until publication.
func (e *Evaluation[K, V]) DependenciesUnchanged(i int) bool { return e.state[i] == ready }

// Unchanged is relative to this evaluation's baseline. It never travels
// with a value copied into another evaluation.
func (e *Evaluation[K, V]) Unchanged(i int) bool { return e.state[i] == reused }

// Resolution carries the worker's decision to the dispatcher. Keeping it
// outside the graph until publication lets other prerequisites finish concurrently.
type Resolution[V any] struct {
	slot  *phase
	value V
	state phase
}

func (r Resolution[V]) Value() V        { return r.value }
func (r Resolution[V]) Unchanged() bool { return r.state == reused }

// Result validates a fresh computation before any equality comparison.
func (e *Evaluation[K, V]) Result(i int, value V) Resolution[V] {
	if !e.valid(value) {
		return Resolution[V]{&e.state[i], value, failed}
	}
	return Resolution[V]{&e.state[i], value, succeeded}
}

// Replay accepts a previously verified cache answer for a released key.
func (e *Evaluation[K, V]) Replay(i int, value V) Resolution[V] {
	r := e.Result(i, value)
	if r.state == succeeded {
		r.state = reused
	}
	return r
}

// Publish makes a released computation's result visible to consumers.
// Failures release blocked consumers for reporting without running them.
func (e *Evaluation[K, V]) Publish(i int, result Resolution[V], release func(int)) {
	if result.slot != &e.state[i] {
		panic("dice: resolution belongs to another evaluation or key")
	}
	if !e.state[i].runnable() && e.state[i] != blocked {
		panic("dice: publication without release")
	}
	e.values[i] = result.value
	if e.state[i] != blocked && result.state.successful() {
		e.state[i] = result.state
	} else {
		e.state[i] = failed
	}
	for _, user := range e.users[i] {
		e.advance(user, release)
	}
}

// Resume at the first unresolved prerequisite. An out-of-order completion
// can wake a node multiple times, but only one transition releases it.
func (e *Evaluation[K, V]) advance(i int, release func(int)) {
	changed := e.state[i] == waitingChanged
	if !changed && e.state[i] != waiting {
		return
	}
	for e.next[i] < len(e.needs[i]) {
		j := e.needs[i][e.next[i]]
		switch e.state[j] {
		case reused:
		case succeeded:
			changed = true
		case failed:
			e.state[i] = blocked
			if p := e.requirements[i]; p != nil && !p.done {
				p.blocked++
				if p.blocked == len(p.users) && p.unused != nil {
					p.unused()
				}
			}
			release(i)
			return
		default:
			if changed {
				e.state[i] = waitingChanged
			}
			return
		}
		e.next[i]++
	}
	if p := e.requirements[i]; p != nil && !p.done {
		p.demand()
		if changed {
			e.state[i] = waitingChanged
		}
		return
	}
	if changed {
		e.state[i] = readyChanged
	} else {
		e.state[i] = ready
	}
	release(i)
}

// Snapshot holds successful values from one completed declared graph.
// A new evaluation owns its slots, so concurrent descendants can use
// the same snapshot without copying or ordering their writes.
type Snapshot[K comparable, V any] struct {
	graph  *Topology[K]
	values []V
	state  []phase
}

// Snapshot freezes the result slots after all workers have joined.
// Drop diagnostics and partial values before sharing the storage.
func (e *Evaluation[K, V]) Snapshot() *Snapshot[K, V] {
	var zero V
	for i, state := range e.state {
		if !state.successful() {
			e.values[i] = zero
		}
	}
	return &Snapshot[K, V]{graph: e.Topology, values: e.values, state: e.state}
}

// Resolve runs on the worker that exclusively owns a released key. Its
// dependencies have already been evaluated in declared order. The previous
// result can establish equality only after this worker obtains a new value.
// The caller publishes the result before releasing its consumers.
func (e *Evaluation[K, V]) Resolve(i int, previous *Snapshot[K, V], compute func(int) V, equal func(V, V) bool) Resolution[V] {
	if e.Complete(i) {
		return Resolution[V]{&e.state[i], e.values[i], e.state[i]}
	}
	if !e.state[i].runnable() {
		panic("dice: computation without release")
	}
	result := e.Result(i, compute(i))
	if result.state == succeeded && previous != nil && previous.graph == e.Topology &&
		previous.state[i].successful() && equal(previous.values[i], result.value) {
		return Resolution[V]{&e.state[i], previous.values[i], reused}
	}
	return result
}
