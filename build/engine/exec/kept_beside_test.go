package exec_test

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// What the daemon keeps of the grid beside its actions, such as where
// the grid holds a tool, is kept as an action's answer is, and let go of
// with it: whenever everything is (Forget), and where something was let
// go of between the asking and the answer (Since), the answer is its
// asker's alone. The control is the same answer kept with nothing let go.
func TestWhatIsKeptBesideTheActionsIsLetGoOfWithThem(t *testing.T) {
	for name, c := range map[string]struct {
		forget func(r *exec.Remembering, since uint64) uint64
		kept   bool
	}{
		"the control: nothing let go": {forget: func(_ *exec.Remembering, since uint64) uint64 { return since }, kept: true},
		"let go of before it was answered": {forget: func(r *exec.Remembering, since uint64) uint64 {
			r.Forget()
			return since
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := &exec.Remembering{}
			since := c.forget(r, r.Since())
			r.Keep("tool", "tree", since)
			if got, there := r.Recall(t.Context(), "tool"); there != c.kept || (there && got != "tree") {
				t.Errorf("recalled %v, %t; want it kept: %t", got, there, c.kept)
			}
		})
	}
	r := &exec.Remembering{}
	r.Keep("tool", "tree", r.Since())
	r.Forget()
	if got, there := r.Recall(t.Context(), "tool"); there {
		t.Errorf("once everything was let go, recalled %v; want nothing", got)
	}
}
