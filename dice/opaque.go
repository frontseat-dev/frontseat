package dice

import "errors"

// ErrOpaqueScope prevents a handle from carrying a result between readers.
var ErrOpaqueScope = errors.New("opaque value belongs to a different DICE reader")

// OpaqueValue belongs to the transaction or computation that acquired it.
// Never retain it in a key or a cached answer.
type OpaqueValue[I, T any, K Key[I, T]] struct {
	owner reader[I]
	key   K
}

// ComputeOpaque evaluates the base without registering a dependency.
// The caller records a read only by projecting or consuming the value.
func ComputeOpaque[I, T any, K Key[I, T]](c reader[I], k K) (OpaqueValue[I, T, K], error) {
	key := query[I, T, K]{k}
	var err error
	if scope, ok := c.(*Computations[I]); ok {
		scope.finishChild()
		r := scope.reads
		if r.failed == nil {
			if r.activity != nil {
				r.activity.edge(key)
			}
			_, r.failed = r.worker.get(key)
		}
		err = r.failed
	} else {
		_, err = c.readKey(key)
	}
	if err != nil {
		return OpaqueValue[I, T, K]{}, err
	}
	return OpaqueValue[I, T, K]{owner: c, key: k}, nil
}

// OpaqueIntoValue depends on the full base, including its validity.
func OpaqueIntoValue[I, T any, K Key[I, T]](c reader[I], v OpaqueValue[I, T, K]) (T, error) {
	if v.owner != c {
		var zero T
		return zero, ErrOpaqueScope
	}
	return Compute(c, v.key)
}

// ProjectionKey selects a value from a base without reading other keys.
// I is untracked request data, suitable for diagnostics. Every input that
// affects the answer must be represented by the base or projection key.
// Equal must include every part of the result visible to consumers.
type ProjectionKey[I, T, V any] interface {
	comparable
	Project(T, I) V
	Equal(V, V) bool
}

// Projection records only the projected key as a dependency. Its own
// computation reads the base through DICE, including on later revisions.
func Projection[I, T, V any, K Key[I, T], P ProjectionKey[I, T, V]](c reader[I], v OpaqueValue[I, T, K], p P) (V, error) {
	if v.owner != c {
		var zero V
		return zero, ErrOpaqueScope
	}
	return Compute(c, projected[I, T, V, K, P]{v.key, p})
}

type projected[I, T, V any, K Key[I, T], P ProjectionKey[I, T, V]] struct {
	base K
	part P
}

func (k projected[I, T, V, K, P]) Compute(c *Computations[I]) (V, error) {
	v, err := Compute(c, k.base)
	if err != nil {
		var zero V
		return zero, err
	}
	return k.part.Project(v, c.Input), nil
}

func (k projected[I, T, V, K, P]) Equal(a, b V) bool { return k.part.Equal(a, b) }
func (k projected[I, T, V, K, P]) Valid(v V) bool {
	return validValue(k.part, v)
}
