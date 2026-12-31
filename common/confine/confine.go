package confine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Confiner is where the confiner, frontseat-confine, is on a worker: in
// the directory the runner is installed into, which the runner and every
// runner sandbox of a test with services hold at /bb. It is one file, of
// the runner's build, and no action's command names it: the runner
// starts it around every command (Command).
const Confiner = "/bb/frontseat-confine"

// MiseInstalls is the prepared tool directory, shared with action staging.
// Bare service executables must resolve beneath it, never in the image PATH.
const MiseInstalls = ".frontseat/mise/installs"

// ActionFile is where, relative to an action's root, the daemon says what
// the confiner is told of the action: a file of the action's input root,
// so in its key, which the grid carries to the runner as it carries every
// other file. An action whose root holds none (another client's, as
// Bazel's) is confined all the same, with the environment its request
// gives and nothing else.
const ActionFile = ".frontseat/action.json"

// Action is what ActionFile holds: what the daemon tells frontseat-confine
// of an action. Paths are relative to the action's root, and a value is
// cut where it names the root, which is known only on the worker.
type Action struct {
	// Home and Temporary are made beneath the root: Home is the command's
	// HOME. The command's TMPDIR is a directory of its own on the
	// runner's filesystem, beside the root, since the root is the worker's
	// mount, which keeps no file's mode or owner.
	Home      string `json:"home"`
	Temporary string `json:"temporary"`
	// Root is the absolute root the action is held to, where it is held to
	// one: it runs nowhere else, and its temporary directory is the one
	// fixed directory of its worker's (RootTemporary), so that what names
	// either names the same place wherever it runs. Empty, it runs where
	// its worker puts it, with a temporary directory of its own.
	Root string `json:"root,omitempty"`
	// Environment is set, in order, after what the request gives and
	// after HOME and TMPDIR: a later one of a name replaces an earlier.
	Environment []Variable `json:"environment,omitempty"`
	// Cleared are the files, relative to the action's root, that the
	// program removes before the command runs, whatever is there, a link
	// and not where it leads: where a tool writes what its plugin reads
	// (a test's report, an evaluation's result), so that only what this
	// run wrote is read. What cannot be removed runs nothing.
	Cleared []string `json:"cleared,omitempty"`
	// NoTests is the code by which a test's runner ends a run in which it
	// ran no test, whatever it is told, as pytest ends 5; 0 where it says
	// none. The command ending by it, the program writes the code at
	// IdleMark and ends 0, so that the grid keeps what it left, as it
	// keeps no run that ended otherwise; ending by any other, it removes
	// whatever is at IdleMark, so that the mark is its own alone. It is
	// not the word that no test ran: the runner's report is.
	NoTests int `json:"no_tests,omitempty"`
	// SayRoot is whether the root is printed, on a line of its own,
	// before the command runs: what asks mise for an environment reads
	// where the root was, to cut it out of mise's answer.
	SayRoot bool `json:"say_root,omitempty"`
}

// actionNames is every name an action's file says, as Action writes each.
var actionNames = []string{"home", "temporary", "root", "environment", "cleared", "no_tests", "say_root"}

// actionAtMost is the most of an action's file that is read.
const actionAtMost = 1 << 20

// IdleMark is where, relative to the action's root, the program says
// that the command ended by the action's NoTests code.
const IdleMark = ".frontseat/idle"

// Variable is one variable of an action's environment: its value cut
// where it names the root, the parts joined by the root on the worker.
// One with no parts is unset.
type Variable struct {
	Name  string   `json:"name"`
	Parts []string `json:"parts,omitempty"`
}

// Encode is an action's file as the daemon writes it: the same action is
// always the same bytes, so an action's key does not change between runs.
func Encode(action Action) ([]byte, error) {
	if err := action.held(); err != nil {
		return nil, err
	}
	return json.Marshal(action)
}

// Told is an action's file (Encode) that also tells the confiner the
// code by which its test's runner ends a run of no tests
// (Action.NoTests), and the files it clears before the command runs
// (Action.Cleared).
func Told(file []byte, noTests int, cleared []string) ([]byte, error) {
	action, err := ReadAction(file)
	if err != nil {
		return nil, err
	}
	action.NoTests, action.Cleared = noTests, cleared
	return Encode(action)
}

// Command is the command a runner starts for an action, around the
// command its client sent, which names no confiner: the confiner the
// runner holds (confiner, a path of the runner's choosing), told the
// action's root, the way up to it from where the command runs, the
// environment the request gives, as data, and then the command. The
// confiner is started with no environment of its own. Options are the
// runner's own (Program, PrivateTmp), told before the environment, which
// no request's variable can be: each begins with "-".
func Command(confiner, root, up string, environment map[string]string, command []string, options ...string) []string {
	names := make([]string, 0, len(environment))
	for name := range environment {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]string, 0, 5+len(options)+len(names)+len(command))
	out = append(append(out, confiner, "run", root, up), options...)
	for _, name := range names {
		out = append(out, name+"="+environment[name])
	}
	return append(append(out, "--"), command...)
}

// Program is the option a services runner tells the confiner a service's
// program by: its command is restricted to what was prepared for it
// (its inputs, and its declared tools). No request says it: a runner
// starts every command it is sent with Command, which never does.
const Program = "--program"

// PrivateTmp is the option a runner tells the confiner where the
// directory it makes temporary directories in (Temporaries) is the
// runner's slot's alone, and the runner empties it whole between two
// actions (Clear): the action then writes all of it, as a tool that
// writes /tmp itself, and not its TMPDIR, does. No request says it: a
// request's variable never begins with "-". Where nothing says it, the
// action writes its own temporary directory alone.
const PrivateTmp = "--private-tmp"

// PrivateSHM is passed only by a runner with an exclusive /dev/shm
// mount which it clears between actions. It takes no path from a client.
const PrivateSHM = "--private-shm"

// SharedMemory is the Linux POSIX shared memory mount.
const SharedMemory = "/dev/shm"

// Run is frontseat-confine: it runs the command it is told, or says why it
// could not and exits 127, as a shell does for a command it cannot run.
func Run() {
	if err := Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-confine:", err)
		os.Exit(127)
	}
	os.Exit(0)
}

// Main runs frontseat-confine with its arguments, the program's name left
// out: "run" and what Command says, "at" a directory and then "run", or
// "routes". It returns when a finite control command finishes or
// execution fails.
func Main(args []string) error {
	if len(args) > 0 && args[0] == "routes" {
		return runRoutes(args[1:])
	}
	if len(args) > 0 && args[0] == "at" {
		if len(args) < 3 || !filepath.IsAbs(args[1]) || filepath.Clean(args[1]) != args[1] {
			return errors.New("a program starts in a plain absolute directory")
		}
		if err := os.Chdir(args[1]); err != nil {
			return err
		}
		args = args[2:]
	}
	if len(args) == 0 || args[0] != "run" {
		return errors.New("frontseat-confine is told: run ROOT UP [NAME=VALUE]... -- COMMAND")
	}
	t, err := toldBy(args[1:])
	if err != nil {
		return err
	}
	return start(t)
}

// told is what frontseat-confine is told on its command line: the
// action's root, as the runner found it, the way up to it from where the
// command runs, the request's environment, as data, whether the command
// is a service's program, and the command.
type told struct {
	root, up     string
	environment  []string
	program      bool
	private      bool
	sharedMemory bool
	command      []string
}

// toldBy reads what frontseat-confine is told after "run". Nothing it
// refuses is repeated: what a request holds may be a secret.
func toldBy(args []string) (told, error) {
	if len(args) < 4 {
		return told{}, errors.New("frontseat-confine is told the action's root, the way up to it, and a command after --")
	}
	t := told{root: args[0], up: args[1]}
	if !filepath.IsAbs(t.root) || filepath.Clean(t.root) != t.root || t.root == "/" {
		return told{}, errors.New("the action's root is no plain absolute directory")
	}
	for _, step := range strings.Split(t.up, "/") {
		if step != ".." && step != "." {
			return told{}, errors.New("the way up to the root is not .. or . alone")
		}
	}
	rest := args[2:]
	for len(rest) > 0 && rest[0] != "--" {
		each := rest[0]
		rest = rest[1:]
		if each == Program {
			t.program = true
			continue
		}
		if each == PrivateSHM {
			t.sharedMemory = true
			continue
		}
		if each == PrivateTmp {
			t.private = true
			continue
		}
		name, _, is := strings.Cut(each, "=")
		if !is || name == "" || strings.HasPrefix(name, "-") || strings.ContainsRune(name, 0) {
			return told{}, errors.New("what the confiner is told before -- is neither an option it reads nor a variable of the request's")
		}
		t.environment = append(t.environment, each)
	}
	if len(rest) < 2 {
		return told{}, errors.New("frontseat-confine is told a command after --")
	}
	t.command = rest[1:]
	return t, nil
}

// ReadAction reads an action's file strictly, as the confiner reads it:
// no more than the limit, one object and nothing after it, each name
// once and as it is written, in no other case, and no name this program
// does not read; and holds what it names to the root. What it refuses it
// does not repeat: the file is any client's of the grid to write, and
// what it holds may be a secret.
func ReadAction(content []byte) (Action, error) {
	if len(content) > actionAtMost {
		return Action{}, fmt.Errorf("%s holds more than a daemon writes", ActionFile)
	}
	unread := errors.New(ActionFile + " names what this runner's confiner does not read, or is not what a daemon writes: the runner is not the daemon's")
	// Each name once: the decoder below takes the last of a name said
	// twice, and what read it before would have taken another.
	names := json.NewDecoder(bytes.NewReader(content))
	if opened, err := names.Token(); err != nil || opened != json.Delim('{') {
		return Action{}, unread
	}
	seen := map[string]bool{}
	for names.More() {
		name, err := names.Token()
		if err != nil {
			return Action{}, unread
		}
		// By its exact name alone: the decoder below takes a name in any
		// case for a field's, and another reader takes it for none.
		said, is := name.(string)
		if !is || seen[said] || !slices.Contains(actionNames, said) {
			return Action{}, unread
		}
		seen[said] = true
		var value json.RawMessage
		if err := names.Decode(&value); err != nil {
			return Action{}, unread
		}
	}
	var action Action
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&action); err != nil {
		return Action{}, unread
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Action{}, fmt.Errorf("%s holds more than a daemon writes", ActionFile)
	}
	return action, action.held()
}

// held returns why what an action's file names is not held to its root:
// what is made is made beneath it, what is cleared is beneath it, the
// root it is held to is a plain absolute directory, and a run of no
// tests ends by what a process can exit with.
func (a Action) held() error {
	for _, dir := range []string{a.Home, a.Temporary} {
		if !filepath.IsLocal(dir) {
			return fmt.Errorf("%s names its home or its temporary directory by what is not a directory beneath the root", ActionFile)
		}
	}
	if a.Root != "" && (!filepath.IsAbs(a.Root) || filepath.Clean(a.Root) != a.Root || a.Root == "/") {
		return fmt.Errorf("%s holds the action to a root that is no plain absolute directory", ActionFile)
	}
	for _, file := range a.Cleared {
		if !filepath.IsLocal(file) || filepath.Clean(file) != file || file == "." {
			return fmt.Errorf("%s clears what is not a file beneath the root", ActionFile)
		}
	}
	if a.NoTests < 0 || a.NoTests > 255 {
		return fmt.Errorf("%s says a run of no tests ends by what no process exits with", ActionFile)
	}
	return nil
}

// actionIn reads what an action's root says the confiner is told of it
// (ActionFile), and whether it says anything. It is a file any client of
// the grid may write, read before anything confines the action: it is
// opened through the root (os.OpenRoot), so that no link in it leads out
// of the root, is a file and no other thing, reached through no link, and
// is read to a limit.
func actionIn(root string) (Action, bool, error) {
	at, err := os.OpenRoot(root)
	if err != nil {
		return Action{}, false, fmt.Errorf("the action's root could not be opened to read %s: %w", ActionFile, cause(err))
	}
	defer at.Close()
	return ActionAt(at, ".")
}

// ActionAt reads what the root at dir, within at, says the confiner is
// told of it (ActionFile), as the confiner reads its own (actionIn): a
// file and no other thing, reached through no link, read to a limit,
// and whether it says anything. A services runner reads a program's
// prepared root by it.
func ActionAt(at *os.Root, dir string) (Action, bool, error) {
	file := path.Join(dir, ActionFile)
	// The directory it is in is no link either: a root follows a link
	// that stays within it, whatever it is asked.
	if info, err := at.Lstat(path.Dir(file)); errors.Is(err, fs.ErrNotExist) {
		return Action{}, false, nil
	} else if err != nil {
		return Action{}, false, fmt.Errorf("%s: %w", ActionFile, cause(err))
	} else if !info.IsDir() {
		return Action{}, false, fmt.Errorf("%s is reached through a link, or through what is no directory", ActionFile)
	}
	// Opened to wait on nothing and through no link: a pipe in its place
	// would hold a reader until someone wrote it, and is looked at, and
	// refused, before anything is read.
	opened, err := at.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Action{}, false, nil
	}
	if err != nil {
		return Action{}, false, fmt.Errorf("%s: %w", ActionFile, cause(err))
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Action{}, false, fmt.Errorf("%s is no file", ActionFile)
	}
	if named, err := at.Lstat(file); err != nil || !os.SameFile(named, info) {
		return Action{}, false, fmt.Errorf("%s is a link, or was put there as it was read", ActionFile)
	}
	content, err := io.ReadAll(io.LimitReader(opened, actionAtMost+1))
	if err != nil {
		return Action{}, false, fmt.Errorf("%s could not be read", ActionFile)
	}
	action, err := ReadAction(content)
	return action, true, err
}

// start finds the action's root, makes what the action keeps in it, sets
// the action's environment, confines it to its root (confineTo) and runs
// the command in its place. Around it is the runner sandbox it runs in,
// which holds its slot of the worker and nothing of another slot's.
func start(t told) error {
	a, err := prepare(t)
	if err != nil {
		return err
	}
	// Its temporary directory is its own, on the runner's filesystem: the
	// root is the worker's mount, which keeps no file's mode or owner, and
	// git, among others, refuses what it made there. It is held while the
	// action runs, and what an action killed before it could remove its
	// own left is removed first.
	sweep(temporaries, time.Now())
	if a.temporary, err = temporaryOf(a.heldTo); err != nil {
		return err
	}
	if a.held, err = hold(a.temporary); err != nil {
		a.leave()
		return err
	}
	a.environment = append(slices.DeleteFunc(a.environment, func(each string) bool { return strings.HasPrefix(each, "TMPDIR=") }), "TMPDIR="+a.temporary)
	// Or all of the directory of them, where that is its slot's alone
	// (PrivateTmp).
	writes := a.temporary
	if t.private {
		writes = temporaries
	}
	if err := confineTo(a.root, writes, t.sharedMemory); err != nil {
		a.leave()
		return err
	}
	// What its plugin will read of this run is this run's: whatever is
	// where its tool writes it is removed first, or nothing runs.
	if err := clearedBefore(a.root, a.cleared); err != nil {
		a.leave()
		return err
	}
	// Made once confined: a link the root holds where they are leads
	// nowhere it may not write.
	for _, dir := range a.made {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return supervise(a)
}

// supervise runs the action's command, confined as this thread is, as
// its child, and ends with it: its exit status, or 128 and the number of
// the signal that ended it, and 0 for an exit status its action says is a
// run of no test (Action.NoTests, marked). It is a subreaper (PR_SET_CHILD_SUBREAPER): whatever the command
// starts stays beneath it, whatever its parent does, is reaped as it
// ends while the command runs (awaited), and once the command has ended
// every process it left is killed, until none is.
// A runner sandbox runs one action after another: nothing of one is
// left running into the next.
func supervise(a prepared) error {
	if _, _, e := syscall.Syscall6(prctl[runtime.GOARCH], prSetChildSubreaper, 1, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("keeping what the action starts beneath it: %w", e)
	}
	// This program stays dumpable: OpenShell knows a connection by what
	// opened it and its ancestors, read through /proc, and refuses one
	// whose ancestor it cannot read. What the command could do to this
	// program through /proc is the kernel's ptrace rules' to refuse.
	// What the runner asks of the action, it asks of its command: watched
	// for before the command starts, so that none is missed meanwhile.
	asked := make(chan os.Signal, 8)
	signal.Notify(asked, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	// The command is started with its input and its two outputs, and
	// no other descriptor: whatever else this program was started with,
	// as the file a runner starts it by, or opened since, is closed as
	// the command is started (close_range, marking each close-on-exec:
	// Linux 5.11), and where that cannot be asked nothing is run.
	if _, _, e := syscall.Syscall(closeRange, 3, math.MaxUint32, closeRangeCloexec); e != 0 {
		a.leave()
		return fmt.Errorf("keeping from the action the descriptors this program holds: %w", e)
	}
	attr := &syscall.ProcAttr{Env: a.environment, Files: []uintptr{0, 1, 2}}
	child, err := syscall.ForkExec(a.program, a.command, attr)
	if errors.Is(err, syscall.ENOEXEC) {
		// A file of commands with no #! line is run by the shell, as a
		// shell runs one it is told to run.
		child, err = syscall.ForkExec("/bin/sh", append([]string{"sh", "--", a.program}, a.command[1:]...), attr)
	}
	if err != nil {
		a.leave()
		return fmt.Errorf("%s: %w", a.program, err)
	}
	// The command is signalled by a descriptor of its own (pidfd, Linux
	// 5.3), and not by its number alone: once it is reaped its number
	// may be another process's, and a signal asked for then reaches
	// none. Where the descriptor cannot be had, or is refused a signal,
	// its number is signalled, as before.
	pidfd, _, opened := syscall.Syscall(pidfdOpen, uintptr(child), 0, 0)
	forwarded := make(chan struct{})
	go func() {
		defer close(forwarded)
		for sig := range asked {
			if opened == 0 {
				_, _, e := syscall.Syscall6(pidfdSendSignal, pidfd, uintptr(sig.(syscall.Signal)), 0, 0, 0, 0)
				if e == 0 || e == syscall.ESRCH {
					continue
				}
			}
			_ = syscall.Kill(child, sig.(syscall.Signal))
		}
	}()
	status, err := awaited(child)
	// Nothing is forwarded once it has ended: no more is asked once
	// Stop returns, and what was asked before is forwarded first.
	signal.Stop(asked)
	close(asked)
	<-forwarded
	if opened == 0 {
		_ = syscall.Close(int(pidfd))
	}
	if err != nil {
		return err
	}
	reap()
	// Nothing it started is left to use its temporary directory.
	a.leave()
	// A command a signal ended ends the action as a shell says one did:
	// 128 and the signal's number. Raised again here, the signal would
	// meet the Go runtime's own handling of it.
	if status.Signaled() {
		os.Exit(128 + int(status.Signal()))
	}
	os.Exit(marked(a.root, a.noTests, status.ExitStatus()))
	return nil
}

// awaited waits until the command has ended, and is its status. Every
// other process that ends beneath this program meanwhile, one that fell
// to it when its parent ended, is reaped as it ends, as an init reaps
// one (Bazel's linux-sandbox-pid1.cc, WaitForChild): it is then gone,
// and not a zombie of this program's that a command waiting until a
// process or a group is gone (kill, 0, until ESRCH) waits on for ever.
// The status is the command's alone, whichever ends first, and only
// once it has ended: a status that says it stopped is not its end.
// Nothing else of this program starts a process while the command runs,
// whose end this would take from it.
func awaited(command int) (syscall.WaitStatus, error) {
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if pid == command && (status.Exited() || status.Signaled()) {
			return status, nil
		}
	}
}

// marked says, at IdleMark beneath the root, that the command ended by the
// code by which a test's runner ends a run of no tests (noTests), and
// returns 0 for it; for any other code it returns the code. Whatever the command
// left at the mark is removed first, so that a mark there after the
// command was made here; and a link the command left in place of the
// mark's directory is removed too, wherever it leads, within the root or
// out of it, so that the mark is written in a directory of the root's
// own. Both go through the root (os.OpenRoot), so nothing is followed out
// of it. What the command left that cannot be removed is said, and the
// action does not end 0: a pass would be read by the mark it left. Where
// the mark cannot be written, the code is returned as it is, which the
// daemon still reads as idle, and the grid keeps nothing of.
func marked(root string, noTests, code int) int {
	if noTests == 0 {
		return code
	}
	at, err := os.OpenRoot(root)
	if err != nil {
		return failed(code, fmt.Errorf("the action's root could not be opened, and nothing at %s was looked at: %w", IdleMark, err))
	}
	defer at.Close()
	if err := cleared(at); err != nil {
		return failed(code, fmt.Errorf("what the command left at %s could not be removed: %w", IdleMark, err))
	}
	if code == 0 || code != noTests {
		return code
	}
	if err := written(at, code); err != nil {
		fmt.Fprintf(os.Stderr, "frontseat-confine: the command ended %d, a run of no test, and the mark at %s could not be made, so the action ends %d and is not kept: %v\n", code, IdleMark, code, err)
		return code
	}
	return 0
}

// written makes the mark, in a directory of the root's own (cleared
// removed whatever else was there), saying the code; a mark half made is
// removed.
func written(at *os.Root, code int) error {
	if err := at.Mkdir(path.Dir(IdleMark), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	mark, err := at.OpenFile(IdleMark, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = mark.WriteString(strconv.Itoa(code))
	if err = errors.Join(err, mark.Close()); err != nil {
		_ = at.Remove(IdleMark)
	}
	return err
}

// cleared removes what the command left at IdleMark, and its directory
// where that is no directory: a link, to anywhere, or a file.
func cleared(at *os.Root) error {
	dir := path.Dir(IdleMark)
	info, err := at.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.IsDir():
		return at.Remove(dir)
	}
	return at.RemoveAll(IdleMark)
}

// clearedBefore removes, beneath the root, whatever is at each of the
// files its action names (Action.Cleared) before the command runs: a file, a
// directory whole, or a link, which is not followed. It goes through the
// root (os.OpenRoot), so a link in place of a directory above the file is
// not followed out of it, and is said. What cannot be removed is said.
func clearedBefore(root string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	at, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("the action's root could not be opened to clear what it reports into: %w", err)
	}
	defer at.Close()
	for _, file := range files {
		if err := at.RemoveAll(file); err != nil {
			return fmt.Errorf("what is at %s, where the action reports, could not be removed, and nothing is run: %w", file, err)
		}
	}
	return nil
}

// failed says on standard error why it is not known that nothing the
// command left is at IdleMark, and returns the code the action ends by:
// the command's, where it is not 0, and 1 where it is, since a pass would
// be read by what may be there.
func failed(code int, why error) int {
	ends := code
	if code == 0 {
		ends = 1
	}
	fmt.Fprintf(os.Stderr, "frontseat-confine: %v; the command ended %d, and the action ends %d\n", why, code, ends)
	return ends
}

// reap kills every child this process has, and each that becomes its
// child as its parent ends, until it has none: what the action left.
func reap() {
	self := os.Getpid()
	for {
		for _, pid := range childrenOf(self) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if _, err := syscall.Wait4(-1, nil, 0, nil); errors.Is(err, syscall.ECHILD) {
			return
		}
	}
}

// childrenOf is the living processes whose parent is the one given.
func childrenOf(parent int) []int {
	listed, _ := processes()
	var out []int
	for _, each := range listed {
		if each.parent == parent {
			out = append(out, each.pid)
		}
	}
	return out
}

// SignalGroup sends a signal to a process group: every process of it that
// has not left it. A sandbox may refuse a signal to a group: OpenShell's
// filter of a workload's calls refuses kill with a negative pid, in a
// workspace's sandbox and a runner's alike. Each living process of the
// group is then signalled by itself, as the system lists them; and a kill
// is sent again until none is left, since one may start another
// meanwhile. A group that is gone is no error.
func SignalGroup(group int, signal syscall.Signal) error {
	refused := killGroup(group, signal)
	if refused == nil || errors.Is(refused, syscall.ESRCH) {
		return nil
	}
	// Each process is signalled once, known by its number and when it
	// started, which no process that takes the number later shares: one
	// killed may take a while to end, and is not killed again meanwhile.
	signalled := map[[2]int]bool{}
	for {
		listed, err := processes()
		if err != nil {
			return fmt.Errorf("the group could not be signalled (%v), nor its processes listed: %w", refused, err)
		}
		more := 0
		for _, each := range listed {
			if each.group != group || signalled[[2]int{each.pid, each.started}] {
				continue
			}
			signalled[[2]int{each.pid, each.started}] = true
			more++
			if err := syscall.Kill(each.pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("the process %d of the group could not be signalled: %w", each.pid, err)
			}
		}
		if more == 0 || signal != syscall.SIGKILL {
			return nil
		}
	}
}

// killGroup signals a process group as the system is asked to; a test
// of this package refuses it, as OpenShell does.
var killGroup = func(group int, signal syscall.Signal) error { return syscall.Kill(-group, signal) }

// process is a living process as /proc lists it.
type process struct{ pid, parent, group, started int }

// processes is every living process /proc lists: one that has ended and
// not been reaped (a zombie) is no longer anyone's to signal.
func processes() ([]process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []process
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			// It ended while it was being looked at.
			continue
		}
		if state, parent, group, started, ok := statOf(stat); ok && state != 'Z' {
			out = append(out, process{pid: pid, parent: parent, group: group, started: started})
		}
	}
	return out, nil
}

// statOf reads a process's state, parent, group and when it started (in
// clock ticks since the system booted) from its stat: "pid (name) state
// ppid pgrp session tty tpgid flags minflt cminflt majflt cmajflt utime
// stime cutime cstime priority nice threads itrealvalue starttime ...",
// the name ending at the last ")", whatever it holds.
func statOf(stat []byte) (state byte, parent, group, started int, ok bool) {
	at := bytes.LastIndexByte(stat, ')')
	if at < 0 {
		return 0, 0, 0, 0, false
	}
	fields := strings.Fields(string(stat[at+1:]))
	if len(fields) < 20 || len(fields[0]) != 1 {
		return 0, 0, 0, 0, false
	}
	var err error
	if parent, err = strconv.Atoi(fields[1]); err != nil {
		return 0, 0, 0, 0, false
	}
	if group, err = strconv.Atoi(fields[2]); err != nil {
		return 0, 0, 0, 0, false
	}
	if started, err = strconv.Atoi(fields[19]); err != nil {
		return 0, 0, 0, 0, false
	}
	return fields[0][0], parent, group, started, true
}

// prepared is an action ready to run: its root, its program as found, its
// command and its environment.
type prepared struct {
	root, program string
	// heldTo is the root the action is held to, or empty.
	heldTo      string
	command     []string
	environment []string
	// made are the directories the action keeps, made in its root once
	// it is confined.
	made []string
	// temporary is the action's own temporary directory, beside the
	// root, and held the hold on it while the action runs.
	temporary string
	held      *os.File
	// noTests is the code by which its runner ends a run of no tests.
	noTests int
	// cleared are the files removed before it runs.
	cleared []string
}

// leave empties the action's temporary directory and lets go of it.
// What it holds goes now; the directory itself is the next action's to
// sweep (sweep), before it is confined: once confined, the action may
// remove nothing of the directory it is in.
func (a prepared) leave() {
	// Its own to delete: what is in the directory this confiner made
	// for its one action, and holds.
	if a.temporary != "" {
		if entries, err := os.ReadDir(a.temporary); err == nil {
			for _, entry := range entries {
				_ = os.RemoveAll(filepath.Join(a.temporary, entry.Name()))
			}
		}
	}
	if a.held != nil {
		_ = a.held.Close()
	}
}

// prepare finds the action's root, as the runner told it and as where
// the command runs leads to it, reads what its root says of it
// (ActionFile), and works out the action's environment and its
// program. Its environment is the request's, as the confiner is told it,
// and then, where the root says, its home, its temporary directory and
// what the file says: the confiner's own, which the runner starts it
// with none of, is no part of it.
func prepare(t told) (prepared, error) {
	// Where it runs, as the system says, never as the environment does:
	// os.Getwd takes $PWD where it names the same directory, by whatever
	// way, and the way up is taken from it.
	here, err := syscall.Getwd()
	if err != nil {
		return prepared{}, err
	}
	return prepareAt(t, here)
}

func prepareAt(t told, here string) (prepared, error) {
	root := filepath.Join(here, t.up)
	if root != t.root {
		return prepared{}, errors.New("the way up from where the command runs leads elsewhere than the root the confiner is told: it is not run")
	}
	action, said, err := actionIn(root)
	if err != nil {
		return prepared{}, err
	}
	if t.program && !said {
		return prepared{}, fmt.Errorf("a service's program is prepared, and its root says nothing of it at %s: it is not run", ActionFile)
	}
	// An action held to a root runs there alone: its key says the root,
	// and what it was made at is what the key says.
	if action.Root != "" && root != action.Root {
		return prepared{}, errors.New("the action is held to a root its key says, and it is not there: it is not run")
	}
	if action.SayRoot {
		if _, err := fmt.Fprintln(os.Stdout, root); err != nil {
			return prepared{}, err
		}
	}
	env := environment{}
	for _, each := range t.environment {
		name, value, _ := strings.Cut(each, "=")
		env.set(name, value)
	}
	var made []string
	if said {
		env.set("HOME", filepath.Join(root, action.Home))
		env.set("TMPDIR", filepath.Join(root, action.Temporary))
		for _, each := range action.Environment {
			if each.Parts == nil {
				env.unset(each.Name)
				continue
			}
			env.set(each.Name, strings.Join(each.Parts, root))
		}
		made = []string{filepath.Join(root, action.Home), filepath.Join(root, action.Temporary)}
	}
	// Where the command runs, as the shell that ran it said: whatever the
	// environment said of it before.
	env.set("PWD", here)
	command := t.command
	word := command[0]
	if t.program && strings.HasPrefix(word, "~/") {
		word = filepath.Join(env.get("HOME"), strings.TrimPrefix(word, "~/"))
	}
	program, err := find(word, env.get("PATH"))
	if err != nil {
		return prepared{}, err
	}
	if t.program {
		if !filepath.IsAbs(program) {
			program = filepath.Join(here, program)
		}
		plain, err := filepath.EvalSymlinks(program)
		if err != nil {
			return prepared{}, err
		}
		plain, err = filepath.Abs(plain)
		if err != nil {
			return prepared{}, err
		}
		base, err := filepath.EvalSymlinks(root)
		if err != nil {
			return prepared{}, err
		}
		what := "prepared input"
		if !strings.Contains(command[0], "/") {
			base, what = filepath.Join(base, MiseInstalls), "prepared tool"
		}
		rel, err := filepath.Rel(base, plain)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return prepared{}, fmt.Errorf("a service program is not a %s", what)
		}
		program = plain
	}
	return prepared{root: root, heldTo: action.Root, program: program, command: command, environment: env.list(),
		made: made, noTests: action.NoTests, cleared: action.Cleared}, nil
}

// landlockLeast is the least version of Landlock an action is confined
// by, the third, of Linux 6.2: the first that restricts truncating a
// file. Beneath it (5.13 to 6.1) an action could empty any file outside
// its root that the system's permissions let its user write, though it
// could not open it to write: a write outside its root.
const landlockLeast = 3

// landlockAsked are the versions of Landlock whose rules the confiner
// asks for where the kernel has them: the third (truncating), the fifth
// (an ioctl on a device), the sixth (scoping signals and abstract
// sockets) and the ninth (a socket reached by its path). Two kernels
// whose versions reach the same of these confine an action alike.
var landlockAsked = []int{landlockLeast, 5, 6, 9}

// rulesOf is what an action's Landlock rules handle and scope, for the
// version the kernel said it has (and the error it said it with); or why
// the action is not run there: a kernel of no Landlock, one started
// with Landlock left out of its security modules (lsm=), and one older
// than landlockLeast, each by name.
func rulesOf(abi uintptr, e syscall.Errno) (handled, scoped uint64, err error) {
	if e == syscall.EOPNOTSUPP {
		return 0, 0, fmt.Errorf("the kernel has Landlock, which confines an action, and was started without it (%v): it is not among the security modules its command line names (lsm=), and the action is not run", e)
	}
	if e != 0 || abi < 1 {
		return 0, 0, fmt.Errorf("the kernel has no Landlock (%v), which confines an action: it is not run", e)
	}
	if abi < landlockLeast {
		return 0, 0, fmt.Errorf("the kernel's Landlock is older than Frontseat confines an action with (version %d, where truncating a file outside the action's root is not restricted; the least is version %d, of Linux 6.2): it is not run", abi, landlockLeast)
	}
	// Version 1, execute to make a symbolic link; 2, to refer; 3, to
	// truncate.
	handled = uint64(1<<13-1) | accessRefer | accessTruncate
	if abi >= 5 {
		handled |= accessIoctlDev
	}
	if abi >= 9 {
		// A socket is reached by its path in the root alone: not the
		// runner's, in the slot, which runs what it is sent unconfined.
		handled |= accessResolveUnix
	}
	if abi >= 6 {
		scoped = scopeAbstractUnixSocket | scopeSignal
	}
	return handled, scoped, nil
}

// Landlock is the version of Landlock an action is confined by on this
// kernel: of the versions whose rules the confiner asks for
// (landlockAsked), the highest the kernel has; or why an action is not
// run here. What an action is given says it, so
// that two kernels that confine an action otherwise give it otherwise.
func Landlock() (int, error) {
	if _, known := prctl[runtime.GOARCH]; runtime.GOOS != "linux" || !known {
		return 0, errors.New("an action is confined by Landlock, which is Linux's on arm64 and amd64: it is run there alone")
	}
	abi, _, e := syscall.Syscall(landlockCreateRuleset, 0, 0, landlockVersion)
	if _, _, err := rulesOf(abi, e); err != nil {
		return 0, err
	}
	version := 0
	for _, each := range landlockAsked {
		if uintptr(each) <= abi {
			version = each
		}
	}
	return version, nil
}

// confineTo confines what this thread runs from now on, and what it
// becomes (exec), to the action's root, by Landlock: it may read and run
// what the system holds, write its root and the devices that keep nothing,
// and nothing else; it reaches a socket by its path in its root alone,
// where the kernel says so (ABI 9: Linux 7.1), and not the runner's, which
// runs what it is sent unconfined; and it asks that the action not
// signal, nor reach by an abstract socket, a process outside what it runs
// (ABI 6), which holds in a plain container and was measured not to
// inside an OpenShell sandbox, where nothing then holds it. A runner
// sandbox runs one action after another, each sharing the sandbox's user
// and its slot: so no action writes the slot, where the next action's
// directory and the runner's socket are, nor what another left. Landlock
// needs no privilege and makes no namespace, so it holds inside an
// OpenShell sandbox, which refuses one made in it. Where the kernel has no
// Landlock, the action is not run.
//
// Landlock holds the thread that asks for it, and what it becomes: the
// thread is locked, and the program execs on it. What reaches the network
// is the runner sandbox's to say (an offline slot reaches nothing); a rule
// of Landlock's names ports, and would take the loopback a test serves
// itself on with the rest.
func confineTo(root, temporary string, sharedMemory bool) error {
	top, below, _ := strings.Cut(strings.TrimPrefix(root, "/"), "/")
	if top == "" || below == "" {
		return fmt.Errorf("an action's root is %s: below a directory of the system's, never one itself", root)
	}
	if _, known := prctl[runtime.GOARCH]; runtime.GOOS != "linux" || !known {
		return errors.New("an action is confined by Landlock, which is Linux's on arm64 and amd64: it is run there alone")
	}
	runtime.LockOSThread()
	abi, _, e := syscall.Syscall(landlockCreateRuleset, 0, 0, landlockVersion)
	handled, scoped, err := rulesOf(abi, e)
	if err != nil {
		return err
	}
	attr := rulesetAttr{handledFS: handled, scoped: scoped}
	size := unsafe.Sizeof(attr)
	if scoped == 0 {
		// The kernel reads as much of the attribute as it knows of.
		size = unsafe.Offsetof(attr.scoped)
	}
	ruleset, _, e := syscall.Syscall(landlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), size, 0)
	if e != 0 {
		return fmt.Errorf("making the action's Landlock rules: %w", e)
	}
	defer syscall.Close(int(ruleset))
	device := (accessWriteFile | accessReadFile | accessTruncate | accessIoctlDev) & handled
	// What the system holds is read and run: the slot too, which holds
	// nothing of another action's, and whose runner socket is root's
	// alone (the pool). A sandbox may list no directory OpenShell's policy
	// does not name, so the system's directories cannot be named here one
	// by one.
	if err := allow(ruleset, "/", (accessExecute|accessReadFile|accessReadDir)&handled); err != nil {
		return err
	}
	// What the runner keeps the command's output in, beside the root
	// (its stdout and stderr files), is written as the command writes
	// its output: through /dev/stdout, which leads there.
	output := (accessWriteFile | accessTruncate) & handled
	for _, rule := range []struct {
		path    string
		allowed uint64
	}{
		{"/dev/null", device},
		{"/dev/zero", device},
		{"/dev/full", device},
		{filepath.Join(filepath.Dir(root), "stdout"), output},
		{filepath.Join(filepath.Dir(root), "stderr"), output},
	} {
		if err := allow(ruleset, rule.path, rule.allowed); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if sharedMemory {
		// Only regular shared memory objects. No executable, device,
		// socket, link or cross-directory rename rights are needed.
		const removeFile = 1 << 5
		const makeReg = 1 << 8
		if err := allow(ruleset, SharedMemory, (accessReadFile|accessWriteFile|accessReadDir|accessTruncate|removeFile|makeReg)&handled); err != nil {
			return err
		}
	}
	// Its own temporary directory, beside the root, is written as the
	// root is.
	if err := allow(ruleset, temporary, handled); err != nil {
		return err
	}
	if err := allow(ruleset, root, handled); err != nil {
		return err
	}
	// What becomes root by what it runs gains nothing: Landlock is asked
	// for by a process that may not.
	if _, _, e := syscall.Syscall6(prctl[runtime.GOARCH], prSetNoNewPrivs, 1, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("refusing the action new privileges: %w", e)
	}
	if _, _, e := syscall.Syscall(landlockRestrictSelf, ruleset, 0, 0); e != 0 {
		return fmt.Errorf("confining the action: %w", e)
	}
	return nil
}

// allow lets what is beneath a path be reached as allowed.
func allow(ruleset uintptr, path string, allowed uint64) error {
	opened, err := os.OpenFile(path, os.O_RDONLY|syscall.O_CLOEXEC|oPath, 0)
	if err != nil {
		return err
	}
	defer opened.Close()
	beneath := pathBeneath{allowed: allowed, parent: int32(opened.Fd())}
	if _, _, e := syscall.Syscall6(landlockAddRule, ruleset, ruleBeneath, uintptr(unsafe.Pointer(&beneath)), 0, 0, 0); e != 0 {
		return fmt.Errorf("letting the action reach %s: %w", path, e)
	}
	return nil
}

// Landlock's calls, rights and attributes (linux/landlock.h), and what of
// the kernel it needs beside, by their numbers, which are the same on
// arm64 and amd64.
const (
	landlockCreateRuleset = 444
	landlockAddRule       = 445
	landlockRestrictSelf  = 446
	landlockVersion       = 1
	ruleBeneath           = 1
	prSetNoNewPrivs       = 38
	prSetChildSubreaper   = 36
	closeRange            = 436
	closeRangeCloexec     = 1 << 2
	pidfdOpen             = 434
	pidfdSendSignal       = 424

	accessExecute   = 1 << 0
	accessWriteFile = 1 << 1
	accessReadFile  = 1 << 2
	accessReadDir   = 1 << 3
	accessRefer     = 1 << 13
	accessTruncate  = 1 << 14
	accessIoctlDev  = 1 << 15
	// accessResolveUnix is a connection to a socket by its path (ABI 9).
	accessResolveUnix = 1 << 16

	scopeAbstractUnixSocket = 1 << 0
	scopeSignal             = 1 << 1
)

// prctl is the number of prctl(2), which differs between the two.
var prctl = map[string]uintptr{"amd64": 157, "arm64": 167}

type rulesetAttr struct {
	handledFS, handledNet, scoped uint64
}

// pathBeneath is packed as the kernel's is: eight bytes and four.
type pathBeneath struct {
	allowed uint64
	parent  int32
	_       [4]byte
}

// find is the program a command's first word names, as a shell finds
// it: a word with a slash in it is a path, and any other is looked for
// in each directory of the path, an empty one being where it runs.
func find(word, path string) (string, error) {
	if word == "" {
		return "", errors.New("the command names no program")
	}
	if strings.Contains(word, "/") {
		return word, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, word)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", &fs.PathError{Op: "find", Path: word, Err: fs.ErrNotExist}
}

// environment is an environment as name=value, in the order it was set.
type environment []string

func (e *environment) at(name string) int {
	for i, each := range *e {
		if n, _, _ := strings.Cut(each, "="); n == name {
			return i
		}
	}
	return -1
}

func (e *environment) get(name string) string {
	if i := e.at(name); i >= 0 {
		_, value, _ := strings.Cut((*e)[i], "=")
		return value
	}
	return ""
}

func (e *environment) set(name, value string) {
	if i := e.at(name); i >= 0 {
		(*e)[i] = name + "=" + value
		return
	}
	*e = append(*e, name+"="+value)
}

func (e *environment) unset(name string) {
	if i := e.at(name); i >= 0 {
		*e = append((*e)[:i], (*e)[i+1:]...)
	}
}

func (e *environment) list() []string { return *e }

// Temporaries is where an action's own temporary directory is made: the
// runner sandbox's own filesystem, at a place fixed here, never one an
// environment names, since what the action is given is the request's,
// which any client of the grid may write.
const Temporaries = "/tmp"

// temporaries is where this program makes them: Temporaries, but where
// this package's own tests run it inside an action, whose confinement
// keeps it from Temporaries. Nothing but a test of this package sets it,
// from within that test's program; nothing an action is given does.
var temporaries = Temporaries

// TemporaryPrefix names an action's temporary directory: the confiner
// makes every directory so named, and nothing else does.
const TemporaryPrefix = "frontseat-confine-"

// RootTemporary is the temporary directory of every action held to a
// root (Action.Root): one fixed directory of each worker, so that a value
// that names it is the same wherever the action runs. It is named as
// every action's temporary directory is, so what clears those between two
// actions (Clear) empties it too; a runner runs one action at a time.
const RootTemporary = Temporaries + "/" + TemporaryPrefix + "root"

// temporaryOf makes an action's temporary directory: one of its own, or,
// for an action held to a root, the fixed one (RootTemporary), which
// must be empty, as what ran before left it: one that is not is another
// action's, and the action is not run.
func temporaryOf(heldTo string) (string, error) {
	if heldTo == "" {
		return os.MkdirTemp(temporaries, TemporaryPrefix)
	}
	at := filepath.Join(temporaries, TemporaryPrefix+"root")
	if err := os.Mkdir(at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(at)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s, the temporary directory of an action held to a root, is no directory: it is not run", at)
	}
	entries, err := os.ReadDir(at)
	if err != nil {
		return "", err
	}
	if len(entries) > 0 {
		return "", fmt.Errorf("%s, the temporary directory of an action held to a root, holds what another action left: it is not run", at)
	}
	return at, nil
}

// fresh is how long after it was made an action's temporary directory
// is left alone whether or not it is held: what made it may not have
// taken hold of it yet.
const fresh = time.Minute

// hold takes hold of an action's temporary directory, for as long as the
// file it returns is open.
func hold(dir string) (*os.File, error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("holding %s: %w", dir, err)
	}
	return file, nil
}

// sweep removes the temporary directories of actions that ended without
// removing them, as one killed does. They are its own to remove: each
// was made by a confiner, as an action's own, and one that no running
// action holds, and that is not just made, is no running action's.
func sweep(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), TemporaryPrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) < fresh {
			continue
		}
		at := filepath.Join(dir, entry.Name())
		held, err := hold(at)
		if err != nil {
			continue
		}
		_ = os.RemoveAll(at)
		_ = held.Close()
	}
}

// Clear removes every action's temporary directory in dir, whatever its
// age and whether or not it is held, and, where whole, everything else in
// dir too, the directory itself left: what runs actions one at a time
// clears them between two (the runner), so that nothing one action left,
// killed before it could empty its own, is read by the next. They are
// its caller's to delete: each is named as a confiner names an action's
// own, in the directory the caller's actions alone are given theirs in;
// and where that directory is the caller's slot's alone, whose actions
// write all of it (PrivateTmp), whatever is in it is an action's. A link
// is removed, never followed. What it could not remove is an error that
// names the directory: the next action would read it, the fixed one of
// an action held to a root (RootTemporary) above all, and is not to be
// run.
func Clear(dir string, whole bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("clearing %s: %w", dir, err)
	}
	var kept error
	for _, entry := range entries {
		if whole || strings.HasPrefix(entry.Name(), TemporaryPrefix) {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil && kept == nil {
				kept = fmt.Errorf("%s holds what an action left, which could not be removed: %w", dir, cause(err))
			}
		}
	}
	return kept
}

// cause is why the system refused a path, without the path, which the
// error that carries it names otherwise.
func cause(err error) error {
	var at *fs.PathError
	if errors.As(err, &at) {
		return at.Err
	}
	return err
}

// ClearReports removes stale reports before a local action starts.
func (a Action) ClearReports(root string) error { return clearedBefore(root, a.Cleared) }

// MarkNoTests applies the same exit and report convention on a local runner.
func (a Action) MarkNoTests(root string, code int) int { return marked(root, a.NoTests, code) }
