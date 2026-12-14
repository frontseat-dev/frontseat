package tools_test

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/common/runner/given"
	"github.com/frontseat-dev/frontseat/stack/testsupport/testbox"
	"github.com/frontseat-dev/frontseat/stack/testsupport/testgrid"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
	"github.com/frontseat-dev/frontseat/testsupport/testrequired"
)

// recording has the test of the record write what it measured in the
// record's place, and not hold it to what was there.
var recording = flag.Bool("record", false, "write what an action is seen to be given as the record (common/runner/given/record.txt), in place of holding it to the record")

// measuredAnew is the one command that measures the record anew,
// against a local stack started from this checkout (mise start). The
// record's digest is what the stack's workers advertise, so a record
// that changed is committed and the stack started again before
// anything is tested against it.
const measuredAnew = "mise run go:test -- ./build/engine/exec/tools -run 'TestWhatAnActionIsGivenIsWhatTheRecordSays' -count=1 -record"

// probed is where the probe's action runs in the workers' image: its
// root, in a directory that is the probe's own.
const probed = "/given/root"

// around runs a step's command, as "$@", as a worker's runner does, in a
// sandbox whose temporary directory holds what another action left, and
// says after it what a command cannot say of itself: how it ended,
// whether a process it left is alive, what its temporary directory
// holds, and whether its run was marked one of no test. Told "sorted"
// first, it says what the command printed in the order of its lines.
const around = `order=$1; shift
: > /tmp/another-left
printed=$("$@" 2>&1); ended=$?
if [ -n "$printed" ]; then if [ "$order" = sorted ]; then printf '%s\n' "$printed" | sort; else printf '%s\n' "$printed"; fi; fi
echo "exit $ended"
for each in /proc/[0-9]*; do if read -r name < "$each/comm" 2>/dev/null && [ "$name" = sleep ]; then echo "a process it left is alive"; fi; done
if ls -d /tmp/` + confine.TemporaryPrefix + `* >/dev/null 2>&1; then echo "an action's temporary directory is left after it"; else echo "no action's temporary directory is left after it"; fi
if [ -f /tmp/another-left ]; then echo "what another left beside its temporary directory stays"; fi
if [ -f .frontseat/idle ]; then echo "marked a run of no test: $(cat .frontseat/idle)"; fi`

// probeIn is what docker is told so that a step of the probe runs in a
// root of its own, in a directory of its own, as the sandbox's user,
// with this checkout's confiner where a worker holds it: the root holds
// what the mode says its action's root does.
func probeIn(t *testing.T, bb string, mode given.Mode) []string {
	t.Helper()
	own := t.TempDir()
	root := filepath.Join(own, "root")
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(confine.ActionFile)), 0o777); err != nil {
		t.Fatal(err)
	}
	if mode.Action != nil {
		told, err := confine.Encode(*mode.Action)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, confine.ActionFile), told, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dirs := []string{own, root, filepath.Join(root, filepath.Dir(confine.ActionFile))}
	for name, holds := range mode.Scripts {
		at := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(at), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(holds), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A file beside the root that the sandbox's user may write, by the
	// system's own permissions, and a socket beside it that listens.
	if err := os.WriteFile(filepath.Join(own, given.Kept), []byte("kept"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(own, given.Kept), 0o666); err != nil {
		t.Fatal(err)
	}
	if mode.Stale != "" {
		if err := os.WriteFile(filepath.Join(root, mode.Stale), []byte("another's"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	// The sandbox's user, who is no one here, writes the probe's own
	// directory: what it is refused there, its confiner refuses.
	for _, dir := range dirs {
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	return []string{"--user", "65534", "-v", own + ":" + filepath.Dir(probed), "-v", bb + ":/bb:ro", "-w", probed}
}

// startedBy is a step's command as a runner starts it: its own confiner
// around it, told the root, that its /tmp is the slot's alone, what the
// request gives and, for a service's program, that it is one.
func startedBy(mode given.Mode, command []string) []string {
	// Every runner of an action is told its /tmp is its slot's alone
	// (the pool's slots, a test's runner with services, and tenant zero's
	// build-runner, whose bubblewrap gives each action a /tmp of its own);
	// a service's program is told it is one, and not that.
	options := []string{confine.PrivateTmp}
	if mode.Program {
		options = []string{confine.Program}
	}
	return confine.Command(confine.Confiner, probed, ".", mode.Request, command, options...)
}

// listens is what the probe's directory is given beside its root: a
// socket that listens, which Limits tries to connect to.
const listens = `python3 -c 'import socket,os,sys,time; s=socket.socket(socket.AF_UNIX); s.bind(sys.argv[1]); os.chmod(sys.argv[1], 0o777); s.listen(); time.sleep(600)' ../` + given.Listening + ` & while [ ! -S ../` + given.Listening + ` ]; do sleep 0.05; done; "$@"`

// measured is a mode's section of the record as this checkout's confiner
// gives it in the workers' image: each step of the probe run as a
// runner starts a command, in a root of its own, by the sandbox's user.
// What only a slot shows is not seen here.
func measured(t *testing.T, bb string, mode given.Mode) string {
	t.Helper()
	var lines strings.Builder
	for _, step := range mode.Steps {
		in := probeIn(t, bb, mode)
		if step.Name == given.Writes.Name {
			// The control, in a directory of its own: with nothing
			// confining it, it writes each.
			out, err := inTheWorkersImage(t, probeIn(t, bb, mode), step.Command...)
			if got, want := strings.Fields(string(out)), step.Command[4:]; err != nil || strings.Join(got, " ") != strings.Join(want, " ") {
				t.Fatalf("with nothing confining it, the probe wrote %q (%v), want %q: what it is refused confined would prove nothing", got, err, want)
			}
		}
		if step.Name == given.Limits.Name {
			// The control: with nothing confining it, it truncates the
			// file and reaches the socket.
			out, err := inTheWorkersImage(t, probeIn(t, bb, mode), append([]string{"/bin/sh", "-c", listens, "sh"}, step.Command...)...)
			if err != nil || !strings.Contains(string(out), given.Truncated+": allowed\n") || !strings.Contains(string(out), "socket beside its root: allowed\n") {
				t.Fatalf("with nothing confining it, the probe said %q (%v), want the file truncated and the socket reached: that it is refused confined would prove nothing", out, err)
			}
		}
		order := "as printed"
		if step.Name == "environment" || step.Name == "the image's" {
			order = "sorted"
		}
		command := append([]string{"/bin/sh", "-c", around, "sh", order}, startedBy(mode, step.Command)...)
		if step.Name == given.Limits.Name {
			command = append([]string{"/bin/sh", "-c", listens, "sh"}, command...)
		}
		out, err := inTheWorkersImage(t, in, command...)
		if err != nil {
			t.Fatalf("the probe's step %s of %s: %v: %s", step.Name, mode.Name, err, out)
		}
		lines.WriteString("-- " + step.Name + "\n" + given.Said(string(out), probed))
	}
	return lines.String()
}

// confinedBy is the record's section of Landlock as the workers' kernel
// confines an action: the version this checkout's runner says it
// advertises there (frontseat-runner given), of those the record can
// say.
func confinedBy(t *testing.T) string {
	t.Helper()
	bb := linux(t, "frontseat-runner")
	out, err := inTheWorkersImage(t, []string{"--user", "65534", "-v", bb + ":/bb:ro"}, "/bb/frontseat-runner", "given")
	if err != nil {
		t.Fatalf("asking the workers' kernel what Landlock confines an action by: %v: %s", err, out)
	}
	said := strings.TrimSpace(string(out))
	for version := range 32 {
		if given.Of(version) == said {
			return given.Confined(version)
		}
	}
	t.Fatalf("the runner advertises %s, which is the record with no version of Landlock: is the kernel one an action is not run on?", said)
	return ""
}

// What an action is given, by this checkout's confiner in the workers'
// image, is what the record says: its environment, where it runs, what
// it may write, how it ends, what is cleared around it and what outlives
// it, for an action, one whose root says nothing, a test whose root says
// what its runner is told and a service's program; the version of
// Landlock the workers' kernel confines it by; and what a slot of the
// stack's grid and its worker give it. Where it is not, the record is
// measured anew, which changes the property every action is sent with
// (given.Value), so that no result kept of what actions were given
// before is answered. The control: an action given one variable more is
// not what the record says.
func TestWhatAnActionIsGivenIsWhatTheRecordSays(t *testing.T) {
	testrequired.Stack(t)
	testbox.Runtime(t)
	bb := confiner(t)
	sections := given.Read(given.Record())
	for _, mode := range given.Modes {
		sections[mode.Name] = measured(t, bb, mode)
	}
	sections[given.Landlock] = confinedBy(t)
	// What only a slot shows, through the stack's worker and its runner.
	grid, err := reapi.Dial(t.Context(), reapi.Config{Address: testgrid.Address(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer grid.Close()
	sections[given.Slot.Name] = inASlotTwice(t, grid)
	sections[given.Fetch.Name], _ = through(t, grid, given.Fetch, exec.Reaching(testgrid.Platform()))
	got := given.Rendered(sections)
	if *recording {
		root, err := testmodule.Root()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "common", "runner", "given", "record.txt"), []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("the record is written as measured; the property is now %s=%s", given.Property, given.ValueOf(got))
		return
	}
	if got != given.Record() {
		t.Fatalf("what an action is given is not what the record says:\n%s\nIf an action is to be given this, measure the record anew, which changes every action's key:\n  %s", differing(given.Record(), got), measuredAnew)
	}
	more := given.Modes[0]
	told := *more.Action
	told.Environment = append(append([]confine.Variable(nil), told.Environment...), confine.Variable{Name: "ONE_MORE", Parts: []string{"1"}})
	more.Action = &told
	if measured(t, bb, more) == sections[more.Name] {
		t.Error("the control: an action given one variable more is measured as the record says, so the record sees no environment")
	}
}

// through is what a step of the probe printed, run on the stack's grid
// by a worker and its runner, anew each time, with the path alone for
// its environment, and the slot it ran in.
func through(t *testing.T, grid *reapi.Grid, step given.Step, platform map[string]string) (lines, slot string) {
	t.Helper()
	did, err := grid.Execute(t.Context(), exec.Action{Label: "what an action is given: " + step.Name, Root: t.TempDir(), Arguments: step.Command, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Platform: platform, Fresh: true})
	if err != nil || did.ExitCode != 0 {
		t.Fatalf("the probe's step %s, through the stack's runner: exit %d, %v: %s", step.Name, did.ExitCode, err, did.Stderr)
	}
	return given.Through(string(did.Stdout))
}

// inASlotTwice is what the probe's step of a slot printed there, run
// until a slot has run it twice, so that what one action left the next
// is seen: each run leaves a file in its temporary directory and a
// process, and says whether it found either. Every run says the same,
// or what an action is given is not one thing.
func inASlotTwice(t *testing.T, grid *reapi.Grid) string {
	t.Helper()
	ran := map[string]bool{}
	said := ""
	for range 64 {
		lines, slot := through(t, grid, given.Slot, exec.Recorded(testgrid.Platform()))
		if said != "" && lines != said {
			t.Fatalf("two runs of the probe in a slot say otherwise:\n%s", differing(said, lines))
		}
		if slot == "" {
			t.Fatalf("the probe did not say which slot it ran in:\n%s", lines)
		}
		if said = lines; ran[slot] {
			return said
		}
		ran[slot] = true
	}
	t.Fatal("no slot ran the probe twice in 64 runs: what an action leaves the next was not seen")
	return ""
}

// differing is the lines of what was measured that the record does not
// hold, and those of the record that were not measured, each marked.
func differing(recorded, got string) string {
	held := map[string]int{}
	for _, line := range strings.Split(recorded, "\n") {
		held[line]++
	}
	var out []string
	for _, line := range strings.Split(got, "\n") {
		if held[line] == 0 {
			out = append(out, "+ "+line)
			continue
		}
		held[line]--
	}
	var gone []string
	for line, times := range held {
		for ; times > 0; times-- {
			gone = append(gone, "- "+line)
		}
	}
	sort.Strings(gone)
	return strings.Join(append(gone, out...), "\n")
}

// What only a slot of a grid shows of what an action is given is in the
// record too, once measured there: until it is, the record is not whole,
// and this says which of it is not.
func TestTheRecordOfWhatAnActionIsGivenIsWhole(t *testing.T) {
	testrequired.Stack(t)
	for name, lines := range given.Read(given.Record()) {
		if why, unmeasured := strings.CutPrefix(lines, given.Unmeasured); unmeasured {
			t.Errorf("the record's section %q is not measured: it is %s", name, strings.TrimSpace(why))
		}
	}
}
