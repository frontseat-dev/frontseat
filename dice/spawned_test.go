package dice

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"testing/synctest"
)

type exitingParent bool

func (exitingParent) Equal(a, b int) bool { return a == b }
func (nested exitingParent) Compute(c *Computations[*blockingInput]) (int, error) {
	exit := func(scope *Computations[*blockingInput]) (int, error) {
		Spawned(scope, func(child *Computations[*blockingInput]) (int, error) {
			<-child.Done()
			child.Input.started <- 1
			<-child.Input.release
			return 1, nil
		})
		runtime.Goexit()
		return 0, nil
	}
	if !nested {
		return exit(c)
	}
	original := c.reads.worker.revision
	_, err := Spawned(c, exit)()
	if c.reads.worker.revision != original {
		return 0, errors.New("lost parent worker")
	}
	if !errors.Is(err, context.Canceled) {
		return 0, errors.New("silent exit reported success")
	}
	return Compute(c, blockingKey(42))
}

func TestSpawnedDrainsChildrenOnWorkerExit(t *testing.T) {
	for _, nested := range []exitingParent{false, true} {
		withBlockedParent(t, func(t *testing.T, tx *Transaction[*blockingInput], in *blockingInput) {
			result := make(chan error, 1)
			go func() {
				v, err := ComputeContext(t.Context(), tx, nested)
				if nested && v != 42 {
					t.Errorf("parent computed %d after child exit", v)
				}
				result <- err
			}()
			synctest.Wait()
			if len(result) != 0 || len(in.started) != 1 {
				t.Errorf("nested %t: worker exited before cleanup", nested)
			}
			close(in.release)
			if err := <-result; (bool(nested) && err != nil) || (!bool(nested) && !errors.Is(err, context.Canceled)) {
				t.Errorf("nested %t: %v", nested, err)
			}
		})
	}
}

type dropChild struct{}

func (dropChild) Equal(a, b int) bool { return a == b }
func (dropChild) Compute(c *Computations[*blockingInput]) (int, error) {
	Spawned(c, func(child *Computations[*blockingInput]) (int, error) {
		return Compute(child, blockingKey(1))
	})
	<-c.Input.started
	return 42, nil
}

func withBlockedParent(t *testing.T, test func(*testing.T, *Transaction[*blockingInput], *blockingInput)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		defer tx.Close()
		test(t, tx, in)
	})
}

func TestDroppedChildCancelsDependency(t *testing.T) {
	for _, mode := range []string{"batch", "parallel", "request"} {
		t.Run(mode, func(t *testing.T) {
			withBlockedParent(t, func(t *testing.T, tx *Transaction[*blockingInput], in *blockingInput) {
				done := make(chan error, 1)
				go func() {
					var v int
					var err error
					if mode == "request" {
						v, err = ComputeContext(t.Context(), tx, dropChild{})
					} else if mode == "parallel" {
						values, e := ComputeMany(tx, []dropChild{{}, {}}, 2)
						err = e
						if err == nil {
							v = values[0]
						}
					} else {
						v, err = Compute(tx, dropChild{})
					}
					if err == nil && v != 42 {
						t.Errorf("got %d", v)
					}
					done <- err
				}()
				synctest.Wait()
				if len(done) == 0 {
					t.Error("abandoned child still waiting for dependency")
				}
				close(in.release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if got, err := Compute(tx, blockingKey(1)); got != 1 || err != nil || in.calls.Load() != 2 {
					t.Fatal("abandoned read was published", got, err, in.calls.Load())
				}
			})
		})
	}
}

type errorChild struct{}

func (errorChild) Equal(a, b int) bool { return a == b }
func (errorChild) Compute(c *Computations[*inputs]) (int, error) {
	failed := make(chan struct{})
	Spawned(c, func(child *Computations[*inputs]) (int, error) {
		defer close(failed)
		return Compute(child, injectedNumber{index: 7})
	})
	<-failed
	return 42, nil
}

func TestAbandonedChildFailureStaysLocal(t *testing.T) {
	for _, limit := range []int{1, 2} {
		tx := inject(t, NewEngine[*inputs]())
		got, err := ComputeMany(tx, []errorChild{{}, {}}, limit)
		if err != nil || got[0] != 42 || got[1] != 42 {
			t.Fatalf("workers %d: %v %v", limit, got, err)
		}
	}
}

type twiceAwaited struct{}

func (twiceAwaited) Equal(a, b int) bool { return a == b }
func (twiceAwaited) Compute(c *Computations[*inputs]) (int, error) {
	await := Spawned(c, func(child *Computations[*inputs]) (int, error) { return Compute(child, layer{}) })
	reader := make(chan int, 1)
	go func() { v, _ := await(); reader <- v }()
	v, err := await()
	return v + <-reader, err
}

func TestSpawnedWaitersShareOneDependency(t *testing.T) {
	e := NewEngine[*inputs]()
	for _, v := range []int{1, 2} {
		tx := inject(t, e, v)
		expectValue(t, tx, twiceAwaited{}, v*2)
		if n := tx.graph.node(query[*inputs, int, twiceAwaited]{twiceAwaited{}}); len(n.deps) != 1 {
			t.Fatalf("%d reads", len(n.deps))
		}
	}
}

type resumeParent struct{}

func (resumeParent) Equal(a, b int) bool { return a == b }
func (resumeParent) Compute(c *Computations[*blockingInput]) (int, error) {
	await := Spawned(c, func(child *Computations[*blockingInput]) (int, error) {
		select {
		case <-child.Done():
		case <-child.Input.release:
		}
		return 17, nil
	})
	v, err := Compute(c, blockingKey(9))
	if _, dropped := await(); dropped == nil {
		return 0, errors.New("abandoned result was accepted")
	}
	return v, err
}

func TestResumingParentDropsUnawaitedChild(t *testing.T) {
	withBlockedParent(t, func(t *testing.T, tx *Transaction[*blockingInput], in *blockingInput) {
		done := make(chan error, 1)
		go func() {
			v, err := Compute(tx, resumeParent{})
			if v != 9 {
				t.Errorf("parent result %d", v)
			}
			done <- err
		}()
		synctest.Wait()
		if len(in.started) != 1 {
			t.Error("parent waiting on abandoned child")
		}
		close(in.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

type retryExitedRead struct{}

func (retryExitedRead) Equal(a, b int) bool { return a == b }
func (retryExitedRead) Compute(c *Computations[*blockingInput]) (int, error) {
	_, err := Spawned(c, func(child *Computations[*blockingInput]) (int, error) {
		return Compute(child, silentExit{})
	})()
	if !errors.Is(err, context.Canceled) {
		return 0, errors.New("missing cancellation after worker exit")
	}
	return Compute(c, silentExit{})
}

func TestSpawnedRetryAfterSilentExit(t *testing.T) {
	tx, in := blockingTransaction(t)
	defer tx.Close()
	close(in.release)
	if got, err := Compute(tx, retryExitedRead{}); err != nil || got != 42 || in.calls.Load() != 2 {
		t.Fatalf("serial retry returned %d, %v after %d computations", got, err, in.calls.Load())
	}
}
