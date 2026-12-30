package dice

// Evaluation holds the results of one run of an immutable declared graph.
// Seed, Start and Publish are serialized by the dispatcher. A released
// computation can read its completed prerequisites outside that lock.
// Values belong to this evaluation alone, including failure diagnostics.
type Evaluation[K comparable, V any] struct {
	*Topology[K]
	valid  func(V) bool
	values []V
	next   []int
	state  []phase
}

type phase uint8

const (
	waiting phase = iota
	ready
	blocked
	succeeded
	failed
)

func NewEvaluation[K comparable, V any](g *Topology[K], valid func(V) bool) *Evaluation[K, V] {
	n := len(g.needs)
	return &Evaluation[K, V]{Topology: g, valid: valid, values: make([]V, n), next: make([]int, n), state: make([]phase, n)}
}

// Seed installs a member of a prevalidated dependency-closed selection
// before Start. The caller has already checked its prerequisites.
func (e *Evaluation[K, V]) Seed(i int, value V) {
	if e.state[i] != waiting || !e.valid(value) {
		panic("dice: invalid declared seed")
	}
	e.values[i], e.state[i] = value, succeeded
}

// Start releases roots and computations whose prerequisites were seeded.
func (e *Evaluation[K, V]) Start(release func(int)) {
	for i := range e.state {
		e.advance(i, release)
	}
}

func (e *Evaluation[K, V]) Complete(i int) bool {
	return e.state[i] == succeeded || e.state[i] == failed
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

// Publish makes a released computation's result visible to consumers.
// Failures release blocked consumers for reporting without running them.
func (e *Evaluation[K, V]) Publish(i int, value V, release func(int)) {
	if e.state[i] != ready && e.state[i] != blocked {
		panic("dice: publication without release")
	}
	e.values[i] = value
	if e.state[i] == ready && e.valid(value) {
		e.state[i] = succeeded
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
	if e.state[i] != waiting {
		return
	}
	for e.next[i] < len(e.needs[i]) {
		j := e.needs[i][e.next[i]]
		if !e.Complete(j) {
			return
		}
		if e.state[j] == failed {
			e.state[i] = blocked
			release(i)
			return
		}
		e.next[i]++
	}
	e.state[i] = ready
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
		if state != succeeded {
			e.values[i] = zero
		}
	}
	return &Snapshot[K, V]{graph: e.Topology, values: e.values, state: e.state}
}

// Resolve runs on the worker that exclusively owns a released key. Its
// dependencies have already been evaluated in declared order. The previous
// result can establish equality only after this worker obtains a new value.
// The caller publishes the result before releasing its consumers.
func (e *Evaluation[K, V]) Resolve(i int, previous *Snapshot[K, V], compute func(int) V, equal func(V, V) bool) (V, bool) {
	if e.Complete(i) {
		return e.values[i], false
	}
	if e.state[i] != ready {
		panic("dice: computation without release")
	}
	value := compute(i)
	if previous != nil && previous.graph == e.Topology && previous.state[i] == succeeded && equal(previous.values[i], value) {
		return previous.values[i], true
	}
	return value, false
}
