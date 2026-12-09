package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// specs is a repository of one package of specs, in git, and a gate over
// it whose go, test program and stack are the test's own: the program
// "built" is what program holds, each spec passes but those in failing,
// and the stack is what stack says each time it is asked.
type specs struct {
	t        *testing.T
	root     string
	records  string
	program  string
	failing  map[string]bool
	stack    []string
	asked    int
	ran      []string
	lastSaid string
}

const specsSource = `package pkg_test

import "testing"

func TestOne(t *testing.T) {}
func TestTwo(t *testing.T) {}
func TestWhole(t *testing.T) { ownCheckout() }

func ownCheckout() {}
`

func newSpecs(t *testing.T) *specs {
	t.Helper()
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{
		"README.md":            "a repository\n",
		"mise.lock":            "pins\n",
		"pkg/specs_test.go":    specsSource,
		"pkg/testdata/fixture": "data\n",
	})
	git := exec.Command("git", "init", "-q")
	git.Dir, git.Env = root, environment(os.Environ(), unsaid)
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	records := filepath.Join(t.TempDir(), "records")
	return &specs{t: t, root: root, records: records, program: "the program", failing: map[string]bool{}, stack: []string{"stack"}}
}

func (s *specs) means() means {
	return means{
		records: func() (string, error) { return s.records, nil },
		stackIs: func(context.Context) (string, error) {
			at := min(s.asked, len(s.stack)-1)
			s.asked++
			return s.stack[at], nil
		},
		runIn: s.runIn,
	}
}

// runIn is go and the test program, as the gate runs them.
func (s *specs) runIn(dir string, _ []string, out io.Writer, program string, arguments ...string) int {
	switch {
	case program == "go" && arguments[0] == "test":
		if err := os.WriteFile(arguments[3], []byte(s.program), 0o755); err != nil {
			s.t.Error(err)
			return 1
		}
	case slices.Equal(arguments, []string{"-test.list", "."}):
		fmt.Fprintln(out, "TestOne\nTestTwo\nTestWhole\nBenchmarkNone")
	case program == "go" && arguments[0] == "tool":
		code := 0
		for _, each := range arguments {
			run, ok := strings.CutPrefix(each, "-test.run=")
			if !ok {
				continue
			}
			for _, name := range regexp.MustCompile(`Test\w+`).FindAllString(run, -1) {
				s.ran = append(s.ran, name)
				action := "pass"
				if s.failing[name] {
					action, code = "fail", 1
				}
				for _, said := range []event{{Action: "run", Test: name, Output: "=== RUN   " + name + "\n"}, {Action: "run", Test: name + "/sub"}, {Action: "pass", Test: name + "/sub"}, {Action: action, Test: name, Output: "--- " + strings.ToUpper(action) + ": " + name + "\n"}} {
					line, _ := json.Marshal(said)
					fmt.Fprintf(out, "%s\n", line)
				}
			}
		}
		return code
	default:
		s.t.Errorf("the gate ran %s %q", program, arguments)
		return 1
	}
	return 0
}

// round runs the gate chosen once and returns which specs it ran.
func (s *specs) round() []string {
	s.t.Helper()
	s.ran, s.asked = nil, 0
	_, s.lastSaid = quietly(s.t, func() int {
		return s.means().chosen(s.root, []string{"./pkg"}, []string{"-count=1", "-race", "-v"}, nil)
	})
	return slices.Sorted(slices.Values(s.ran))
}

func (s *specs) wants(ran []string, want ...string) {
	s.t.Helper()
	if !slices.Equal(ran, want) {
		s.t.Errorf("ran %q, want %q:\n%s", ran, want, s.lastSaid)
	}
}

// A spec that passed is not run again with the same key, and the gate
// says how many it ran; one whose key changed is run again: by its
// program, by what every spec reads of the repository, and, for the
// spec that copies the repository whole alone, by any file of it.
func TestASpecThatPassedIsNotRunAgainWithTheSameKeyAndIsWhereItsKeyChanged(t *testing.T) {
	s := newSpecs(t)
	all := []string{"TestOne", "TestTwo", "TestWhole"}
	s.wants(s.round(), all...)
	if !strings.Contains(s.lastSaid, "./pkg ran 3 of 3 specs; 0 passed before with the same key") {
		t.Errorf("the first round did not say what it ran:\n%s", s.lastSaid)
	}
	s.wants(s.round())
	if !strings.Contains(s.lastSaid, "./pkg ran 0 of 3 specs; 3 passed before with the same key") {
		t.Errorf("the second round did not say what it did not run:\n%s", s.lastSaid)
	}
	testfiles.Write(t, filepath.Join(s.root, "README.md"), "a repository, changed\n")
	s.wants(s.round(), "TestWhole")
	testfiles.Write(t, filepath.Join(s.root, "pkg/testdata/fixture"), "other data\n")
	s.wants(s.round(), all...)
	testfiles.Write(t, filepath.Join(s.root, "mise.lock"), "other pins\n")
	s.wants(s.round(), all...)
	s.program = "another program"
	s.wants(s.round(), all...)
	s.wants(s.round())
}

// A spec that failed is never recorded: it runs again, and only it. The
// control is the spec beside it, which passed and does not.
func TestASpecThatFailedIsNeverRecorded(t *testing.T) {
	s := newSpecs(t)
	s.failing["TestTwo"] = true
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round(), "TestTwo")
	s.failing = map[string]bool{}
	s.wants(s.round(), "TestTwo")
	s.wants(s.round())
}

// Where the stack changed while the specs ran, nothing is recorded,
// though every spec passed. The control: the same stack before and
// after records every pass.
func TestNothingIsRecordedWhereTheStackChangedWhileTheSpecsRan(t *testing.T) {
	s := newSpecs(t)
	s.stack = []string{"stack", "another stack"}
	s.round()
	if !strings.Contains(s.lastSaid, "the stack changed while the specs ran") {
		t.Errorf("the gate did not say the stack changed:\n%s", s.lastSaid)
	}
	s.stack = []string{"stack"}
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round())
}

// Records the gate cannot hold as its own (a directory others may read)
// are not read: every spec runs, and none is recorded there. The
// control is the first test, whose records are the user's alone.
func TestRecordsOthersMayReadAreNeitherReadNorWritten(t *testing.T) {
	s := newSpecs(t)
	s.round()
	if err := os.Chmod(s.records, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(s.records)
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	if !strings.Contains(s.lastSaid, "every spec runs and none is recorded") {
		t.Errorf("the gate did not say why every spec ran:\n%s", s.lastSaid)
	}
	if again, _ := os.ReadDir(s.records); len(again) != len(entries) {
		t.Errorf("the gate recorded in a directory others may read: %d records, then %d", len(entries), len(again))
	}
}

// What go test is told is split as go test splits it: the race detector
// builds the program, the rest the program is told, and what would
// choose the specs is the gate's own.
func TestWhatGoTestIsToldIsSplitBetweenTheBuildAndTheProgram(t *testing.T) {
	build, told, err := split([]string{"-count=1", "-race", "-v", "-timeout", "45m", "-parallel=12"})
	if err != nil || !slices.Equal(build, []string{"-race"}) || !slices.Equal(told, []string{"-test.count=1", "-test.timeout=45m", "-test.parallel=12"}) {
		t.Errorf("split into %q and %q (%v)", build, told, err)
	}
	for _, refused := range [][]string{{"-run", "X"}, {"-json"}, {"-coverprofile=x"}, {"./pkg"}, {"-timeout"}} {
		if _, _, err := split(refused); err == nil {
			t.Errorf("%q was taken", refused)
		}
	}
}
