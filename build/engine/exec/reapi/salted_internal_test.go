package reapi

import (
	"errors"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
)

// An observed action that carries a salt is refused by name: the weak
// key it would be found by does not hold its salt. The controls are the
// same action with no salt, and a salted action that is not observed,
// whose exact key holds its salt.
func TestAnObservedActionThatCarriesASaltIsRefused(t *testing.T) {
	salted := &repb.Action{Salt: []byte("tenant")}
	if err := unsalted(salted, true); !errors.Is(err, ErrSalted) {
		t.Errorf("an observed action with a salt: %v, want it refused by name", err)
	}
	if err := unsalted(&repb.Action{}, true); err != nil {
		t.Errorf("the control: an observed action with no salt: %v", err)
	}
	if err := unsalted(salted, false); err != nil {
		t.Errorf("the control: a salted action that is not observed: %v", err)
	}
}
