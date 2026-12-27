package reapi

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
)

func TestOptionalCacheOpeningCannotHoldUpAnotherRead(t *testing.T) {
	g := new(Grid)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	g.CacheOutputs(func(ctx context.Context) (*grpc.ClientConn, error) {
		close(started)
		<-release
		return nil, context.Canceled
	})
	go func() { defer close(finished); g.copies(t.Context()) }()
	<-started
	defer func() { close(release); <-finished }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() { defer close(done); g.copies(ctx) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled read blocked behind cache startup")
	}
}

func TestOptionalCacheLeavesTimeForRemoteRead(t *testing.T) {
	g := new(Grid)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	g.CacheOutputs(func(cache context.Context) (*grpc.ClientConn, error) {
		<-cache.Done()
		return nil, cache.Err()
	})
	if g.copies(ctx) != nil || ctx.Err() != nil {
		t.Fatal("cache startup took the remote deadline")
	}
}
