package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// specs is a repository of one package of specs, in git, and a gate over
// it whose go, test program and stack are the test's own: the program
// "built" is what program holds, each spec passes each time it is run
// but at the repetition failing names (from 1), the program exits as exit
// says where it is not zero and ends as ending says (as a program does
// where it is empty, "panic", "cleanup" or "signal"), doing what during
// does before it ends, the stack is what stack says each time it
// is asked, and the gate is given flags and the environment told; given
// is the names of what the program was last given.
type specs struct {
	t        *testing.T
	root     string
	records  string
	program  string
	failing  map[string]int
	exit     int
	ending   string
	during   func()
	flags    []string
	told     []string
	given    []string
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
	return &specs{t: t, root: root, records: records, program: "the program", failing: map[string]int{}, flags: []string{"-count=1", "-race", "-v"}, told: []string{"FRONTSEAT_TEST_STACK=required", "LANG=C"}, stack: []string{"stack"}}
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
func (s *specs) runIn(dir string, environment []string, out io.Writer, program string, arguments ...string) int {
	switch {
	case program == "go" && arguments[0] == "test":
		if err := os.WriteFile(arguments[3], []byte(s.program), 0o755); err != nil {
			s.t.Error(err)
			return 1
		}
	case slices.Equal(arguments, []string{"-test.list", "."}):
		fmt.Fprintln(out, "TestOne\nTestTwo\nTestWhole\nBenchmarkNone")
	case slices.Contains(arguments, "-test.v=test2json") && filepath.Base(program) == "specs.test":
		return s.specsRun(environment, out, arguments)
	default:
		s.t.Errorf("the gate ran %s %q", program, arguments)
		return 1
	}
	return 0
}

// specsRun is the test program run as the gate runs it: it says what it
// does as a test program told -test.v=test2json does, framing each line
// of the testing package's own with ^V, and exits as one does.
func (s *specs) specsRun(environment []string, out io.Writer, arguments []string) int {
	s.given = nil
	for _, each := range environment {
		name, _, _ := strings.Cut(each, "=")
		s.given = append(s.given, name)
	}
	code, count := 0, 1
	var names []string
	for _, each := range arguments {
		if run, ok := strings.CutPrefix(each, "-test.run="); ok {
			names = regexp.MustCompile(`Test\w+`).FindAllString(run, -1)
		}
		if repeated, ok := strings.CutPrefix(each, "-test.count="); ok {
			fmt.Sscan(repeated, &count)
		}
	}
	s.ran = append(s.ran, names...)
	frame := func(line string) { fmt.Fprintf(out, "\x16%s\n", line) }
	for repetition := 1; repetition <= count; repetition++ {
		for _, name := range names {
			result := "PASS"
			if s.failing[name] == repetition {
				result, code = "FAIL", 1
			}
			frame("=== RUN   " + name)
			frame("=== RUN   " + name + "/sub")
			fmt.Fprintln(out, "--- FAIL: "+name+" (0.00s)") // what a spec prints, no frame
			frame("--- PASS: " + name + "/sub (0.00s)")
			frame("--- " + result + ": " + name + " (0.00s)")
			frame("=== NAME  ")
		}
	}
	if s.during != nil {
		s.during()
	}
	if s.ending == "panic" {
		fmt.Fprintln(out, "panic: test timed out after 1s")
		return 2
	}
	if code == 0 {
		frame("PASS")
	} else {
		frame("FAIL")
	}
	switch s.ending {
	case "cleanup":
		fmt.Fprintln(out, "cleanup failed")
		code = 1
	case "signal":
		code = 128 + 9
	}
	if s.exit != 0 {
		code = s.exit
	}
	return code
}

// round runs the gate chosen once and returns which specs it ran.
func (s *specs) round() []string {
	s.t.Helper()
	s.ran, s.asked = nil, 0
	_, s.lastSaid = quietly(s.t, func() int {
		return s.means().chosen(s.root, []string{"./pkg"}, s.flags, s.told)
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
	s.failing["TestTwo"] = 1
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round(), "TestTwo")
	s.failing = map[string]int{}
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
// choose the specs, and how long each may run, is the gate's own.
func TestWhatGoTestIsToldIsSplitBetweenTheBuildAndTheProgram(t *testing.T) {
	build, told, limit, err := split([]string{"-count=1", "-race", "-v", "-timeout", "45m", "-parallel=12"})
	if err != nil || !slices.Equal(build, []string{"-race"}) || !slices.Equal(told, []string{"-test.count=1", "-test.parallel=12"}) || limit != 45*time.Minute {
		t.Errorf("split into %q, %q and a limit of %s (%v)", build, told, limit, err)
	}
	for _, refused := range [][]string{{"-run", "X"}, {"-json"}, {"-coverprofile=x"}, {"./pkg"}, {"-timeout"}, {"-timeout=forever"}} {
		if _, _, _, err := split(refused); err == nil {
			t.Errorf("%q was taken", refused)
		}
	}
}

// A spec run several times is recorded only where every time passed: one
// that passed and then failed runs again. The control is the spec
// beside it, which passed each time and does not.
func TestASpecIsRecordedOnlyWhereEveryRepetitionPassed(t *testing.T) {
	s := newSpecs(t)
	s.flags = []string{"-count=2", "-race", "-v"}
	s.failing["TestTwo"] = 2
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round(), "TestTwo")
}

// A program that ended otherwise than it does when its specs pass, though
// no spec said it failed (what runs after them failed, or it was
// killed), has nothing recorded. The control: the same run, the program
// ending as it does when they pass, records every one.
func TestNothingIsRecordedWhereTheProgramFailedThoughNoSpecDid(t *testing.T) {
	s := newSpecs(t)
	s.exit = 1
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.exit = 0
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round())
}

// The specs are given only what the gate allows of its environment, and
// the key holds all of it: a variable that changes what a spec's daemon
// does (OTEL_SDK_DISABLED) is not given, and one given that changed runs
// every spec again. What the specs were given is said by name alone,
// never by value.
func TestASpecIsGivenOnlyWhatItsKeyHoldsOfTheEnvironment(t *testing.T) {
	s := newSpecs(t)
	s.told = append(s.told, "OTEL_SDK_DISABLED=true")
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	if slices.Contains(s.given, "OTEL_SDK_DISABLED") || !slices.Contains(s.given, "FRONTSEAT_TEST_STACK") || !slices.Contains(s.given, "LANG") {
		t.Errorf("the specs were given %q", s.given)
	}
	s.told = []string{"FRONTSEAT_TEST_STACK=required", "LANG=C"}
	s.wants(s.round())
	s.told = []string{"FRONTSEAT_TEST_STACK=required", "LANG=en_US.UTF-8"}
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
}

// Where one spec failed as a spec fails, the others' passes are
// recorded (TestASpecThatFailedIsNeverRecorded); where the program then
// ended otherwise than its specs said, by a panic or a timeout, which
// leave no summary, by what ran after them failing, or by a signal after
// its summary, nothing is.
func TestNothingIsRecordedWhereTheProgramEndedOtherwiseThanItsSpecsSaid(t *testing.T) {
	for _, ending := range []string{"panic", "cleanup", "signal"} {
		t.Run(ending, func(t *testing.T) {
			s := newSpecs(t)
			s.failing["TestTwo"], s.ending = 1, ending
			s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
			s.failing, s.ending = map[string]int{}, ""
			s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
			s.wants(s.round())
		})
	}
}

// The stack is known by its container, made anew or started again, and
// not by its image alone, which a stack made anew may share.
func TestTheStackIsKnownByItsContainerAndWhenItWasMadeAndStarted(t *testing.T) {
	for _, field := range []string{"{{.Id}}", "{{.Created}}", "{{.State.StartedAt}}", "{{.Image}}"} {
		if !strings.Contains(stackFormat, field) {
			t.Errorf("the stack is known by %q, which leaves out %s", stackFormat, field)
		}
	}
}

// A tool the specs run by its name is keyed by what it holds where the
// PATH they are given finds it: a git rewritten in place runs every spec
// again. The control: another file beside it changes nothing.
func TestAToolTheSpecsRunIsKeyedByWhatItHolds(t *testing.T) {
	s := newSpecs(t)
	tools := t.TempDir()
	testfiles.Write(t, filepath.Join(tools, "git"), "one git")
	testfiles.Write(t, filepath.Join(tools, "notes"), "one")
	if err := os.Chmod(filepath.Join(tools, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.told = append(s.told, "PATH="+tools)
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	testfiles.Write(t, filepath.Join(tools, "notes"), "two")
	s.wants(s.round())
	testfiles.Write(t, filepath.Join(tools, "git"), "another git")
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
}

// The container runtime's TLS is given and keyed, its certificates by
// what they hold.
func TestTheContainerRuntimesTLSIsGivenAndKeyed(t *testing.T) {
	s := newSpecs(t)
	// Where no directory along it is a link (macOS links /var).
	certs, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testfiles.Write(t, filepath.Join(certs, "ca.pem"), "one")
	s.told = append(s.told, "DOCKER_TLS_VERIFY=1", "DOCKER_TLS=1", "DOCKER_CERT_PATH="+certs)
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	for _, name := range []string{"DOCKER_TLS_VERIFY", "DOCKER_TLS", "DOCKER_CERT_PATH"} {
		if !slices.Contains(s.given, name) {
			t.Errorf("the specs were not given %s", name)
		}
	}
	s.wants(s.round())
	testfiles.Write(t, filepath.Join(certs, "ca.pem"), "two")
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
}

// A program ended by a signal is said to have been, apart from any exit
// status a program gives (128 and the signal, as a shell says it). The
// control: a program that exits 1 is said to.
func TestAProgramEndedByASignalIsSaidToHaveBeen(t *testing.T) {
	code, printed := quietly(t, func() int { return runIn(t.TempDir(), nil, io.Discard, "/bin/sh", "-c", "kill -9 $$") })
	if code != 128+9 {
		t.Errorf("a program killed was said to exit %d:\n%s", code, printed)
	}
	if code, _ := quietly(t, func() int { return runIn(t.TempDir(), nil, io.Discard, "/bin/sh", "-c", "exit 1") }); code != 1 {
		t.Errorf("a program that exits 1 was said to exit %d", code)
	}
}

// What the specs read that changed while they ran has none of them
// recorded. The control: the same run with nothing changed records each.
func TestNothingIsRecordedWhereWhatTheSpecsReadChangedWhileTheyRan(t *testing.T) {
	s := newSpecs(t)
	s.during = func() { testfiles.Write(t, filepath.Join(s.root, "mise.lock"), "pins, changed\n") }
	s.round()
	if entries, _ := os.ReadDir(s.records); len(entries) != 0 {
		t.Errorf("%d passes were recorded of specs whose inputs changed as they ran", len(entries))
	}
	s.during = nil
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	if entries, _ := os.ReadDir(s.records); len(entries) != 3 {
		t.Errorf("the control recorded %d passes, want 3", len(entries))
	}
}

// A gate told to run each spec no times is refused, and runs and records
// nothing; a spec that passed no times is never recorded, whatever it
// was told. The control: -count=1 runs and records each.
func TestASpecRunNoTimesIsNeverRecorded(t *testing.T) {
	s := newSpecs(t)
	for _, none := range [][]string{{"-count=0", "-race"}, {"-count", "0"}, {"-count=1", "-cpu="}} {
		s.flags = none
		if ran := s.round(); len(ran) != 0 || !strings.Contains(s.lastSaid, "no times") {
			t.Errorf("%q ran %q:\n%s", none, ran, s.lastSaid)
		}
	}
	if entries, _ := os.ReadDir(s.records); len(entries) != 0 {
		t.Errorf("%d passes were recorded of specs run no times", len(entries))
	}
	result := &passes{passed: map[string]int{}, otherwise: map[string]bool{}, summary: "PASS"}
	if result.passedWhole("TestOne", 0, 0) {
		t.Error("a spec that passed no times, asked to run no times, was taken to have passed")
	}
	s.flags = []string{"-count=1", "-race"}
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
}

// layoutOfModules is a directory of wasm modules laid out as the gate
// prepares them, the SDK's example evaluating holding what is given.
func layoutOfModules(t *testing.T, example string) string {
	t.Helper()
	dir := t.TempDir()
	testfiles.Write(t, filepath.Join(dir, "plugins/go", testmodule.Released, "go.wasm"), "go")
	testfiles.Write(t, filepath.Join(dir, "sdk/plugin", testmodule.Released, "examples/evaluating.wasm"), example)
	return dir
}

// Where what the specs read holds a link, anywhere beneath the modules'
// directory or the repository's fixtures, a link to a file or to a
// directory, at the end of a chain or within it, no spec is chosen: every
// one runs, none is recorded, and the gate says why, since a link is read
// one way by a root (the modules, os.Root) and another by a plain read
// (the fixtures). The gate prepares its modules with no link in them.
// The control: the same trees with no link run nothing the second time.
func TestWhatTheSpecsReadThroughALinkRunsEverySpecAndRecordsNone(t *testing.T) {
	for name, linked := range map[string]func(t *testing.T, s *specs, modules string){
		"a fixture linked to a file": func(t *testing.T, s *specs, _ string) {
			outside := filepath.Join(t.TempDir(), "fixture")
			testfiles.Write(t, outside, "data")
			symlink(t, outside, filepath.Join(s.root, "plugins/x/testdata/valid/linked"))
		},
		"a fixture linked to a directory": func(t *testing.T, s *specs, _ string) {
			outside := t.TempDir()
			testfiles.Write(t, filepath.Join(outside, "file"), "data")
			symlink(t, outside, filepath.Join(s.root, "plugins/x/testdata/valid/sub"))
		},
		"a module through a link within a chain": func(t *testing.T, s *specs, modules string) {
			examples := filepath.Join(modules, "sdk/plugin", testmodule.Released, "examples")
			testfiles.Write(t, filepath.Join(examples, "payload.wasm"), "payload")
			if err := os.Remove(filepath.Join(examples, "evaluating.wasm")); err != nil {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(examples, "payload.wasm"), filepath.Join(examples, "current"))
			symlink(t, "current", filepath.Join(examples, "evaluating.wasm"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSpecs(t)
			modules := layoutOfModules(t, "one")
			testfiles.Write(t, filepath.Join(s.root, "plugins/x/testdata/valid/file"), "data")
			s.told = append(s.told, testmodule.Artifacts+"="+modules)
			s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
			s.wants(s.round())
			linked(t, s, modules)
			for range 2 {
				s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
				if !strings.Contains(s.lastSaid, "a link is among what the specs read") {
					t.Errorf("the gate did not say why every spec ran:\n%s", s.lastSaid)
				}
			}
		})
	}
}

// The modules' directory given as a link is read where it leads, as the
// tests open it, and keyed by what it holds there: pointed at another
// that differs in one example, every spec runs again. The control: the
// same again runs nothing.
func TestModulesGivenThroughALinkAreKeyedByWhatTheyHold(t *testing.T) {
	s := newSpecs(t)
	link := filepath.Join(t.TempDir(), "modules")
	symlink(t, layoutOfModules(t, "one"), link)
	s.told = append(s.told, testmodule.Artifacts+"="+link)
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round())
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, layoutOfModules(t, "two"), link)
	s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
	s.wants(s.round())
}

func symlink(t *testing.T, to, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

// A link partway along a path the specs read is a link among what they
// read, as one at its end is: a directory of the repository's that leads
// elsewhere, and one along the container runtime's certificates. The
// control: the same trees with no link run nothing the second time.
func TestALinkPartwayAlongWhatTheSpecsReadRunsEverySpecAndRecordsNone(t *testing.T) {
	for name, partway := range map[string]func(t *testing.T, s *specs, linked bool){
		"a directory of the repository": func(t *testing.T, s *specs, linked bool) {
			at := filepath.Join(s.root, "plugins/x")
			if !linked {
				testfiles.Write(t, filepath.Join(at, "testdata/valid/file"), "data")
				return
			}
			elsewhere := filepath.Join(t.TempDir(), "x")
			testfiles.Write(t, filepath.Join(elsewhere, "testdata/valid/file"), "data")
			symlink(t, elsewhere, at)
		},
		"the container runtime's certificates": func(t *testing.T, s *specs, linked bool) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			testfiles.Write(t, filepath.Join(base, "real/certs/ca.pem"), "ca")
			along := filepath.Join(base, "real")
			if linked {
				along = filepath.Join(base, "link")
				symlink(t, filepath.Join(base, "real"), along)
			}
			s.told = append(s.told, "DOCKER_CERT_PATH="+filepath.Join(along, "certs"))
		},
	} {
		for _, linked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, linked %v", name, linked), func(t *testing.T) {
				s := newSpecs(t)
				partway(t, s, linked)
				s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
				if !linked {
					s.wants(s.round())
					return
				}
				s.wants(s.round(), "TestOne", "TestTwo", "TestWhole")
				if !strings.Contains(s.lastSaid, "a link is among what the specs read") {
					t.Errorf("the gate did not say why every spec ran:\n%s", s.lastSaid)
				}
			})
		}
	}
}

// queuedSource is a package of three specs that run beside each other,
// a second each, and hungSource one of a spec that runs for as long as
// it is let.
const (
	queuedSource = `package pkg_test

import (
	"testing"
	"time"
)

func TestFirst(t *testing.T)  { t.Parallel(); time.Sleep(time.Second) }
func TestSecond(t *testing.T) { t.Parallel(); time.Sleep(time.Second) }
func TestThird(t *testing.T)  { t.Parallel(); time.Sleep(time.Second) }
`
	hungSource = `package pkg_test

import (
	"testing"
	"time"
)

func TestHung(t *testing.T) { time.Sleep(time.Hour) }
`
	// quitQuietlySource is a spec that passes and hungSource's, in a
	// program that, quit, says its specs passed and exits as though they
	// had.
	quitQuietlySource = `package pkg_test

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGQUIT)
	go func() { <-quit; fmt.Println("\x16PASS"); os.Exit(0) }()
	os.Exit(m.Run())
}

func TestFirst(t *testing.T) {}
func TestHung(t *testing.T)  { time.Sleep(time.Hour) }
`
)

// timed is newSpecs over a real package of specs of the source given,
// built and run as the gate builds and runs one, with the environment
// the gate is run with.
func timed(t *testing.T, source string, flags ...string) *specs {
	t.Helper()
	s := newSpecs(t)
	testfiles.Tree(t, s.root, map[string]string{
		"go.mod":            "module example.com/timed\n\ngo 1.24\n",
		"pkg/specs_test.go": source,
	})
	s.flags, s.told = flags, os.Environ()
	return s
}

// run runs the gate chosen with the program as it runs it, and returns
// how it ended and what was said.
func (s *specs) run() (int, string) {
	s.t.Helper()
	by := s.means()
	by.runIn = runIn
	return quietly(s.t, func() int { return by.chosen(s.root, []string{"./pkg"}, s.flags, s.told) })
}

// A spec's time limit (-timeout) counts the time it runs, as Bazel's
// --test_timeout counts a test's from when it is let run
// (LocalSpawnRunner, bazel 94776af184), and not the time it waits for
// its turn beside the others: of three specs of a second each, one at a
// time (-parallel 1), none runs out of a limit of two seconds, though
// the program runs three. The control is a spec that runs on: it is
// stopped at its limit, and the gate names it.
func TestASpecsTimeLimitCountsTheTimeItRunsAndNotItsTurn(t *testing.T) {
	queued := timed(t, queuedSource, "-count=1", "-v", "-parallel=1", "-timeout=2s")
	if code, said := queued.run(); code != 0 {
		t.Errorf("three specs of a second each, one at a time, under a limit of two seconds ended %d:\n%s", code, said)
	}

	hung := timed(t, hungSource, "-count=1", "-race", "-v", "-timeout=2s")
	started := time.Now()
	code, said := hung.run()
	if code == 0 {
		t.Errorf("a spec that runs on passed:\n%s", said)
	}
	if took := time.Since(started); took > time.Minute {
		t.Errorf("a spec that runs on, under a limit of two seconds, was let run %s", took)
	}
	if !strings.Contains(said, "TestHung has run") || !strings.Contains(said, "goroutine") {
		t.Errorf("the gate did not name the spec that ran on, and what each goroutine was doing:\n%s", said)
	}

	// Quit, a program that says its specs passed and exits as though they
	// had has failed all the same, and nothing of it is recorded, not even
	// the spec that passed before.
	quiet := timed(t, quitQuietlySource, "-count=1", "-v", "-timeout=2s")
	if code, said := quiet.run(); code == 0 {
		t.Errorf("a program quit for running over that then said PASS and exited 0 was taken to pass:\n%s", said)
	}
	if entries, _ := os.ReadDir(quiet.records); len(entries) != 0 {
		t.Errorf("a program quit for running over had %d passes recorded", len(entries))
	}
}

// A spec is timed from when it is let run, as the testing package says
// it is: from === RUN and from === CONT, and not while it is paused for
// its turn, nor once it has ended. A test that has had subtests is not
// timed itself, since the program does not say what it does apart from
// what it waits for; it, and the program as it sets up or ends, are held
// by the program's moving: no test begun, paused or ended for longer
// than the limit. The control is each just within the limit.
func TestWhatRunsIsTimedFromWhenItIsLetRun(t *testing.T) {
	start := time.Unix(1000, 0)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	p := &passes{limit: 10 * time.Second}
	within := func(seconds int) {
		t.Helper()
		if said := p.over(at(seconds)); said != "" {
			t.Errorf("at %ds, within the limit, was said %q", seconds, said)
		}
	}
	over := func(seconds int, want string, not ...string) {
		t.Helper()
		said := p.over(at(seconds))
		if !strings.Contains(said, want) {
			t.Errorf("at %ds was said %q, want %q", seconds, said, want)
		}
		for _, each := range not {
			if strings.Contains(said, each) {
				t.Errorf("at %ds was said %q, want nothing of %q", seconds, said, each)
			}
		}
	}

	p.begun(at(0))
	within(10)
	over(11, "no test has begun or ended for 11s")

	// TestA waits its turn behind two others, 18s, and then runs.
	p.timed("=== RUN   TestA", at(1))
	p.timed("=== PAUSE TestA", at(2))
	p.timed("=== RUN   TestB", at(2))
	p.timed("--- PASS: TestB (9.00s)", at(11))
	p.timed("=== RUN   TestC", at(11))
	p.timed("--- PASS: TestC (9.00s)", at(20))
	p.timed("=== CONT  TestA", at(20))
	within(30)
	over(31, "TestA has run 11s")
	p.timed("--- PASS: TestA (11.00s)", at(31))
	within(41)
	over(42, "no test has begun or ended for 11s")

	// A subtest is timed, and the test it is of, waiting for it, is not.
	p.timed("=== RUN   TestD", at(50))
	p.timed("=== RUN   TestD/one", at(51))
	p.timed("=== PAUSE TestD/one", at(51))
	p.timed("=== CONT  TestD/one", at(55))
	within(65)
	over(66, "TestD/one has run 11s", "TestD has run")
	p.timed("--- PASS: TestD/one (11.00s)", at(66))
	within(76)
	over(77, "no test has begun or ended for 11s", "TestD has run")

	// A test that runs on after its parallel subtest paused is held by
	// the program's moving.
	p.timed("=== RUN   TestE", at(80))
	p.timed("=== RUN   TestE/one", at(80))
	p.timed("=== PAUSE TestE/one", at(80))
	within(90)
	over(91, "no test has begun or ended for 11s")
}

// What a program says is read as go tool test2json reads it: a frame
// begun after text a test printed with no newline ends that text's line,
// and is read as a frame; one a test printed itself, escaped, is not. The
// control is the frame on a line of its own.
func TestAFrameAfterTextATestPrintedIsReadAsAFrame(t *testing.T) {
	for _, c := range []struct {
		said    string
		passing bool
	}{
		{"\x16=== RUN   TestA\nprinted\x16--- PASS: TestA (0.00s)\n", true},
		{"\x16=== RUN   TestA\nprinted\n\x16--- PASS: TestA (0.00s)\n", true},
		{"\x16=== RUN   TestA\nprinted\x1b\x16--- PASS: TestA (0.00s)\n", false},
	} {
		p := &passes{passed: map[string]int{}, otherwise: map[string]bool{}}
		quietly(t, func() int {
			_, _ = p.Write([]byte(c.said))
			return 0
		})
		if got := p.passed["TestA"] == 1; got != c.passing {
			t.Errorf("%q: read as passing %v, want %v", c.said, got, c.passing)
		}
		if _, runs := p.running["TestA"]; runs == c.passing {
			t.Errorf("%q: TestA is still timed as running: %v", c.said, runs)
		}
	}
}
