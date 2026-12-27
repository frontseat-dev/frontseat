package reapi

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// A tree seen held is gone by for as long as an answer is (execution.CacheLifetime),
// and no longer: past it, the grid is asked again. The control is a
// second short of it.
func TestATreeSeenHeldIsGoneByForAsLongAsAnAnswerIs(t *testing.T) {
	now := time.Now()
	g := &Grid{stored: stored{now: func() time.Time { return now }}}
	tree, root := digest.NewFromBlob([]byte("tree")), digest.NewFromBlob([]byte("root"))
	if _, err := g.importTree(t.Context(), tree, nil, func(context.Context, digest.Digest) (digest.Digest, error) { return root, nil }); err != nil {
		t.Fatal(err)
	}
	now = now.Add(execution.CacheLifetime - time.Second)
	if got, known := g.stored.lookup(tree, nil); !known || got != root {
		t.Errorf("a second short of how long an answer lasts: root %v, known %v; want %v known", got, known, root)
	}
	now = now.Add(time.Second)
	if _, known := g.stored.lookup(tree, nil); known {
		t.Error("as long as an answer lasts after it was seen: known; want the grid asked again")
	}
}

// A tree seen held while the grid was found to have let something go is
// not kept: it was asked of before that was known. The control is the
// same tree seen with nothing let go of meanwhile, which is kept.
func TestATreeSeenHeldAcrossALossIsNotKept(t *testing.T) {
	g := &Grid{}
	tree, root := digest.NewFromBlob([]byte("tree")), digest.NewFromBlob([]byte("root"))
	calls := 0
	store := func(context.Context, digest.Digest) (digest.Digest, error) {
		calls++
		if calls == 1 {
			g.letGo()
		}
		return root, nil
	}
	if _, err := g.importTree(t.Context(), tree, nil, store); err != nil {
		t.Fatal(err)
	}
	if _, known := g.stored.lookup(tree, nil); known {
		t.Fatal("kept a tree across eviction")
	}
	if _, err := g.importTree(t.Context(), tree, nil, store); err != nil {
		t.Fatal(err)
	}
	if got, known := g.stored.lookup(tree, nil); !known || got != root {
		t.Errorf("the control, nothing let go of meanwhile: root %v, known %v; want %v known", got, known, root)
	}
}

func TestWorkerRootIsTrustedAgainAfterTheLossExpires(t *testing.T) {
	now := time.Now()
	g := &Grid{stored: stored{now: func() time.Time { return now }}}
	tree, root := digest.NewFromBlob([]byte("tree")), digest.NewFromBlob([]byte("root"))
	g.letGo()
	if _, known := g.stored.lookup(tree, root.ToProto()); known {
		t.Fatal("trusted an evicted root")
	}
	now = now.Add(execution.CacheLifetime)
	if got, known := g.stored.lookup(tree, root.ToProto()); !known || got != root {
		t.Fatal("still ignoring new worker roots after the loss expired")
	}
}

func TestConcurrentImportsOfOneTreeShareTheWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(Grid)
		tree := digest.NewFromBlob([]byte("tree"))
		other := digest.NewFromBlob([]byte("other"))
		root := digest.NewFromBlob([]byte("root"))
		release := make(chan struct{})
		calls := 0
		store := func(ctx context.Context, d digest.Digest) (digest.Digest, error) {
			if d == tree {
				calls++
				select {
				case <-release:
				case <-ctx.Done():
					return digest.Digest{}, ctx.Err()
				}
			}
			return root, nil
		}
		ask := func(ctx context.Context, d digest.Digest) <-chan error {
			done := make(chan error, 1)
			go func() {
				got, err := g.importTree(ctx, d, nil, store)
				if err == nil && got != root {
					t.Errorf("got root %v", got)
				}
				done <- err
			}()
			synctest.Wait()
			return done
		}
		first := ask(t.Context(), tree)
		second := ask(t.Context(), tree)
		ctx, cancel := context.WithCancel(t.Context())
		stopped := ask(ctx, tree)
		cancel()
		if err := <-stopped; err != context.Canceled {
			t.Fatal(err)
		}
		if err := <-ask(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		close(release)
		if a, b := <-first, <-second; a != nil || b != nil || calls != 1 {
			t.Fatalf("imports=%d, errors %v %v", calls, a, b)
		}
		g.letGo()
		if err := <-ask(t.Context(), tree); err != nil || calls != 2 {
			t.Fatalf("after loss imports=%d, err=%v", calls, err)
		}
	})
}

func TestWaitingImportTakesOverAfterFailureCancellationOrEviction(t *testing.T) {
	for _, reason := range []string{"cancel", "evict", "failure"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := new(Grid)
				tree := digest.NewFromBlob([]byte("tree"))
				root := digest.NewFromBlob([]byte("root"))
				owner, cancel := context.WithCancel(t.Context())
				defer cancel()
				finish := make(chan error, 1)
				first := make(chan error, 1)
				go func() {
					_, err := g.importTree(owner, tree, nil, func(ctx context.Context, _ digest.Digest) (digest.Digest, error) {
						select {
						case err := <-finish:
							return digest.NewFromBlob([]byte("old root")), err
						case <-ctx.Done():
							return digest.Digest{}, ctx.Err()
						}
					})
					first <- err
				}()
				synctest.Wait()
				next := make(chan error, 1)
				go func() {
					_, err := g.importTree(t.Context(), tree, nil, func(context.Context, digest.Digest) (digest.Digest, error) {
						return root, nil
					})
					next <- err
				}()
				synctest.Wait()
				want := context.Canceled
				switch reason {
				case "evict":
					want = nil
					g.letGo()
				case "failure":
					want = context.DeadlineExceeded
					finish <- want
				default:
					cancel()
				}
				if err := <-next; err != nil {
					t.Fatal(err)
				}
				if reason == "evict" {
					finish <- nil
				}
				if err := <-first; err != want {
					t.Fatal(err)
				}
				if got, ok := g.stored.lookup(tree, nil); !ok || got != root {
					t.Fatal("late owner displaced the new import")
				}
			})
		})
	}
}
