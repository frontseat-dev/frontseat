package stage

import (
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A program runs where no root is fixed: one whose arguments name the
// grid's root is refused, naming it, and none is held to it. The control
// is the program naming none, which is prepared.
func TestAProgramThatNamesTheGridsRootIsRefused(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	prepared := func(argument string) error {
		action := greetTest("")
		action.Declared.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
		action.Declared.Command.Arguments = append(action.Declared.Command.Arguments, argument)
		_, err := Program(t.Context(), snapshot, action, &tools.Provisioner{Executor: installed().Executor, Platform: installed().Platform, Root: fixedRoot}, nil, nil, nil)
		return err
	}
	if err := prepared("--data=" + fixedRoot + "/data"); err == nil || !strings.Contains(err.Error(), fixedRoot) {
		t.Errorf("a program naming the grid's root: %v, want it refused naming it", err)
	}
	if err := prepared("-v"); err != nil {
		t.Errorf("the control: a program naming no root: %v", err)
	}
}
