package exec_test

import (
	"context"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// slow is a grid that says what an action is and answers each thing it
// is asked only once it is let: asked tells that a question has reached
// it, and answer lets it answer.
type slow struct {
	asked, answer chan struct{}
	asks          int
}

func (s *slow) wait() {
	s.asks++
	s.asked <- struct{}{}
	<-s.answer
}

func (s *slow) Prepare(_ context.Context, action exec.Action) (exec.Prepared, error) {
	return byKey(s, action, action.Label), nil
}

func (s *slow) Execute(context.Context, exec.Action) (exec.Result, error) {
	s.wait()
	return exec.Result{Outputs: map[string]exec.Held{"out": {Digest: exec.Digest{Hash: "left before the grid let go"}}}}, nil
}

func (s *slow) Merge(context.Context, []exec.Held) (exec.Held, error) {
	s.wait()
	return exec.Held{Directory: true}, nil
}

func (s *slow) List(context.Context, exec.Held) (map[string]exec.Held, error) {
	s.wait()
	return map[string]exec.Held{}, nil
}

// A run that finds the grid let something go forgets everything, since
// any of it may name what is gone, and starts over. What the grid was
// still being asked then was asked before that was known: its answer is
// given to whoever asked, and is not kept, or the run that starts over
// would be answered with it and handed what is gone again. The control
// is the same question answered with nothing forgotten meanwhile, which
// is kept.
func TestAnAnswerTheGridGaveAcrossAForgetIsNotKept(t *testing.T) {
	directory := exec.Held{Directory: true, Digest: exec.Digest{Hash: "d"}}
	for name, ask := range map[string]func(*exec.Remembering) error{
		"an action": func(r *exec.Remembering) error {
			_, err := r.Execute(context.Background(), exec.Action{Label: "mise install go"})
			return err
		},
		"directories put together": func(r *exec.Remembering) error {
			_, err := r.Merge(context.Background(), []exec.Held{directory})
			return err
		},
		"a directory listed": func(r *exec.Remembering) error {
			_, err := r.List(context.Background(), directory)
			return err
		},
	} {
		for _, forgets := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				grid := &slow{asked: make(chan struct{}), answer: make(chan struct{})}
				kept := &exec.Remembering{Executor: grid}
				answered := make(chan error)
				go func() { answered <- ask(kept) }()
				<-grid.asked
				// The grid is being asked. Another action finds it let
				// something go meanwhile.
				if forgets {
					kept.Forget()
				}
				grid.answer <- struct{}{}
				if err := <-answered; err != nil {
					t.Fatal(err)
				}
				// The run that started over asks again.
				go func() { answered <- ask(kept) }()
				var err error
				select {
				case <-grid.asked:
					grid.answer <- struct{}{}
					err = <-answered
				case err = <-answered:
				}
				if err != nil {
					t.Fatal(err)
				}
				want := 1
				if forgets {
					want = 2
				}
				if grid.asks != want {
					t.Errorf("forgotten meanwhile: %t; the grid was asked %d times, want %d", forgets, grid.asks, want)
				}
			})
		}
	}
}
