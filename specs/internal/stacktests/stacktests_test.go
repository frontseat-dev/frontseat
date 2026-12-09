package stacktests_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/specs/internal/stacktests"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// A test program that links testrequired can ask for the stack, by its
// own test or by the test support it calls, and no other can: a package
// that links it in what it is itself, with no test, has no test program
// and is none; nor is the package listed as its tests see it, which is
// no program.
func TestATestProgramThatLinksWhatAsksForTheStackIsFound(t *testing.T) {
	line := func(fields ...string) string { return strings.Join(fields, "\t") }
	listed := strings.Join([]string{
		line("example.com/asks", "/r/asks", "fmt"),
		line("example.com/asks.test", "/r/asks", "fmt "+stacktests.Required+" testing"),
		line("example.com/asks [example.com/asks.test]", "/r/asks", "fmt "+stacktests.Required),
		line("example.com/through.test", "/r/through", "example.com/helper "+stacktests.Required),
		line("example.com/plain.test", "/r/plain", "fmt testing "+stacktests.Required+"/not"),
		line("example.com/untested", "/r/untested", stacktests.Required),
		"",
	}, "\n")
	if got, want := stacktests.Linking(listed), []string{"/r/asks", "/r/through"}; !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}

// Of this repository: a package whose test asks for the stack itself
// (the grid's runner), one whose tests ask through the test support
// alone (the build daemon's, through the grid's client for tests), and
// the control, one whose tests ask nothing of it, which is left out;
// and a pattern that names no such package is refused, never run as
// nothing.
func TestThePackagesOfThisRepositoryThatCanAskForTheStackAreFound(t *testing.T) {
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	got, err := stacktests.Of(root, os.Environ(), []string{"./grid/...", "./build/daemon/...", "./sdk/go/..."})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"./grid/runner", "./build/daemon/build"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not among %q", want, got)
		}
	}
	for _, each := range got {
		if strings.HasPrefix(each, "./sdk/go") || each == "./build/daemon/settings" {
			t.Errorf("%s is among them, and its tests ask for no stack", each)
		}
	}
	if got, err := stacktests.Of(root, os.Environ(), []string{"./sdk/go/..."}); err == nil {
		t.Errorf("the Go SDK's packages, whose tests ask for no stack, were found to: %q", got)
	}
}
