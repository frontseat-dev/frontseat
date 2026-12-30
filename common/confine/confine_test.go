package confine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary is frontseat-confine where a test runs it so: what it
// does is what the program does, without building it.
func TestMain(m *testing.M) {
	// Run as an action's command, it connects to the socket named, and
	// says whether it could.
	if at := os.Getenv("FRONTSEAT_ACTION_CONNECT"); at != "" && os.Getenv("FRONTSEAT_ACTION_TEST") == "" {
		c, err := net.Dial("unix", at)
		if err != nil {
			fmt.Println("refused")
			os.Exit(0)
		}
		c.Close()
		fmt.Println("connected")
		os.Exit(0)
	}
	if role := os.Getenv("FRONTSEAT_ACTION_GROUP"); role != "" && os.Getenv("FRONTSEAT_ACTION_TEST") == "" {
		grouped(role, os.Getenv("FRONTSEAT_ACTION_GRANDCHILD"))
	}
	if os.Getenv("FRONTSEAT_ACTION_TEST") == "1" {
		// What the test's harness tells the program of itself, and not
		// what a runner tells the confiner: taken out before it runs, as
		// a runner starts it with nothing.
		temporaries = os.Getenv("FRONTSEAT_ACTION_TEST_TEMPORARIES")
		os.Clearenv()
		Run()
	}
	// The actions these tests run make their temporary directories in a
	// directory of this test's own: run as an action itself, as on the
	// grid, a test may write nothing else of Temporaries.
	own, err := os.MkdirTemp("", "temporaries")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	temporaries = own
	code := m.Run()
	os.RemoveAll(own)
	os.Exit(code)
}

func encoded(t *testing.T, action Action) string {
	t.Helper()
	out, err := Encode(action)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func valid() Action {
	return Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp"}
}

// What it is told is read before anything confines it, from a file any
// client of the grid may write: one that names what it does not read,
// one that names a name twice or in another case, one with more after
// it, one larger than a daemon writes, or one that would make a
// directory anywhere but beneath the root, is refused. The control is
// the file the daemon writes.
func TestAnActionFileThatIsNotWhatTheDaemonWritesIsRefused(t *testing.T) {
	if _, err := ReadAction([]byte(encoded(t, valid()))); err != nil {
		t.Fatalf("the daemon's file is refused: %v", err)
	}
	for way, given := range map[string]string{
		"naming what it reads not": strings.Replace(encoded(t, valid()), `{`, `{"shell":"rm -rf /",`, 1),
		"naming a name twice":      strings.Replace(encoded(t, valid()), `{`, `{"home":"elsewhere",`, 1),
		"naming a name otherwise":  strings.Replace(encoded(t, valid()), `"home"`, `"Home"`, 1),
		"with more after it":       encoded(t, valid()) + `{}`,
		"larger than it may be":    strings.Replace(encoded(t, valid()), `{`, `{"cleared":["`+strings.Repeat("a", actionAtMost)+`"],`, 1),
		"not an object":            "echo hello",
		"empty":                    "",
	} {
		if _, err := ReadAction([]byte(given)); err == nil {
			t.Errorf("a file %s is read", way)
		}
	}
	for _, dir := range []string{"", "..", "../x", "/tmp", "a/../../b"} {
		home := valid()
		home.Home = dir
		temporary := valid()
		temporary.Temporary = dir
		for _, action := range []Action{home, temporary} {
			content, _ := json.Marshal(action)
			if _, err := ReadAction(content); err == nil {
				t.Errorf("a file that makes %q is read", dir)
			}
		}
	}
	for _, root := range []string{"slot/root", "/", "/slot/../root", "/slot/root/"} {
		held := valid()
		held.Root = root
		content, _ := json.Marshal(held)
		if _, err := ReadAction(content); err == nil {
			t.Errorf("a file held to the root %q is read", root)
		}
	}
	held := valid()
	held.Root = "/slot/build/action/root"
	if _, err := ReadAction([]byte(encoded(t, held))); err != nil {
		t.Errorf("the control: a file held to a plain absolute root is refused: %v", err)
	}
}

// What the confiner is told on its command line is the root, a way up
// to it that is up and nothing else, the request's variables and its own
// options, and a command after --: a way up that goes down or anywhere
// at all, a root that is no plain absolute directory, a word that is
// neither a variable nor an option, and no command are refused before
// anything is made. The control is a way up, which makes the action's
// home in the root.
func TestTheWayUpToTheRootGoesUpAlone(t *testing.T) {
	file := encoded(t, valid())
	for _, up := range []string{"", "x", "../x", "..//..", "/", "./x", "../../etc"} {
		dir := t.TempDir()
		t.Chdir(dir)
		err := Main([]string{"run", dir, up, "--", "/bin/true"})
		if err == nil || !strings.Contains(err.Error(), "the way up") {
			t.Errorf("the way up %q was taken: %v", up, err)
		}
		if made, _ := os.ReadDir(dir); len(made) > 0 {
			t.Errorf("the way up %q made something before it was refused", up)
		}
	}
	dir := t.TempDir()
	t.Chdir(dir)
	for way, told := range map[string][]string{
		"no run":                    {dir, ".", "--", "/bin/true"},
		"a root that is relative":   {"run", "slot/root", ".", "--", "/bin/true"},
		"a root that is unclean":    {"run", dir + "/", ".", "--", "/bin/true"},
		"a root that is the system": {"run", "/", ".", "--", "/bin/true"},
		"a word that is neither":    {"run", dir, ".", "--options", "--", "/bin/true"},
		"a variable of no name":     {"run", dir, ".", "=x", "--", "/bin/true"},
		"no command":                {"run", dir, ".", "A=1", "--"},
		"no --":                     {"run", dir, ".", "/bin/true"},
	} {
		if err := Main(told); err == nil {
			t.Errorf("a command line with %s was taken", way)
		}
	}
	for _, up := range []string{".", "..", "../.."} {
		root := filepath.Join(t.TempDir(), "a", "b")
		here := filepath.Join(root, "c", "d")
		if err := os.MkdirAll(here, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(here)
		a, err := preparing(t, file, up, nil, "/usr/bin/true")
		if err != nil {
			t.Errorf("the way up %q was refused: %v", up, err)
		}
		real, err := filepath.EvalSymlinks(here)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(real, up, ".frontseat", "home"); !slices.Contains(a.made, want) {
			t.Errorf("the way up %q makes %q, not a home in the root", up, a.made)
		}
	}
}

// The root the confiner is told is where the way up from where it runs
// leads, or nothing runs: a runner finds both, and a confiner told a root
// it is not beneath runs nothing there. The control is the root it is
// beneath.
func TestARootTheCommandIsNotBeneathIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	if _, err := prepare(told{root: filepath.Join(root, "elsewhere"), up: ".", command: []string{"/usr/bin/true"}}); err == nil {
		t.Error("a confiner told a root it is not beneath prepared its action")
	}
	if _, err := prepare(told{root: root, up: ".", command: []string{"/usr/bin/true"}}); err != nil {
		t.Errorf("the control: a confiner told the root it is in refused it: %v", err)
	}
}

// preparing prepares an action as the confiner told the root where it
// runs leads up to, the variables of the request and a command does,
// with an action file in its root that holds what is given, or none
// where nothing is.
func preparing(t *testing.T, file, up string, environment []string, command ...string) (prepared, error) {
	t.Helper()
	here, err := syscall.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(here, up)
	if file != "" {
		toldIn(t, root, file)
	}
	return prepare(told{root: root, up: up, environment: environment, command: command})
}

// toldIn writes an action's file in its root.
func toldIn(t *testing.T, root, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(ActionFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ActionFile), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
}

// It runs the command with the environment it is told, in the order it
// is told it: what the request gives, then its home and temporary
// directory beneath the root, then what its file says, each value
// joined by the root where it was cut, a name unset where it is told so,
// a later one replacing an earlier. What the confiner itself was started
// with is no part of it. What a value holds is never read by a shell.
func TestTheCommandRunsWithTheEnvironmentItIsTold(t *testing.T) {
	// The root as the program finds it, from where it runs: a temporary
	// directory may be reached through a link.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	action := valid()
	action.Environment = []Variable{
		{Name: "ROOTED", Parts: []string{"", "/a:", "/b"}},
		{Name: "QUOTED", Parts: []string{`it's "$HOME" $(echo ran)`}},
		{Name: "LINES", Parts: []string{"one\ntwo"}},
		{Name: "EMPTY", Parts: []string{""}},
		{Name: "GONE"},
		{Name: "LATER", Parts: []string{"first"}},
		{Name: "LATER", Parts: []string{"second"}},
		{Name: "OVER", Parts: []string{"the file's"}},
	}
	t.Setenv("STARTED", "the confiner's own")
	t.Chdir(root)
	a, err := preparing(t, encoded(t, action), ".", []string{"GONE=still here", "KEPT=the worker's", "OVER=the request's", "PATH=/usr/bin:/bin", "HOME=/the/request's", "VALUE=a=b"}, "/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, each := range a.environment {
		name, value, _ := strings.Cut(each, "=")
		got[name] = value
	}
	want := map[string]string{
		"HOME":   filepath.Join(root, ".frontseat/home"),
		"TMPDIR": filepath.Join(root, ".frontseat/tmp"),
		"ROOTED": root + "/a:" + root + "/b",
		"QUOTED": `it's "$HOME" $(echo ran)`,
		"LINES":  "one\ntwo",
		"EMPTY":  "",
		"LATER":  "second",
		"KEPT":   "the worker's",
		"OVER":   "the file's",
		"PATH":   "/usr/bin:/bin",
		"VALUE":  "a=b",
	}
	for name, value := range want {
		if have, set := got[name]; !set || have != value {
			t.Errorf("%s is %q (set %v), want %q", name, have, set, value)
		}
	}
	for _, name := range []string{"GONE", "STARTED"} {
		if _, set := got[name]; set {
			t.Errorf("%s is %q, and the command is given nothing of it", name, got[name])
		}
	}
	// The control: with no file in its root, it is given what the request
	// gives and nothing more, and nothing is made.
	bare, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(bare)
	a, err = preparing(t, "", ".", []string{"KEPT=the worker's", "HOME=/the/request's", "PATH=/usr/bin:/bin"}, "/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := a.environment, []string{"KEPT=the worker's", "HOME=/the/request's", "PATH=/usr/bin:/bin", "PWD=" + bare}; !slices.Equal(got, want) || len(a.made) != 0 || a.heldTo != "" {
		t.Errorf("an action whose root says nothing is given %q, makes %q and is held to %q; want %q, nothing made and no root", got, a.made, a.heldTo, want)
	}
}

// A command's first word is found as a shell finds it, on the path it
// is given, not the one the program was started with; a word with a
// slash is a path, and a file that is not a program is passed by.
func TestTheCommandIsFoundOnThePathItIsGiven(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "tool")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if found, err := find("tool", filepath.Dir(plain)+":"+dir); err != nil || found != program {
		t.Errorf("tool was found at %q (%v), want %q", found, err, program)
	}
	if found, err := find("./x/tool", ""); err != nil || found != "./x/tool" {
		t.Errorf("a path was looked for: %q %v", found, err)
	}
	for _, word := range []string{"", "nothing-of-the-name"} {
		if found, err := find(word, dir); err == nil {
			t.Errorf("%q was found at %q", word, found)
		}
	}
}

// The same action is the same bytes, so an action's key is the same
// from one run to the next; and the command a runner starts is the
// confiner it holds, told the root, the way up, the request's
// environment in the order of its names, and the command, in that order.
func TestTheSameActionIsTheSameFileAndTheCommandIsTheRunners(t *testing.T) {
	action := valid()
	action.Environment = []Variable{{Name: "A", Parts: []string{"1"}}}
	first, second := encoded(t, action), encoded(t, action)
	if first != second {
		t.Errorf("one action is two files: %s, %s", first, second)
	}
	told, err := Told([]byte(first), 5, []string{"report.xml"})
	if err != nil {
		t.Fatal(err)
	}
	if back, err := ReadAction(told); err != nil || back.NoTests != 5 || !slices.Equal(back.Cleared, []string{"report.xml"}) || back.Environment[0].Name != "A" {
		t.Errorf("an action told of its tests is %+v (%v)", back, err)
	}
	if got, want := Command("/bb/c", "/slot/root", "..", map[string]string{"B": "2", "A": "x=1"}, []string{"go", "test"}), []string{"/bb/c", "run", "/slot/root", "..", "A=x=1", "B=2", "--", "go", "test"}; !slices.Equal(got, want) {
		t.Errorf("the command is %q, want %q", got, want)
	}
	for _, word := range []string{Confiner, "frontseat-confine-" + strings.Repeat("0", 64)} {
		if strings.Contains(first, word) {
			t.Errorf("an action's file names %q", word)
		}
	}
}

// The command is told where it runs, as the shell that ran it told it,
// whatever its environment said.
func TestTheCommandIsToldWhereItRuns(t *testing.T) {
	root := t.TempDir()
	here := filepath.Join(root, "repo")
	if err := os.MkdirAll(here, 0o755); err != nil {
		t.Fatal(err)
	}
	action := valid()
	action.Environment = []Variable{{Name: "PWD", Parts: []string{"/elsewhere"}}}
	t.Chdir(here)
	a, err := preparing(t, encoded(t, action), "..", []string{"PWD=/somewhere"}, "/usr/bin/printenv", "PWD")
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(here)
	if err != nil {
		t.Fatal(err)
	}
	if got := envOf(a, "PWD"); got != here && got != real {
		t.Errorf("the command is told it runs in %q, and runs in %q", got, here)
	}
}

// envOf is the value a prepared action is given of a name.
func envOf(a prepared, name string) string {
	for _, each := range a.environment {
		if n, value, _ := strings.Cut(each, "="); n == name {
			return value
		}
	}
	return ""
}

// running runs this test binary as frontseat-confine in a directory, where
// only Linux runs an action: elsewhere the test is skipped. It is told,
// first, what the action's root holds at its file (none, where that is
// empty), and the way up to it.
func running(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	return runningWith(t, dir, nil, args...)
}

// confiner is this program run as frontseat-confine in a directory, as a
// runner starts it (Command): with what the action's root holds at its
// file (args[0], none where empty), the way up to the root (args[1]),
// the request's environment, a path among it, and the command; by its
// own path, since it runs elsewhere than here, making its actions'
// temporary directories in this test's own. Its own environment is
// what the test harness reads, and nothing it passes on (TestMain).
func confiner(t *testing.T, dir string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, args[1])
	if args[0] != "" {
		toldIn(t, root, args[0])
	}
	request := map[string]string{"PATH": "/usr/bin:/bin"}
	for _, each := range env {
		name, value, _ := strings.Cut(each, "=")
		request[name] = value
	}
	command := Command(self(t), root, args[1], request, args[2:])
	run := exec.Command(command[0], command[1:]...)
	run.Dir = dir
	run.Env = []string{"FRONTSEAT_ACTION_TEST=1", "FRONTSEAT_ACTION_TEST_TEMPORARIES=" + temporaries}
	return run
}

// self is this program's own path.
func self(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// runningWith is running, with what the request's environment adds.
func runningWith(t *testing.T, dir string, env []string, args ...string) (string, error) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	out, err := confiner(t, dir, env, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// A file of commands with no #! line is run by the shell, as a shell runs
// one, even where its path reads as an option to the shell.
func TestAScriptWithNoInterpreterLineIsRunByTheShell(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "-c"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"said", "-c/said"} {
		if err := os.WriteFile(filepath.Join(root, at), []byte("echo \"said $1\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := running(t, root, encoded(t, valid()), ".", "./"+at, "it"); err != nil || got != "said it" {
			t.Errorf("a script at %s with no #! said %q: %v", at, got, err)
		}
	}
}

// The action writes its own root and nothing else of what it runs in: not
// the directory above its root, where the next action's and the runner's
// socket are. The control is a write in its root, which is made.
func TestAnActionWritesItsOwnRootAndNothingAboveIt(t *testing.T) {
	slot := t.TempDir()
	root := filepath.Join(slot, "build", "action")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > mine && cat mine"); err != nil || got != "x" {
		t.Fatalf("a write in the root was refused: %q %v", got, err)
	}
	if _, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > ../../planted"); err == nil {
		t.Error("a write above the root was made")
	}
	if _, err := os.Stat(filepath.Join(slot, "planted")); err == nil {
		t.Error("what the action wrote above its root is there")
	}

}

// An action writes its own temporary directory and nothing else of the
// temporary directories': not their directory, nor another action's.
// The control is a write in its own, which is made.
func TestAnActionWritesItsOwnTemporaryDirectoryAndNoOthers(t *testing.T) {
	root := actionRoot(t)
	other, err := os.MkdirTemp(temporaries, TemporaryPrefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(other) })
	if err := os.Chmod(other, 0o777); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(temporaries, "escaped-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	t.Cleanup(func() { os.Remove(escaped) })
	for _, at := range []string{escaped, filepath.Join(other, "planted")} {
		if _, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > "+at); err == nil {
			t.Errorf("the action wrote %s", at)
		}
		if _, err := os.Stat(at); err == nil {
			t.Errorf("what the action wrote at %s is there", at)
		}
	}
	if got, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", `echo x > "$TMPDIR/mine" && cat "$TMPDIR/mine"`); err != nil || got != "x" {
		t.Errorf("the control, a write in its own temporary directory, was refused: %q %v", got, err)
	}
}

// An action writes all of the temporary directories' directory where its
// runner tells the confiner, before the environment, that the directory
// is its slot's alone (PrivateTmp), as a tool that writes /tmp itself
// does; nothing above its root is written all the same, and a request's
// variable that says the option is refused, never taken for it. The
// control is the same write, the confiner told nothing, which is refused.
func TestAnActionWritesAllOfItsTemporariesWhereTheyAreItsSlotsAlone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	root := actionRoot(t)
	written := filepath.Join(temporaries, "written-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	t.Cleanup(func() { os.Remove(written) })
	privately := func(options []string, command ...string) (string, error) {
		toldIn(t, root, encoded(t, valid()))
		line := Command(self(t), root, ".", map[string]string{"PATH": "/usr/bin:/bin"}, command, options...)
		run := exec.Command(line[0], line[1:]...)
		run.Dir = root
		run.Env = []string{"FRONTSEAT_ACTION_TEST=1", "FRONTSEAT_ACTION_TEST_TEMPORARIES=" + temporaries}
		out, err := run.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if got, err := privately([]string{PrivateTmp}, "/bin/sh", "-c", "echo x > "+written+" && cat "+written); err != nil || got != "x" {
		t.Errorf("an action told its temporaries are its slot's could not write %s: %q %v", written, got, err)
	}
	if _, err := privately([]string{PrivateTmp}, "/bin/sh", "-c", "echo x > ../planted"); err == nil {
		t.Error("an action told its temporaries are its slot's wrote above its root")
	}
	os.Remove(written)
	if _, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > "+written); err == nil {
		t.Errorf("the control: an action told nothing wrote %s", written)
	}
	if _, err := runningWith(t, root, []string{PrivateTmp + "=1"}, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > "+written); err == nil {
		t.Errorf("a request's variable named as the option made the action write %s", written)
	}
	if _, err := os.Stat(written); err == nil {
		t.Errorf("what an action told nothing wrote at %s is there", written)
	}
}

// An action's temporary directory is its own, beside its root and not
// beneath it, where the worker's mount keeps no file's mode: it writes
// there, what it wrote is gone once it has ended, and the directory is
// swept by an action after. The control is the directory beneath the root
// its file names, which is made, and is not its TMPDIR.
func TestAnActionsTemporaryDirectoryIsItsOwnAndEmptiedWhenItEnds(t *testing.T) {
	root := actionRoot(t)
	got, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", `echo x > "$TMPDIR/mine" && cat "$TMPDIR/mine" >/dev/null && echo "$TMPDIR"`)
	if err != nil {
		t.Fatalf("the action could not write its temporary directory: %q %v", got, err)
	}
	if !filepath.IsAbs(got) || strings.HasPrefix(got, root+"/") {
		t.Errorf("the action's TMPDIR is %q, beneath its root %s", got, root)
	}
	if left, err := os.ReadDir(got); err != nil || len(left) != 0 {
		t.Errorf("the action's temporary directory %s holds %v after it ended: %v", got, left, err)
	}
	// What an action after it sweeps, once it is old enough.
	sweep(filepath.Dir(got), time.Now().Add(2*fresh))
	if _, err := os.Stat(got); !os.IsNotExist(err) {
		t.Errorf("the action's temporary directory %s was not swept: %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, valid().Temporary)); err != nil {
		t.Errorf("the control: the directory its file names beneath the root was not made: %v", err)
	}
}

// Where an action's temporary directory is made is fixed, whatever the
// request's environment says: one that names another directory has
// nothing made there and gains no write to it. The control is a request
// that names none.
func TestAnActionsTemporaryDirectoryIsWhereTheConfinerSaysAndNoWhereTheRequestSays(t *testing.T) {
	root := actionRoot(t)
	elsewhere := t.TempDir()
	for _, env := range [][]string{nil, {"TMPDIR=" + elsewhere}} {
		got, err := runningWith(t, root, env, encoded(t, valid()), ".", "/bin/sh", "-c", `echo "$TMPDIR"`)
		if err != nil {
			t.Fatalf("told %v: %q %v", env, got, err)
		}
		if filepath.Dir(got) != temporaries || !strings.HasPrefix(filepath.Base(got), TemporaryPrefix) {
			t.Errorf("told %v, the action's TMPDIR is %q, not its own in %s", env, got, temporaries)
		}
	}
	if made, _ := os.ReadDir(elsewhere); len(made) != 0 {
		t.Errorf("the directory the request named holds %v", made)
	}
	if _, err := runningWith(t, root, []string{"TMPDIR=" + elsewhere}, encoded(t, valid()), ".", "/bin/sh", "-c", "echo x > "+filepath.Join(elsewhere, "written")); err == nil {
		t.Error("the action wrote the directory its request named")
	}
}

// The action reaches no socket of the directory above its root by its
// path: not the runner's, which would run what it is sent unconfined. The
// control is a socket in its root, which it reaches. Where the kernel
// cannot refuse it (Landlock's ABI 9), the test says so and is skipped.
func TestAnActionReachesNoSocketAboveItsRoot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	if abi, _, e := syscall.Syscall(landlockCreateRuleset, 0, 0, landlockVersion); e != 0 || abi < 9 {
		t.Skip("the kernel's Landlock cannot refuse a connection to a socket by its path (ABI 9)")
	}
	slot := socketDir(t)
	root := filepath.Join(slot, "build", "action")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]string{filepath.Join(slot, "runner"): "refused", filepath.Join(root, "own"): "connected"} {
		listener, err := net.Listen("unix", at)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				c, err := listener.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		run := confiner(t, root, []string{"FRONTSEAT_ACTION_CONNECT=" + at}, encoded(t, valid()), ".", self(t))
		out, err := run.CombinedOutput()
		listener.Close()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("the action, connecting to %s, was %q (%v); want %s", at, got, err, want)
		}
	}
}

// actionRoot is a root for an action, beneath a slot's build directory as
// a worker's is.
func actionRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "build", "action")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// Nothing the command started runs on once it has ended: not a process
// it left in the background, nor one that left its parent to run on its
// own. The runner sandbox runs the next action next. The control is the
// command's own output, which says each was running as it ended.
func TestNothingAnActionStartedOutlivesIt(t *testing.T) {
	root := actionRoot(t)
	// What it leaves holds none of its output open: the test would wait
	// for it to end, and see nothing left.
	const left = `sleep 60 >/dev/null 2>&1 & echo $! > left; sh -c 'sleep 60 >/dev/null 2>&1 & echo $! > orphaned' & wait $!; sleep 0.2; kill -0 $(cat left) && kill -0 $(cat orphaned) && echo running`
	started := time.Now()
	if got, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", left); err != nil || got != "running" {
		t.Fatalf("the command did not leave its processes running, so this test proves nothing: %q %v", got, err)
	}
	if time.Since(started) > 30*time.Second {
		t.Fatalf("the action took %s: it waited for what it left", time.Since(started))
	}
	for _, name := range []string{"left", "orphaned"} {
		pid, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		stat, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/stat")
		if err == nil && !strings.Contains(string(stat), ") Z ") {
			t.Errorf("what the action %s runs on after it: %s", name, stat)
		}
	}
}

// A process that fell to the confiner, its parent having ended, is
// reaped as soon as it ends, while the action runs, as an init reaps
// one: a command that waits until a process group is empty (kill of the
// group, 0, until ESRCH) sees it empty. Left a zombie of the confiner's
// until the action ended, it is a member still, and the command waits
// for ever. The action's command starts a child that leads a group of
// its own, which starts a grandchild in it and ends; the grandchild
// ends once it has fallen to the confiner; and the command waits a
// second for the group to be empty. The control is a grandchild that
// runs on, which the command still sees, and which the confiner kills
// once the command has ended. Where a signal to a group is refused, as
// in an OpenShell sandbox, no command asks after its group, and the
// test is skipped, saying so (groupsAskedAfter); run elsewhere, as by
// the gate, it is run.
func TestAGroupWhoseProcessesHaveEndedIsEmptyWhileTheActionRuns(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	groupsAskedAfter(t)
	root := actionRoot(t)
	for grandchild, want := range map[string]string{"ends": "empty", "runs": "there"} {
		env := []string{"FRONTSEAT_ACTION_GROUP=command", "FRONTSEAT_ACTION_GRANDCHILD=" + grandchild}
		if got, err := runningWith(t, root, env, encoded(t, valid()), ".", self(t)); err != nil || got != want {
			t.Errorf("a group whose grandchild %s, its leader ended, was %q, want %q: %v", grandchild, got, want, err)
		}
	}
}

// groupsAskedAfter skips the test where a process may not signal a group
// it made: OpenShell's filter of a workload's calls refuses kill with a
// negative pid (EPERM, as SignalGroup says), in a workspace's sandbox and
// a runner's alike, so this package's own tests on a grid of OpenShell's
// runner sandboxes meet it, confined by Landlock or not. Anywhere else
// the group is asked after, and the test runs.
func groupsAskedAfter(t *testing.T) {
	t.Helper()
	leader := exec.Command("/bin/sleep", "60")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	asked := syscall.Kill(-leader.Process.Pid, 0)
	_ = leader.Process.Kill()
	_ = leader.Wait()
	switch {
	case errors.Is(asked, syscall.EPERM):
		t.Skip("this runs where a signal to a process group is refused, as in an OpenShell sandbox: no command asks after its group there")
	case asked != nil:
		t.Fatalf("a group of this test's own could not be asked after: %v", asked)
	}
}

// grouped is this test binary run as a process of
// TestAGroupWhoseProcessesHaveEndedIsEmptyWhileTheActionRuns, by its
// role: the action's command, its child that leads a group, or the
// grandchild that runs on or ends once it has fallen to the confiner,
// the command's parent, and to no other process. The grandchild says,
// on a pipe the command made, that it has, and the pipe's end is read
// once it has ended: the second the command waits is counted from then,
// however long each took to start.
func grouped(role, grandchild string) {
	again := func(role string, group bool, pipe *os.File) *exec.Cmd {
		run := exec.Command(os.Args[0])
		run.Env = append(os.Environ(), "FRONTSEAT_ACTION_GROUP="+role)
		run.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
		run.ExtraFiles = []*os.File{pipe}
		return run
	}
	failed := func(err error) {
		fmt.Println(err)
		os.Exit(1)
	}
	switch role {
	case "command":
		said, pipe, err := os.Pipe()
		if err != nil {
			failed(err)
		}
		child := again("child", true, pipe)
		child.Env = append(child.Env, "FRONTSEAT_ACTION_CONFINER="+strconv.Itoa(os.Getppid()))
		if err := child.Run(); err != nil {
			failed(err)
		}
		pipe.Close()
		if _, err := said.Read(make([]byte, 1)); err != nil {
			failed(fmt.Errorf("the grandchild did not say it fell to the confiner: %w", err))
		}
		if grandchild == "ends" {
			if _, err := io.Copy(io.Discard, said); err != nil {
				failed(err)
			}
		}
		group := child.Process.Pid
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			switch err := syscall.Kill(-group, 0); {
			case errors.Is(err, syscall.ESRCH):
				fmt.Println("empty")
				os.Exit(0)
			case err != nil:
				failed(fmt.Errorf("the group could not be asked after: %w", err))
			}
		}
		fmt.Println("there")
	case "child":
		run := again("grandchild", false, os.NewFile(3, "pipe"))
		if err := run.Start(); err != nil {
			failed(err)
		}
	case "grandchild":
		confiner := os.Getenv("FRONTSEAT_ACTION_CONFINER")
		for deadline := time.Now().Add(10 * time.Second); strconv.Itoa(os.Getppid()) != confiner; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				os.Exit(1)
			}
		}
		if _, err := os.NewFile(3, "pipe").Write([]byte{1}); err != nil {
			failed(err)
		}
		if grandchild == "runs" {
			time.Sleep(time.Minute)
		}
	}
	os.Exit(0)
}

// What the runner asks of the action, a signal to its confiner, reaches
// its command, which ends as it chooses to. The control is the command
// asked nothing, which runs on until it ends of itself.
func TestASignalToTheConfinerReachesItsCommand(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	root := actionRoot(t)
	const command = `trap 'echo asked; exit 3' TERM; echo ready; i=0; while [ $i -lt 30 ]; do sleep 0.1; i=$((i+1)); done; echo unasked`
	for _, ask := range []bool{true, false} {
		run := confiner(t, root, nil, encoded(t, valid()), ".", "/bin/sh", "-c", command)
		out, err := run.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(out)
		if !lines.Scan() || lines.Text() != "ready" {
			t.Fatalf("the command did not start: %q", lines.Text())
		}
		if ask {
			if err := run.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
		}
		lines.Scan()
		said := lines.Text()
		err = run.Wait()
		var exit *exec.ExitError
		switch {
		case ask && (said != "asked" || !errors.As(err, &exit) || exit.ExitCode() != 3):
			t.Errorf("a command its confiner was asked to end said %q and ended %v, want asked and exit 3", said, err)
		case !ask && (said != "unasked" || err != nil):
			t.Errorf("a command asked nothing said %q and ended %v", said, err)
		}
	}
}

// The action ends as its command does: its exit status, or, as a shell
// says it, 128 and the number of the signal that ended it, whichever.
func TestTheActionEndsAsItsCommandDoes(t *testing.T) {
	root := actionRoot(t)
	for script, want := range map[string]int{"exit 3": 3, "kill -TERM $$": 128 + 15, "kill -SEGV $$": 128 + 11, "kill -USR1 $$": 128 + 10} {
		_, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", script)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != want {
			t.Errorf("%q ended %v, want exit code %d", script, err, want)
		}
	}
}

// A test's command that ends by the code its runner ends a run of no
// tests by ends the action 0, the code at IdleMark beneath the root, so
// that the grid keeps what it left; one that ends otherwise ends as it
// does, and whatever it left at IdleMark is removed, a link there with
// it, which is not followed. The control: a command of an action told no
// code ends 5, and what it wrote there is left.
func TestATestThatRanNoTestEndsZeroAndSaysSoAndNoOtherIsMarked(t *testing.T) {
	idle := valid()
	idle.NoTests = 5
	said := ""
	ended := func(t *testing.T, root string, action Action, script string) int {
		t.Helper()
		var err error
		said, err = running(t, root, encoded(t, action), ".", "/bin/sh", "-c", "mkdir -p .frontseat && "+script)
		var exit *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exit):
			return exit.ExitCode()
		}
		t.Fatal(err)
		return -1
	}
	mark := func(root string) (string, bool) {
		said, err := os.ReadFile(filepath.Join(root, IdleMark))
		return string(said), err == nil
	}
	root := actionRoot(t)
	if code := ended(t, root, idle, "exit 5"); code != 0 {
		t.Errorf("a test that ran no test ended %d", code)
	}
	if said, there := mark(root); !there || said != "5" {
		t.Errorf("a test that ran no test was marked %q (%v)", said, there)
	}
	for script, want := range map[string]int{
		"echo 5 > " + IdleMark + "; exit 0":            0,
		"echo 5 > " + IdleMark + "; exit 1":            1,
		"ln -s ../../outside " + IdleMark + "; exit 0": 0,
	} {
		root := actionRoot(t)
		if code := ended(t, root, idle, script); code != want {
			t.Errorf("%q ended %d, want %d", script, code, want)
		}
		if _, there := mark(root); there {
			t.Errorf("%q left a mark", script)
		}
		if _, err := os.Lstat(filepath.Join(root, IdleMark)); err == nil {
			t.Errorf("%q left what it put at the mark", script)
		}
	}
	// A link the command put at the mark leads nowhere the mark is
	// written, though it ran no test.
	root = actionRoot(t)
	outside := filepath.Join(filepath.Dir(filepath.Dir(root)), "outside")
	if code := ended(t, root, idle, "ln -s "+outside+" "+IdleMark+"; exit 5"); code != 0 {
		t.Errorf("a test that ran no test, a link at its mark, ended %d", code)
	}
	if _, err := os.Lstat(outside); err == nil {
		t.Error("the mark was written where a link the command left leads")
	}
	if info, err := os.Lstat(filepath.Join(root, IdleMark)); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the mark is not a file of the root's: %v", err)
	}
	// Nor where a link the command put in place of the mark's directory
	// leads, out of the root or within it: the link is removed, and the
	// mark written in a directory of the root's own.
	away := t.TempDir()
	for _, to := range []string{away, "elsewhere"} {
		root := actionRoot(t)
		if code := ended(t, root, idle, "rm -rf .frontseat elsewhere && mkdir elsewhere && ln -s "+to+" .frontseat; exit 5"); code != 0 {
			t.Errorf("a test that ran no test, its mark's directory a link to %s, ended %d: %s", to, code, said)
		}
		for _, there := range []string{filepath.Join(away, filepath.Base(IdleMark)), filepath.Join(root, "elsewhere", filepath.Base(IdleMark))} {
			if _, err := os.Lstat(there); err == nil {
				t.Errorf("the mark was written at %s, where a link to %s in place of its directory leads", there, to)
			}
		}
		if info, err := os.Lstat(filepath.Join(root, filepath.Dir(IdleMark))); err != nil || !info.IsDir() {
			t.Errorf("the mark's directory is no directory of the root's own: %v", err)
		}
		if said, there := mark(root); !there || said != "5" {
			t.Errorf("a test that ran no test, its mark's directory a link to %s, was marked %q", to, said)
		}
	}
	// What the command made read-only is read-only to the program too,
	// which runs as the command's user, where that is not root: a mark
	// the command left that cannot be removed ends the action otherwise
	// than 0, saying so, whether or not it ran a test, since a pass would
	// be read by the mark it left; and a test that ran none whose mark
	// cannot be made ends by its own code, saying so. The control is the
	// same mark where it can be removed, above.
	t.Run("read-only", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root removes and writes what a read-only directory holds: these cases are of a user who is not root")
		}
		// Exercise permission enforcement on the confiner's filesystem.
		// An action's virtual input mount may ignore chmod.
		t.Setenv("TMPDIR", Temporaries)
		readOnly := func(t *testing.T) string {
			t.Helper()
			root := actionRoot(t)
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, filepath.Dir(IdleMark)), 0o755) })
			return root
		}
		for _, exit := range []string{"0", "5", "1"} {
			code := ended(t, readOnly(t), idle, "printf 5 > "+IdleMark+"; chmod 555 .frontseat; exit "+exit)
			if code == 0 || !strings.Contains(said, IdleMark+" could not be removed") {
				t.Errorf("a mark the command left that could not be removed, ending %s, ended %d, saying %q", exit, code, said)
			}
		}
		code := ended(t, readOnly(t), idle, "chmod 555 .frontseat; exit 5")
		if code != 5 || !strings.Contains(said, "the mark at "+IdleMark+" could not be made") {
			t.Errorf("a test that ran no test whose mark could not be made ended %d, saying %q", code, said)
		}
	})
	root = actionRoot(t)
	if code := ended(t, root, valid(), "echo mine > "+IdleMark+"; exit 5"); code != 5 {
		t.Errorf("an action told no codes ended %d", code)
	}
	if said, there := mark(root); !there || said != "mine\n" {
		t.Errorf("what an action told no codes wrote was not left: %q", said)
	}
}

// What a test's runner reports into, or an evaluation says its result
// in, is cleared before the command runs: a report the checkout or
// another action left there is gone, a link planted there is removed
// and where it leads is untouched, and a link in place of the
// directory above it is not followed out of the root, which runs
// nothing. The control: what the command writes there itself is left.
func TestTheConfinerClearsAReportBeforeTheCommandRuns(t *testing.T) {
	cleared := valid()
	cleared.Cleared = []string{"app/report.xml"}
	look := func(t *testing.T, root, script string) (string, error) {
		t.Helper()
		return running(t, root, encoded(t, cleared), ".", "/bin/sh", "-c", script)
	}
	root := actionRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app/report.xml"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if said, err := look(t, root, "cat app/report.xml 2>/dev/null || echo none"); err != nil || said != "none" {
		t.Errorf("a stale report was there as the command ran: %q, %v", said, err)
	}
	// The control: what the command writes is left.
	if said, err := look(t, root, "echo mine > app/report.xml && cat app/report.xml"); err != nil || said != "mine" {
		t.Errorf("the command's own report was not left: %q, %v", said, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "app/report.xml")); err != nil || string(got) != "mine\n" {
		t.Errorf("the command's own report is %q (%v)", got, err)
	}
	// A link planted at the report is removed, and where it leads is not.
	away := filepath.Join(t.TempDir(), "elsewhere.xml")
	if err := os.WriteFile(away, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(root, "app/report.xml"))
	if err := os.Symlink(away, filepath.Join(root, "app/report.xml")); err != nil {
		t.Fatal(err)
	}
	if said, err := look(t, root, "test -e app/report.xml || test -L app/report.xml && echo there || echo gone"); err != nil || said != "gone" {
		t.Errorf("a link planted at the report was there as the command ran: %q, %v", said, err)
	}
	if got, err := os.ReadFile(away); err != nil || string(got) != "kept" {
		t.Errorf("where a link planted at the report leads was touched: %q (%v)", got, err)
	}
	// A link in place of the report's directory, out of the root: nothing
	// runs, and where it leads is untouched.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "report.xml"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "app")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "app")); err != nil {
		t.Fatal(err)
	}
	if said, err := look(t, root, "echo ran"); err == nil || strings.Contains(said, "ran") {
		t.Errorf("a command whose report could not be cleared ran: %q, %v", said, err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "report.xml")); err != nil || string(got) != "kept" {
		t.Errorf("what a link in place of the report's directory leads to was touched: %q (%v)", got, err)
	}
}

// The command writes its output through /dev/stdout and /dev/stderr,
// which lead to the files the runner keeps beside the root.
func TestAnActionWritesItsOutputByItsDevices(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "build", "action", "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	stdout, err := os.Create(filepath.Join(filepath.Dir(root), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	run := confiner(t, root, nil, encoded(t, valid()), ".", "/bin/sh", "-c", "echo said > /dev/stdout")
	run.Stdout = stdout
	var said strings.Builder
	run.Stderr = &said
	if err := run.Run(); err != nil {
		t.Fatalf("%v: %s", err, said.String())
	}
	if wrote, _ := os.ReadFile(stdout.Name()); strings.TrimSpace(string(wrote)) != "said" {
		t.Errorf("the action wrote %q to its output", wrote)
	}
}

// A root at a directory of the system's, or the system's own, is refused:
// what confines the action is the directory it is in.
func TestAnActionsRootIsBelowADirectoryOfTheSystems(t *testing.T) {
	for _, root := range []string{"/", "/slot"} {
		if err := confineTo(root, os.TempDir(), false); err == nil || !strings.Contains(err.Error(), "below a directory") {
			t.Errorf("a root at %s was taken: %v", root, err)
		}
	}
}

// Where Landlock is not, as on this system where it is not Linux, no
// action is run: frontseat-confine refuses rather than run one unconfined.
func TestAnActionIsNotRunUnconfined(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux confines an action: the refusal is elsewhere's")
	}
	run := confiner(t, t.TempDir(), nil, encoded(t, valid()), ".", "/usr/bin/true")
	out, err := run.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Landlock") {
		t.Errorf("an action ran where nothing confines it: %v: %s", err, out)
	}
}

// gone says whether a process has ended, waiting a moment for what
// reaps it: one that is no more, or one that has ended and is only not
// reaped yet (a zombie), as it stays where nothing reaps orphans, as
// under a runner whose first process reaps none. Where the system says
// a process's state (/proc), that is asked; elsewhere, whether it is.
func gone(pid int) bool {
	for range 50 {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		if stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil {
			if state, _, _, _, ok := statOf(stat); ok && state == 'Z' {
				return true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// A temporary directory no running action holds is removed when the next
// action starts; one a running action holds stays however old it is, as
// does one just made, which its confiner may not hold yet, and anything
// not named as the confiner names its own.
func TestATemporaryDirectoryAKilledActionLeftIsSweptAndARunningOnesIsNot(t *testing.T) {
	// Sweep uses the worker's temporary filesystem. The action mount
	// may acknowledge Chtimes without preserving the supplied time.
	t.Setenv("TMPDIR", Temporaries)
	dir := t.TempDir()
	for _, name := range []string{TemporaryPrefix + "killed", TemporaryPrefix + "running", TemporaryPrefix + "just-made", "somebody-else"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{TemporaryPrefix + "killed", TemporaryPrefix + "running", "somebody-else"} {
		if err := os.Chtimes(filepath.Join(dir, name), long, long); err != nil {
			t.Fatal(err)
		}
	}
	running, err := hold(filepath.Join(dir, TemporaryPrefix+"running"))
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	sweep(dir, time.Now())
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range left {
		names = append(names, entry.Name())
	}
	if want := []string{TemporaryPrefix + "just-made", TemporaryPrefix + "running", "somebody-else"}; !slices.Equal(names, want) {
		t.Fatalf("left %v, want %v", names, want)
	}
}

// A socket is connected to where it is one itself; a link to one, as a
// sandbox could leave where its socket belongs, is refused, and so is a
// file that is no socket. The control is the socket, connected to.
func TestOnlyASocketItselfIsConnectedToAndNoLinkToOne(t *testing.T) {
	dir := socketDir(t)
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	// A connection is taken into the listener's backlog: nothing need
	// accept it.
	defer listener.Close()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(socket, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{link, file} {
		if conn, err := DialSocket(t.Context(), refused); err == nil {
			conn.Close()
			t.Errorf("%s was connected to", filepath.Base(refused))
		}
	}
	conn, err := DialSocket(t.Context(), socket)
	if err != nil {
		t.Fatalf("the control, the socket itself: %v", err)
	}
	conn.Close()
}

// A process's state, parent, group and start are read past its name,
// whatever the name holds; what cannot be read so is not taken for them.
func TestAProcesssGroupIsReadPastItsName(t *testing.T) {
	rest := " 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 4242 0"
	for stat, want := range map[string][4]int{
		"166 (hello) S 67 166 1" + rest:    {'S', 67, 166, 4242},
		"9 (a b) c) 1 2) R 1 77 77" + rest: {'R', 1, 77, 4242},
		"12 (sleep) Z 166 166 1" + rest:    {'Z', 166, 166, 4242},
	} {
		state, parent, group, started, ok := statOf([]byte(stat))
		if !ok || [4]int{int(state), parent, group, started} != want {
			t.Errorf("%q: %c %d %d %d %v, want %v", stat, state, parent, group, started, ok, want)
		}
	}
	for _, stat := range []string{"", "12 sleep S 1 2" + rest, "12 (sleep) S 1", "12 (sleep) S 1 x" + rest, "12 (sleep) SS 1 2" + rest, "12 (sleep) S 1 2 0 0"} {
		if _, _, _, _, ok := statOf([]byte(stat)); ok {
			t.Errorf("%q was read as a process's stat", stat)
		}
	}
}

// A process group is killed whole where the system refuses a signal to a
// group, as OpenShell's sandboxes do: each of its processes is killed by
// itself, one started in the background as well as its leader. The
// control is the same group where the signal to it is taken; inside an
// OpenShell sandbox, which refuses it too, both take the same way.
func TestAGroupIsKilledWholeWhereASignalToAGroupIsRefused(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a group's processes are listed in /proc")
	}
	for _, refused := range []bool{false, true} {
		if refused {
			was := killGroup
			killGroup = func(int, syscall.Signal) error { return syscall.EPERM }
			t.Cleanup(func() { killGroup = was })
		}
		run := exec.Command("/bin/sh", "-c", "sleep 61 & echo $!; exec sleep 61")
		run.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		out, err := run.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(out).ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		background, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := SignalGroup(run.Process.Pid, syscall.SIGKILL); err != nil {
			t.Errorf("refused %v: %v", refused, err)
		}
		_ = run.Wait()
		if !gone(background) {
			_ = syscall.Kill(background, syscall.SIGKILL)
			t.Errorf("refused %v: the process the group's leader started in the background was left", refused)
		}
	}
}

// A refusal says what was refused and why, never the value: the action's
// file, the way up and the request's variables are written by any client
// of the grid, and a value may hold a token. The controls are the
// daemon's file and a way up, which
// TestAnActionFileThatIsNotWhatTheDaemonWritesIsRefused and
// TestTheWayUpToTheRootGoesUpAlone see taken.
func TestARefusalRepeatsNothingTheConfinerWasTold(t *testing.T) {
	const marked = "tok3n"
	if _, err := ReadAction([]byte(encoded(t, valid()))); err != nil {
		t.Fatalf("the daemon's file is refused: %v", err)
	}
	for _, file := range []string{
		strings.Replace(encoded(t, valid()), ".frontseat/home", "../"+marked, 1),
		strings.Replace(encoded(t, valid()), `{`, `{"`+marked+`":1,`, 1),
	} {
		if _, err := ReadAction([]byte(file)); err == nil || strings.Contains(err.Error(), marked) {
			t.Errorf("a file the daemon does not write: %v", err)
		}
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	// A file the daemon would write, held to a root it is not at.
	held := valid()
	held.Root = "/" + marked + "/root"
	if _, err := preparing(t, encoded(t, held), ".", nil, "/usr/bin/true"); err == nil || strings.Contains(err.Error(), marked) {
		t.Errorf("an action held to a root it is not at: %v", err)
	}
	for _, told := range [][]string{
		{"run", dir, "../" + marked, "--", "/bin/true"},
		{"run", dir, ".", "-" + marked + "=1", "--", "/bin/true"},
		{"run", marked, ".", "--", "/bin/true"},
	} {
		if err := Main(told); err == nil || strings.Contains(err.Error(), marked) {
			t.Errorf("a command line that is none: %v", err)
		}
	}
}

// An action held to a root runs only at that root: the confiner, finding
// its root from where it runs, refuses one whose file says another, so
// the root the action's key says is the root its worker ran it at. The
// controls are the file saying the root it is at, and one held to no
// root, which runs where it is.
func TestAnActionRunsOnlyAtTheRootItsKeySays(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	at := func(held string) error {
		action := valid()
		action.Root = held
		_, err := preparing(t, encoded(t, action), ".", []string{"PATH=/usr/bin:/bin"}, "/usr/bin/true")
		return err
	}
	if err := at("/slot/build/action/root"); err == nil || !strings.Contains(err.Error(), "held to a root") {
		t.Errorf("an action held to another root ran at %s: %v, want it refused", root, err)
	}
	for name, held := range map[string]string{"the control: its own root": root, "the control: no root": ""} {
		if err := at(held); err != nil {
			t.Errorf("%s: refused, %v", name, err)
		}
	}
}

// An action held to a root has the one fixed temporary directory of its
// worker, so that what names it names the same place wherever it runs,
// and it is not run where another action left something there. The
// controls are the same directory empty, which it is given, and an
// action held to no root, which is given a directory of its own.
func TestAnActionHeldToARootHasTheFixedTemporaryDirectory(t *testing.T) {
	was := temporaries
	temporaries = t.TempDir()
	t.Cleanup(func() { temporaries = was })
	fixed := filepath.Join(temporaries, TemporaryPrefix+"root")
	if got, err := temporaryOf("/slot/build/action/root"); err != nil || got != fixed {
		t.Fatalf("an action held to a root was given %q (%v), want %s", got, err, fixed)
	}
	if filepath.Base(RootTemporary) != filepath.Base(fixed) || filepath.Dir(RootTemporary) != Temporaries {
		t.Errorf("the fixed directory is said as %s, and made at %s", RootTemporary, fixed)
	}
	if err := os.WriteFile(filepath.Join(fixed, "left"), []byte("another action's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := temporaryOf("/slot/build/action/root"); err == nil || !strings.Contains(err.Error(), fixed) {
		t.Errorf("an action held to a root was given a temporary directory another left something in: %v", err)
	}
	if got, err := temporaryOf(""); err != nil || got == fixed || !strings.HasPrefix(filepath.Base(got), TemporaryPrefix) {
		t.Errorf("the control: an action held to no root was given %q (%v), want a directory of its own", got, err)
	}
}

// An action held to the root it runs at is run, with the fixed temporary
// directory of its worker as its TMPDIR, which it writes and which is
// emptied once it ends. The control is the same action held to no root,
// which is given a directory of its own.
func TestAnActionHeldToItsRootRunsWithTheFixedTemporaryDirectory(t *testing.T) {
	root := actionRoot(t)
	held := valid()
	held.Root = root
	fixed := filepath.Join(temporaries, TemporaryPrefix+"root")
	t.Cleanup(func() { _ = os.RemoveAll(fixed) })
	got, err := running(t, root, encoded(t, held), ".", "/bin/sh", "-c", `echo x > "$TMPDIR/mine" && echo "$TMPDIR"`)
	if err != nil || got != fixed {
		t.Fatalf("an action held to its root: %q %v, want it run with the TMPDIR %s", got, err, fixed)
	}
	if left, err := os.ReadDir(fixed); err != nil || len(left) != 0 {
		t.Errorf("the fixed temporary directory holds %v after the action ended: %v", left, err)
	}
	if got, err := running(t, root, encoded(t, valid()), ".", "/bin/sh", "-c", `echo "$TMPDIR"`); err != nil || got == fixed {
		t.Errorf("the control: an action held to no root ran with %q (%v)", got, err)
	}
}

// An action's file that cannot be read as one a daemon writes runs
// nothing, and the confiner ends 127: a link in its place, even to a
// file of the root's, a directory of it that is a link, a file larger
// than a daemon writes, and one that names what this confiner does not
// read. The controls: the file the daemon writes runs, and a root that
// holds no file at all runs the command confined, its write above its
// root refused.
func TestAnActionFileThatCannotBeReadAsOneIsNotRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	ran := func(t *testing.T, root string) (int, bool) {
		t.Helper()
		run := confiner(t, root, nil, "", ".", "/bin/sh", "-c", "echo ran > ran")
		_ = run.Run()
		_, err := os.Stat(filepath.Join(root, "ran"))
		return run.ProcessState.ExitCode(), err == nil
	}
	for way, lay := range map[string]func(t *testing.T, root string){
		"a link to a file of the root's": func(t *testing.T, root string) {
			toldIn(t, root, "")
			if err := os.WriteFile(filepath.Join(root, "told.json"), []byte(encoded(t, valid())), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(root, ActionFile)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../told.json", filepath.Join(root, ActionFile)); err != nil {
				t.Fatal(err)
			}
		},
		"its directory a link": func(t *testing.T, root string) {
			toldIn(t, filepath.Join(root, "elsewhere"), encoded(t, valid()))
			if err := os.Symlink("elsewhere/.frontseat", filepath.Join(root, ".frontseat")); err != nil {
				t.Fatal(err)
			}
		},
		"larger than a daemon writes": func(t *testing.T, root string) {
			toldIn(t, root, strings.Replace(encoded(t, valid()), `{`, `{"cleared":["`+strings.Repeat("a", actionAtMost)+`"],`, 1))
		},
		"naming a field it does not read": func(t *testing.T, root string) {
			toldIn(t, root, strings.Replace(encoded(t, valid()), `{`, `{"network":true,`, 1))
		},
		"a directory in its place": func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, ActionFile), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(way, func(t *testing.T) {
			root := actionRoot(t)
			lay(t, root)
			if code, did := ran(t, root); code != 127 || did {
				t.Errorf("an action whose file is %s ended %d, and ran: %v", way, code, did)
			}
		})
	}
	t.Run("the control: the file the daemon writes", func(t *testing.T) {
		root := actionRoot(t)
		toldIn(t, root, encoded(t, valid()))
		if code, did := ran(t, root); code != 0 || !did {
			t.Errorf("an action whose file the daemon wrote ended %d, and ran: %v", code, did)
		}
	})
	t.Run("the control: no file at all", func(t *testing.T) {
		root := actionRoot(t)
		if code, did := ran(t, root); code != 0 || !did {
			t.Errorf("an action whose root holds no file ended %d, and ran: %v", code, did)
		}
		if _, err := running(t, root, "", ".", "/bin/sh", "-c", "echo x > ../above"); err == nil {
			t.Error("an action whose root holds no file wrote above its root: it ran unconfined")
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(root), "above")); err == nil {
			t.Error("what an action whose root holds no file wrote above its root is there")
		}
	})
}

// An action is not confined by a Landlock older than restricts
// truncating a file (the third version), nor where the kernel was
// started without it: it is not run, saying why. The controls are the
// third version and every later one, each confining by what it has.
func TestAnActionIsNotConfinedByALandlockThatDoesNotRestrictTruncating(t *testing.T) {
	for abi, e := range map[uintptr]syscall.Errno{0: syscall.ENOSYS, 1: 0, 2: 0, 3: syscall.EOPNOTSUPP} {
		if _, _, err := rulesOf(abi, e); err == nil {
			t.Errorf("a Landlock of version %d (%v) confines an action", abi, e)
		}
	}
	for abi := uintptr(3); abi <= 10; abi++ {
		handled, scoped, err := rulesOf(abi, 0)
		if err != nil || handled&accessTruncate == 0 {
			t.Errorf("the control: a Landlock of version %d confines by %b, %v", abi, handled, err)
		}
		if (abi >= 6) != (scoped != 0) || (abi >= 9) != (handled&accessResolveUnix != 0) {
			t.Errorf("a Landlock of version %d handles %b and scopes %b", abi, handled, scoped)
		}
	}
}

// The command is started with its input and its two outputs, and no
// descriptor its confiner was started with or holds: a runner starts
// the confiner by a file it holds open, and the action is given nothing
// of it. The control is the confiner itself, which holds that file.
func TestACommandIsStartedWithNoDescriptorItsConfinerHolds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("an action is confined by Landlock and run on Linux alone")
	}
	root := actionRoot(t)
	held, err := os.Open(self(t))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	run := confiner(t, root, nil, encoded(t, valid()), ".", "/bin/sh", "-c", `for n in 3 4 5 6 7 8 9; do if [ -e /proc/self/fd/$n ]; then echo "$n is open"; fi; done; echo "parent holds $(readlink /proc/$PPID/fd/3)"`)
	run.ExtraFiles = []*os.File{held}
	out, err := run.CombinedOutput()
	if err != nil || strings.Contains(string(out), "is open") {
		t.Errorf("the command was started with more than its input and outputs: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "parent holds /") {
		t.Errorf("the control: the confiner holds nothing at its descriptor 3: %s", out)
	}
}

func TestSharedMemoryNeedsTheRunnerOption(t *testing.T) {
	if _, err := toldBy([]string{"/action/root", ".", "--private-shm=1", "--", "true"}); err == nil {
		t.Fatal("a request variable enabled shared memory")
	}
	if runtime.GOOS != "linux" {
		t.Skip("Landlock is Linux only")
	}
	root := actionRoot(t)
	file := filepath.Join("/dev/shm", "frontseat-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	defer os.Remove(file)
	for _, options := range [][]string{nil, {PrivateTmp}, {PrivateSHM}} {
		toldIn(t, root, encoded(t, valid()))
		line := Command(self(t), root, ".", nil, []string{"/bin/sh", "-c", `set -C; echo ok > "$1"`, "sh", file}, options...)
		run := exec.Command(line[0], line[1:]...)
		run.Dir = root
		run.Env = []string{"FRONTSEAT_ACTION_TEST=1", "FRONTSEAT_ACTION_TEST_TEMPORARIES=" + temporaries}
		if out, err := run.CombinedOutput(); (err == nil) != slices.Contains(options, PrivateSHM) {
			t.Fatalf("options %v: %v %s", options, err, out)
		}
	}
}

// Keep the socket within the Unix path limit even under a worker's TMPDIR.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}
