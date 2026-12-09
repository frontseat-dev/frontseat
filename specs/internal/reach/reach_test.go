package reach_test

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/specs/internal/reach"
)

const fixture = `package build_test

import "testing"

var shared = func() string { return helper() }

func TestReadsTheTreeThroughAMethod(t *testing.T) { spec(t).workspace() }
func TestReadsTheTreeThroughAVariable(t *testing.T) { _ = shared }
func TestReadsNothing(t *testing.T) { spec(t).goWorkspace() }
func Testlower(t *testing.T) { spec(t).workspace() }
func TestTakesNoT(b *testing.B) {}

type scenario struct{}

func spec(t *testing.T) *scenario { return &scenario{} }
func (spec *scenario) workspace() { spec.ownCheckout() }
func (spec *scenario) goWorkspace() {}
func (spec *scenario) ownCheckout() { root, _ := testmodule.Root(); _ = root }
func helper() string { var s scenario; s.workspace(); return "" }
`

// What a test reaches is read through methods, closures and variables,
// and a test is found as go test finds one. The control: a test that
// reaches nothing of it is not said to.
func TestWhatATestReachesIsReadThroughWhatItCalls(t *testing.T) {
	read, err := reach.Source(map[string]string{"a_test.go": fixture})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"TestReadsNothing", "TestReadsTheTreeThroughAMethod", "TestReadsTheTreeThroughAVariable"}; !slices.Equal(read.Tests, want) {
		t.Errorf("found the tests %q, want %q", read.Tests, want)
	}
	for test, reaches := range map[string]bool{"TestReadsTheTreeThroughAMethod": true, "TestReadsTheTreeThroughAVariable": true, "TestReadsNothing": false} {
		if got := read.Reaches(test, reach.WholeTree); got != reaches {
			t.Errorf("%s reaches %s: %v, want %v", test, reach.WholeTree, got, reaches)
		}
	}
	if got := read.Naming("testmodule.Root"); !slices.Equal(got, []string{reach.WholeTree}) {
		t.Errorf("testmodule.Root is named by %q", got)
	}
}
