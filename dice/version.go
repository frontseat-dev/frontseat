package dice

import (
	"context"
	"sync"
	"sync/atomic"
)

// Versions orders requests sharing a retained graph. One owner issues
// versions in admission order, before work can finish out of order.
type Versions struct{ next atomic.Uint64 }

// Version orders publication only. It says nothing about input equality.
// All phases of one request use the same version, including retries.
type Version struct{ sequence uint64 }

func (v *Versions) Next() Version { return Version{sequence: v.next.Add(1)} }

type versionKey struct{}

// Bind carries the request version across phases with distinct lifetimes.
func (v Version) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, versionKey{}, v)
}

func versionOf(ctx context.Context) Version {
	v, _ := ctx.Value(versionKey{}).(Version)
	return v
}

// Latest retains one immutable result. An older request may still finish
// and use its own answer. Only completed publications advance this slot.
type Latest[T any] struct {
	mu      sync.Mutex
	version Version
	value   *T
}

func (l *Latest[T]) Load() *T {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.value
}

func (l *Latest[T]) Store(ctx context.Context, value *T) {
	v := versionOf(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() == nil && v.sequence >= l.version.sequence {
		l.version, l.value = v, value
	}
}
