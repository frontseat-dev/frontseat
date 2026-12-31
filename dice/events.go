package dice

import (
	"errors"
	"fmt"
	"strings"
)

// DetectCycles controls optional cycle observation. The worker always
// rejects cycles that would deadlock a request.
type DetectCycles uint8

const (
	CyclesEnabled DetectCycles = iota
	CyclesDisabled
)

// UnmarshalText accepts Buck2's case-insensitive cycle modes.
func (m *DetectCycles) UnmarshalText(text []byte) error {
	mode := strings.ToLower(string(text))
	if len(mode) != len(text) {
		mode = ""
	}
	switch mode {
	case "enabled":
		*m = CyclesEnabled
	case "disabled":
		*m = CyclesDisabled
	default:
		return fmt.Errorf("dice: invalid cycle mode %q", text)
	}
	return nil
}

// Options configures one engine. Callbacks may run concurrently on different
// workers. They must be safe for concurrent use and must not wait on DICE.
type Options struct {
	Event         func(Event)
	Activated     func(Activation)
	CycleDetector CycleDetector
	DetectCycles  DetectCycles

	// Spawn schedules asynchronous work, including ComputeContext requests
	// and parallel join workers. It must return promptly and run the function
	// exactly once, even when the request has been canceled. Inline work
	// stays on its caller. Parents can wait for children, so queued children
	// must make progress even when their parent is waiting. The default
	// starts a goroutine.
	Spawn func(func())
}

// NewEngineWithOptions copies the configuration for the engine's lifetime.
func NewEngineWithOptions[I any](options Options) *Engine[I] {
	e := NewEngine[I]()
	e.graph.options = &options
	return e
}

func (o *Options) spawn(work func()) {
	if o != nil && o.Spawn != nil {
		o.Spawn(work)
		return
	}
	go work()
}

// EventKind marks transitions while resolving a key.
type EventKind uint8

const (
	Started EventKind = iota
	CheckDepsStarted
	CheckDepsFinished
	ComputeStarted
	ComputeFinished
	Finished
)

// Event names a worker's current phase and the concrete key being resolved.
// Reading a current value needs no worker and emits no events.
type Event struct {
	Kind EventKind
	Key  any
}

// Activation describes successful resolution, including dependency checks
// that reused an existing answer. The listener owns the dependency slice.
// Resolution alone does not guarantee that the enclosing batch will commit.
type Activation struct {
	Key          any
	Dependencies []any
	Data         any
	Reused       bool
}

// CycleDetector observes active workers. Start may return nil to omit edge
// notifications for a key. Finish pairs with Start even when a worker fails.
// DICE still checks for cycles independently.
type CycleDetector interface {
	Start(key any) CycleGuard
	Finish(key any)
}

// CycleGuard receives direct reads, including attempted reads that fail.
// Parallel join branches may report edges concurrently.
type CycleGuard interface {
	AddEdge(key any)
}

// CycleGuard returns this computation's guard, or nil if none was installed.
func (c *Computations[I]) CycleGuard() CycleGuard {
	c.finishChild()
	if a := c.reads.activity; a != nil {
		return a.guard
	}
	return nil
}

// StoreEvaluationData attaches data to the key's activation once per
// evaluation. DICE never retains this data with the cached answer.
func (c *Computations[I]) StoreEvaluationData(data any) error {
	c.finishChild()
	if c.reads.activity == nil {
		c.reads.activity = &activity{}
	}
	a := c.reads.activity
	if a.stored {
		return errors.New("dice: evaluation data already stored")
	}
	a.data, a.stored = data, true
	return nil
}

// A worker keeps diagnostic state separate from the persistent result.
type activity struct {
	options           *Options
	key               any
	guard             CycleGuard
	data              any
	stored, evaluated bool
}

func (a *activity) emit(kind EventKind) {
	if a.options != nil && a.options.Event != nil {
		a.options.Event(Event{kind, a.key})
	}
}

func (a *activity) begin() {
	a.evaluated = true
	a.emit(ComputeStarted)
}

func (a *activity) edge(key any) {
	if a != nil && a.guard != nil {
		a.guard.AddEdge(keyOf(key))
	}
}

func (w *worker[K, V]) resolveTracked(k K, n *node[K, V]) (*result[K, V], error) {
	o := w.graph.options
	a := &activity{options: o, key: keyOf(k)}
	a.emit(Started)
	defer a.emit(Finished)
	if detector := o.CycleDetector; detector != nil && o.DetectCycles == CyclesEnabled {
		a.guard = detector.Start(a.key)
		defer detector.Finish(a.key)
	}
	v, err := w.resolveWith(k, n, a)
	if err == nil && o.Activated != nil && w.ctx.Err() == nil {
		deps := make([]any, len(v.deps))
		for i, d := range v.deps {
			deps[i] = keyOf(d.key)
		}
		o.Activated(Activation{Key: a.key, Dependencies: deps, Data: a.data, Reused: !a.evaluated})
	}
	return v, err
}
