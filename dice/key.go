package dice

import "context"

// Key identifies an immutable computation over revision input I with result T.
// Equality must imply interchangeability for every consumer. Keys must be
// safe map keys and must never capture a snapshot or a computation context.
//
// A key may implement Valid(T) bool. A false result is usable within
// the current live version. Its value and all dependent computations
// expire when inputs change or the last reader closes. Errors always
// bypass publication. ChangedTo supplies an explicit input and does
// not call Valid.
type Key[I, T any] interface {
	comparable
	Compute(*Computations[I]) (T, error)
	Equal(T, T) bool
}

// Computations is scoped to a single synchronous Compute call.
type Computations[I any] struct {
	context.Context
	Input I
	reads *reads[dependency[I], any]
}

type reader[I any] interface {
	readKey(dependency[I]) (any, error)
}

func (c *Computations[I]) readKey(k dependency[I]) (any, error) { return c.reads.read(k) }

// Compute requests a root from a Transaction or records a dependency
// when called inside a key's Computations.
func Compute[I, T any, K Key[I, T]](c reader[I], k K) (T, error) {
	v, err := c.readKey(query[I, T, K]{k})
	return unpack[T](v, err)
}

// Type erasure is confined to the graph boundary. The concrete query type
// includes the key and result types. A box also preserves nil interfaces.
type dependency[I any] interface {
	compute(*Computations[I]) (any, error)
	equal(any, any) bool
}
type query[I, T any, K Key[I, T]] struct{ k K }
type box[T any] struct{ value T }

func (q query[I, T, K]) compute(c *Computations[I]) (any, error) {
	v, err := q.k.Compute(c)
	if valid, ok := any(q.k).(interface{ Valid(T) bool }); ok && err == nil {
		c.reads.result.transient = !valid.Valid(v)
	}
	return box[T]{v}, err
}

func (q query[I, T, K]) equal(a, b any) bool {
	return q.k.Equal(a.(box[T]).value, b.(box[T]).value)
}

func unpack[T any](v any, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return v.(box[T]).value, nil
}

// ComputeJoin requests independent dependencies in input order, sharing the
// worker budget of ComputeMany. With one worker it reads them inline.
func ComputeJoin[I, T any, K Key[I, T]](c *Computations[I], keys []K) ([]T, error) {
	r := c.reads
	if r.failed != nil {
		return nil, r.failed
	}
	out := make([]T, len(keys))
	if r.worker.limit < 2 || len(keys) < 2 {
		for i, k := range keys {
			v, err := Compute(c, k)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	// Each worker writes a distinct slot. Only the parent appends to the
	// dependency list, preserving the exact read order for revalidation.
	deps := make([]edge[dependency[I], any], len(keys))
	r.failed = r.worker.run(len(keys), func(w *worker[dependency[I], any], i int) error {
		key := query[I, T, K]{keys[i]}
		v, err := w.get(key)
		if err != nil {
			return err
		}
		deps[i] = v.edge(key)
		out[i] = v.value.(box[T]).value
		return nil
	})
	if r.failed != nil {
		return nil, r.failed
	}
	r.result.deps = append(r.result.deps, deps...)
	return out, nil
}
