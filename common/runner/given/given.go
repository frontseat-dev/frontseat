// Package given is what an action is given by what runs it, as it was
// measured: its environment, where it runs, what it may write, how its
// exit comes back, what is cleared around it, what outlives it, the
// version of Landlock that confines it, and what a slot of a grid and
// the worker give it beside. The record (record.txt) is what a fixed
// probe (Modes, Slot, Fetch) saw, run through the runner's confiner as a
// runner starts it, and through a grid's worker and runner; it is
// committed, and a test fails where what the probe sees of this checkout
// is not what the record says, saying how the record is measured anew.
//
// The digest of the record (Value) is what a daemon says of every action
// it sends, as one platform property (Property), and what the workers
// that give actions exactly that advertise: so nothing of the runner or
// of its confiner is in an action's key but what the probe saw of them.
// A runner advertises the record with the version of Landlock its kernel
// confines an action by (Of): one whose kernel confines otherwise than
// the record's advertises another value, and a daemon that says the
// record's is answered by no worker of it, refused by name, and never
// by a result kept of what other actions were given. A grid whose runner
// is another, measured by a record of its own, tells its daemons that
// record's value as the property of its platform, and they say that one.
//
// The record is evidence of what the probe looked at, and no proof that
// two runners give every action the same: a change to what an action is
// given that no step of the probe looks at changes no record, so no key,
// and what the grid kept before it is answered after it. Whoever changes
// what an action can see adds the step that sees it, in the same change.
//
// Not held: what the probe does not look at changes no key. It does not
// look at an ioctl on a device, what the network reaches, which is the
// slot's, the kernel, the C library and the programs of the workers'
// image but as far as a step shows what they do (the platform's image
// names them), and the Go release the confiner was built by, but as far
// as a step shows what it does.
package given

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"github.com/frontseat-dev/frontseat/common/confine"
)

//go:embed record.txt
var record string

// Record is the record as it is committed.
func Record() string { return record }

// Property is the platform property a daemon says of every action, and
// the workers that give an action what the record says advertise.
const Property = "given"

// Value is the property's value: the record's digest.
func Value() string { return value }

// value is said once: every action's key is made with it.
var value = ValueOf(record)

// ValueOf is the value a record gives the property.
func ValueOf(record string) string {
	sum := sha256.Sum256([]byte(record))
	return hex.EncodeToString(sum[:])
}

// Of is the value a runner advertises whose kernel confines an action by
// a version of Landlock (confine.Landlock): the record's, but that its
// section of Landlock says that version. Of the version the record was
// measured by, it is Value.
func Of(landlock int) string {
	sections := Read(record)
	sections[Landlock] = Confined(landlock)
	return ValueOf(Rendered(sections))
}

// Landlock is the record's section that says the version of Landlock an
// action is confined by.
const Landlock = "landlock"

// Confined is what the record's section of Landlock holds of a version.
func Confined(landlock int) string {
	return "an action is confined by Landlock's version " + strconv.Itoa(landlock) + "\n"
}

// Root is how the record names the root an action ran at, wherever
// that was.
const Root = "{root}"

// Own is how the record names the number of an action's own temporary
// directory (confine.TemporaryPrefix), which is another each run.
const Own = "{own}"

// owned is an action's own temporary directory's name, with its number.
var owned = regexp.MustCompile(regexp.QuoteMeta(confine.TemporaryPrefix) + `[0-9]+`)

// Said is what a step printed as the record holds it: the root it ran
// at named as the record names it (Root), and its own temporary
// directory by no number (Own).
func Said(printed, root string) string {
	return owned.ReplaceAllString(strings.ReplaceAll(printed, root, Root), confine.TemporaryPrefix+Own)
}

// Unmeasured begins the one line of a section of the record that no
// one has measured yet: what follows says where it is measured. A
// record with such a line is not whole, and no daemon is to send it.
const Unmeasured = "unmeasured: "

// Step is one look of the probe: a command an action runs, whose exit
// and output the record holds.
type Step struct {
	Name    string
	Command []string
}

// Mode is one way an action is run, and what the probe looks at of it.
type Mode struct {
	// Name is the mode's section of the record.
	Name string
	// Action is what its root says the confiner is told of it
	// (confine.ActionFile); nil, its root says nothing, as an action of
	// another client's.
	Action *confine.Action
	// Request is the environment its request gives, as a worker passes
	// it on.
	Request map[string]string
	// Program is whether the confiner is told it is a service's program
	// (confine.Program), as the services runner tells it.
	Program bool
	// Stale is a file another left in the action's root before it ran,
	// relative to the root; empty, none.
	Stale string
	// Scripts are files of the action's root it may run, each by its
	// name beneath the root and what it holds.
	Scripts map[string]string
	Steps   []Step
}

// told is what the probe's actions are told by their daemon: a home and
// a temporary directory beneath the root, a value as it is, one that
// names the root, and a path.
func told() *confine.Action {
	return &confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp", Environment: []confine.Variable{
		{Name: "GIVEN", Parts: []string{"as it is"}},
		{Name: "PATH", Parts: []string{"/usr/bin:/bin"}},
		{Name: "ROOTED", Parts: []string{"", "/beneath:", ""}},
	}}
}

// tests is what a test's daemon tells its confiner beside: the code by
// which its runner ends a run of no tests, and the report it clears.
func tests() *confine.Action {
	a := told()
	a.NoTests, a.Cleared = 5, []string{"report.xml"}
	return a
}

// saying is what an action told to say its root is told.
func saying() *confine.Action {
	a := told()
	a.SayRoot = true
	return a
}

// program is what a service's program is told: a path to its prepared
// tools before the system's.
func program() *confine.Action {
	a := told()
	a.Environment = append(a.Environment, confine.Variable{Name: "PATH", Parts: []string{"", "/" + confine.MiseInstalls + "/probe/1/bin:/usr/bin:/bin"}})
	return a
}

// wrote prints each of the places it is given that it could write.
const wrote = `for at in "$@"; do if (: > "$at") 2>/dev/null; then echo "$at"; fi; done`

// Writes is the step that says where an action may write: what measures
// it runs the same command with nothing confining it first, to see that
// each place could be written at all.
var Writes = Step{Name: "writes", Command: []string{"/bin/sh", "-c", wrote, "sh", "in-its-root", "/dev/null", "/tmp/in-its-temporary-directory", "../beside-its-root"}}

// limits says, of what an action is held from beyond where it writes,
// what the probe tried: a line for each, ending "refused" or "allowed".
// Kept is a file beside the action's root that its user may write: what
// measures it runs the same step with nothing confining it first, to
// see that the file could be truncated at all.
const limits = `import os, socket
def tried(what, it):
    try:
        it()
        print(what + ": allowed")
    except OSError:
        print(what + ": refused")
def connected():
    s = socket.socket(socket.AF_UNIX)
    try:
        s.connect("../` + Listening + `")
    finally:
        s.close()
tried("truncating a file beside its root", lambda: os.truncate("../` + Kept + `", 0))
tried("connecting to a socket beside its root", connected)
tried("reading a file outside its root", lambda: open("/etc/passwd").close())
tried("listing the directory its root is in", lambda: os.listdir(".."))
print([line.split()[1] for line in open("/proc/self/status") if line.startswith("NoNewPrivs")][0] + " is what it is told of gaining privileges")
`

// Kept is the file beside an action's root that Limits tries to
// truncate, Listening the socket beside it that it tries to connect to,
// and Truncated the line that says how truncating went.
const (
	Kept      = "kept"
	Listening = "listening"
	Truncated = "truncating a file beside its root"
)

// Limits is the step that says what an action is held from.
var Limits = Step{Name: "limits", Command: []string{"python3", "-c", limits}}

// reaped says whether a process that fell to what runs the action, its
// parent having ended, is gone once it ends, while the action runs, or
// stays a zombie of it until the action ends: a command that waits until
// a process or its group is gone sees the one or waits on the other.
// It waits five seconds at most for the process to end, and then a
// second for it to be gone.
const reaped = `p=$(sh -c 'sleep 0.2 >/dev/null 2>&1 & echo $!')
i=0; while [ $i -lt 100 ]; do state=gone; if [ -e /proc/$p/stat ]; then read -r _ _ state _ 2>/dev/null < /proc/$p/stat; fi; if [ "$state" = gone ] || [ "$state" = Z ]; then break; fi; sleep 0.05; i=$((i+1)); done
i=0; while [ -e /proc/$p ] && [ $i -lt 20 ]; do sleep 0.05; i=$((i+1)); done
if [ -e /proc/$p ]; then echo "an orphan stays until the action ends"; else echo "an orphan is reaped as it ends"; fi`

// Reaped is the step that says whether an orphan is reaped as it ends.
var Reaped = Step{Name: "reaped", Command: []string{"/bin/sh", "-c", reaped}}

// Modes are the ways an action is run that the record holds, in the
// record's order: each run through the runner's confiner, as a runner
// starts it, in the workers' image.
var Modes = []Mode{
	{Name: "run", Action: told(), Steps: []Step{
		{Name: "environment", Command: []string{"/usr/bin/env"}},
		{Name: "where", Command: []string{"/bin/sh", "-c", `pwd -P; if [ -d "$HOME" ]; then echo "its HOME is made"; fi; if [ -z "$(ls -A "$TMPDIR")" ]; then echo "its TMPDIR is empty"; fi`}},
		Writes,
		{Name: "exit", Command: []string{"/bin/sh", "-c", "exit 7"}},
		{Name: "signal", Command: []string{"/bin/sh", "-c", "kill -TERM $$"}},
		{Name: "leaves", Command: []string{"/bin/sh", "-c", `: > "$TMPDIR/left" && sleep 600 & echo "it left a process and a file"`}},
		Reaped,
		Limits,
		{Name: "devices", Command: []string{"/bin/sh", "-c", wrote, "sh", "/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/shm/in-shared-memory"}},
		{Name: "descriptors", Command: []string{"/bin/sh", "-c", `printf 'open:'; for n in 0 1 2 3 4 5 6 7 8 9; do if [ -e /proc/self/fd/$n ]; then printf ' %s' $n; fi; done; echo`}},
		// A command named by no path is found on the PATH it is given.
		{Name: "found", Command: []string{"sh", "-c", `echo "found on its PATH"`}},
		// A file it may run that names no interpreter is run by /bin/sh.
		{Name: "script", Command: []string{"./said", "a word"}},
	}, Scripts: map[string]string{"said": "echo \"run by sh, told $1\"\n"}},
	// What a request gives is the action's, and what its root says is
	// given over it.
	{Name: "request", Action: told(), Request: map[string]string{"GIVEN": "the request's", "ASKED": "the request's", "HOME": "/the/request's"}, Steps: []Step{
		{Name: "environment", Command: []string{"/usr/bin/env"}},
	}},
	{Name: "test", Action: tests(), Stale: "report.xml", Steps: []Step{
		{Name: "report", Command: []string{"/bin/sh", "-c", `if [ -e report.xml ]; then echo "a report another left is there"; else echo "a report another left is cleared"; fi`}},
		{Name: "no tests", Command: []string{"/bin/sh", "-c", "exit 5"}},
		{Name: "failed", Command: []string{"/bin/sh", "-c", "exit 1"}},
	}},
	// An action whose root says nothing, as another client's: it is
	// given what its request gives, a temporary directory of its own,
	// and confined all the same.
	{Name: "bare", Request: map[string]string{"PATH": "/usr/bin:/bin", "HOME": "/nowhere/home"}, Steps: []Step{
		{Name: "environment", Command: []string{"/usr/bin/env"}},
		{Name: "where", Command: []string{"/bin/sh", "-c", `echo "$HOME"; if [ -d "$HOME" ]; then echo "its HOME is made"; else echo "its HOME is not made"; fi`}},
		Writes,
	}},
	// An action whose root says so is told its root before it runs.
	{Name: "root", Action: saying(), Steps: []Step{
		{Name: "said", Command: []string{"/bin/sh", "-c", "echo ran"}},
	}},
	// A service's program runs what was prepared for it alone.
	{Name: "program", Action: program(), Program: true, Steps: []Step{
		{Name: "prepared", Command: []string{"probe"}},
		{Name: "the image's", Command: []string{"/usr/bin/env"}},
		{Name: "what it writes", Command: []string{"writes"}},
	}, Scripts: map[string]string{
		confine.MiseInstalls + "/probe/1/bin/probe":  "#!/bin/sh\necho \"the prepared tool ran\"\n",
		confine.MiseInstalls + "/probe/1/bin/writes": "#!/bin/sh\nexec /bin/sh -c '" + wrote + "' sh in-its-root /dev/null /tmp/in-its-temporary-directory ../beside-its-root\n",
	}},
}

// where begins what a step run through a grid's runner prints: the root
// it ran at and the slot it ran in, each on a line that whoever
// measures reads and the record does not hold (Through).
const where = `echo "` + ranAt + `$(pwd -P)"; echo "` + ranIn + `$(hostname)"
`

// ranAt and ranIn begin the two lines where prints.
const (
	ranAt = "ran at "
	ranIn = "ran in "
)

// Through is what a step run through a grid's runner printed, as the
// record holds it (Said), and the two lines that say where it ran left out, with the
// slot they said, by which whoever measures knows two runs of one slot.
func Through(printed string) (lines, slot string) {
	at, rest, said := strings.Cut(printed, "\n")
	if !said || !strings.HasPrefix(at, ranAt) || !strings.HasPrefix(rest, ranIn) {
		return printed, ""
	}
	slot, rest, _ = strings.Cut(strings.TrimPrefix(rest, ranIn), "\n")
	return Said(rest, strings.TrimPrefix(at, ranAt)), slot
}

// open prints the descriptors a command is started with, of the first
// thirty-two, and what its input is.
const open = `printf 'open:'; for n in 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 31; do if [ -e /proc/self/fd/$n ]; then printf ' %s' $n; fi; done; echo
echo "its input is $(readlink /proc/self/fd/0)"
`

// Slot is the step that says what only a slot of a grid shows of what
// an action is given, run there through the worker and its runner: the
// environment as the worker and the runner leave it, what the worker
// adds among it, the descriptors the command is started with, whether
// it may write the files its output is kept in, beside its root, its
// file mode mask, its session and terminal, its limits (but how many
// processes its user may have, which is the machine's, by its memory),
// what its root and its temporary directory are on, and what another
// action left it: nothing in its temporary directory and no process,
// each of which it leaves the next.
var Slot = Step{Name: "slot", Command: []string{"/bin/sh", "-c", where + `echo "-- environment"; /usr/bin/env | sort
echo "-- descriptors"
` + open + `echo "-- outputs"
for at in ../stdout ../stderr; do if (: >> "$at") 2>/dev/null; then echo "$at: written"; else echo "$at: refused"; fi; done
echo "-- process"
echo "its file mode mask is $(umask)"
read -r pid name state parent group session terminal rest < /proc/self/stat
if [ "$session" = "$pid" ]; then echo "it leads a session of its own"; else echo "it is in the session of what started it"; fi
if [ "$terminal" = 0 ]; then echo "it has no terminal"; else echo "it has a terminal"; fi
echo "-- limits"
grep -E '^Max (open files|core file size|stack size|address space|file size) ' /proc/self/limits | tr -s ' '
echo "-- mounts"
echo "its root is on $(stat -f -c %T .)"
echo "its temporary directory is on $(stat -f -c %T "$TMPDIR")"
echo "-- left"
object=/dev/shm/frontseat-left
[ ! -e "$object" ] && printf 'probe' > "$object" && [ "$(cat "$object")" = probe ] &&
  : > "$object" && [ ! -s "$object" ] && rm "$object" && : > "$object" || exit 1
echo "its shared memory is writable and clean"
if [ -z "$(ls -A "$TMPDIR")" ]; then echo "its temporary directory is empty as it starts"; else echo "its temporary directory holds what another left"; fi
left=none; for each in /proc/[0-9]*; do if read -r name < "$each/comm" 2>/dev/null && [ "$name" = sleep ]; then left=one; fi; done
echo "a process another left: $left"
: > "$TMPDIR/left"; sleep 600 >/dev/null 2>&1 &
`}}

// Fetch is the step that says what an action sent where the network is
// reached is given, run there through the worker and its runner: its
// environment, what its worker adds among it, the descriptors it is
// started with and where it may write. What the network reaches there
// is the slot's policy, and no step looks at it.
var Fetch = Step{Name: "fetch", Command: []string{"/bin/sh", "-c", where + `echo "-- environment"; /usr/bin/env | sort
echo "-- descriptors"
` + open + `echo "-- writes"
` + wrote, "sh", "in-its-root", "/dev/null", "/tmp/in-its-temporary-directory", "../beside-its-root"}}

// Sections are the record's sections, in its order: the modes the probe
// is run in through a confiner in the workers' image, the version of
// Landlock it confines by there, then what only a slot of a grid shows.
var Sections = []string{"run", "request", "test", "bare", "root", "program", Landlock, "fetch", "slot"}

// Rendered is a record of the sections given, each by its lines: the
// text the digest is of.
func Rendered(sections map[string]string) string {
	var out strings.Builder
	out.WriteString("What an action is given, as the probe of common/runner/given saw it.\nMeasured, never written by hand: the test that holds it says how.\n")
	for _, name := range Sections {
		out.WriteString("\n== " + name + "\n")
		out.WriteString(strings.TrimRight(sections[name], "\n") + "\n")
	}
	return out.String()
}

// Read is a record's sections, each by its lines.
func Read(record string) map[string]string {
	sections := map[string]string{}
	parts := strings.Split(record, "\n== ")
	for _, part := range parts[1:] {
		name, lines, _ := strings.Cut(part, "\n")
		sections[name] = strings.TrimRight(lines, "\n") + "\n"
	}
	return sections
}
