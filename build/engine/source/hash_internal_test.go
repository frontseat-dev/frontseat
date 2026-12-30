package source

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Hold the first file open at the settlement check. Every concurrent
// metadata reader would otherwise open and hash the same file.
func TestConcurrentRequestsHashASettledFileOnce(t *testing.T) {
	withBlockedHash(t, func(t *testing.T, s *Snapshot, root string, release chan struct{}) {
		type result struct {
			hash string
			err  error
		}
		done := make(chan result, 8)
		for range cap(done) {
			go func() { hash, _, _, err := s.FileIn(root, "file"); done <- result{hash, err} }()
		}
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan error, 2)
		go func() { _, _, _, err := s.FileInContext(ctx, root, "file"); stopped <- err }()
		go func() { _, _, err := s.Digest(ctx, "", "file"); stopped <- err }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		cancelled := len(stopped) == cap(stopped)
		close(release)
		for range cap(stopped) {
			if err := <-stopped; !errors.Is(err, context.Canceled) || !cancelled {
				t.Errorf("waiter stopped before release %t, err %v", cancelled, err)
			}
		}
		var want string
		for range cap(done) {
			got := <-done
			if got.err != nil || got.hash == "" || want != "" && got.hash != want {
				t.Fatalf("inconsistent file: %+v", got)
			}
			want = got.hash
		}
		if n := s.Hashed(); n != 1 {
			t.Errorf("hashed %d times, want once", n)
		}
	})
}

func TestWaitingReaderRetriesAfterFirstReaderCancels(t *testing.T) {
	withBlockedHash(t, func(t *testing.T, s *Snapshot, root string, release chan struct{}) {
		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		go func() { _, _, err := s.Digest(ctx, "", "file"); first <- err }()
		synctest.Wait()
		waiter := make(chan error, 1)
		go func() {
			hash, _, _, err := s.FileIn(root, "file")
			if err == nil && hash == "" {
				err = errors.New("missing hash")
			}
			waiter <- err
		}()
		synctest.Wait()
		cancel()
		close(release)
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("first reader returned %v", err)
		}
		if err := <-waiter; err != nil {
			t.Fatal(err)
		}
	})
}

func withBlockedHash(t *testing.T, check func(*testing.T, *Snapshot, string, chan struct{})) {
	t.Helper()
	tree, _ := one(t)
	k := &Keeper{}
	s := take(t, k, tree)
	now := later()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		k.now = func() time.Time { <-release; return now }
		check(t, s, tree.Root, release)
	})
}
