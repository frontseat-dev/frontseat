// Package stacktests says which packages hold tests that can ask for the
// local stack: those whose test program links package testrequired,
// through which alone a test says it needs the stack (testrequired.Stack,
// of the test's own or of the test support it calls). A test program
// that does not link it runs the same tests with a stack and with none,
// so the gate that runs with none has run it whole, and the gate that
// runs against the stack leaves it out (gate test -needs-stack).
//
// It is read from what the go command says each test program is made
// of, never from the source: a helper of the test support that asks for
// the stack is linked into every test program that can call it.
package stacktests

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Required is the package through which a test asks for the stack.
const Required = "github.com/frontseat-dev/frontseat/testsupport/testrequired"

// asked is what the go command is asked of each package and of each
// test program: its import path, its directory, and every package it is
// made of.
const asked = `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{join .Deps " "}}`

// Of returns, of the packages the patterns name from the root as go test
// takes them, each whose tests can ask for the stack, as go test takes
// it ("./dir"), in order. The go command is asked in the environment
// given, which is the one the tests are then built in: what it lists
// under other flags (GOFLAGS) is not what go test runs. That none can
// is a mistake that says so: go test given no package tests the
// directory it is run in.
func Of(root string, environment, patterns []string) ([]string, error) {
	list := exec.Command("go", append([]string{"list", "-test", "-f", asked}, patterns...)...)
	list.Dir, list.Env = root, environment
	printed, err := list.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("go list -test: %w: %s", err, exit.Stderr)
		}
		return nil, fmt.Errorf("go list -test: %w", err)
	}
	dirs := Linking(string(printed))
	if len(dirs) == 0 {
		return nil, errors.New("no package named holds a test that can ask for the local stack (its test program links none of testsupport/testrequired)")
	}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return nil, err
		}
		out = append(out, "./"+filepath.ToSlash(rel))
	}
	return out, nil
}

// Linking returns the directory of each test program, of what the go
// command listed, that links Required, sorted. A test program is listed
// as its package's path and ".test"; a package of no test has none.
func Linking(listed string) []string {
	var dirs []string
	for _, line := range strings.Split(listed, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || !strings.HasSuffix(fields[0], ".test") {
			continue
		}
		if slices.Contains(strings.Fields(fields[2]), Required) {
			dirs = append(dirs, fields[1])
		}
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}
