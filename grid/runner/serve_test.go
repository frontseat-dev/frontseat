package runner

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	bbrunner "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/common/confine"
)

// TestMain is the confiner where the runner starts this program as its
// confiner, told "run": what it does is what frontseat-confine does,
// without building it.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "run" {
		confine.Run()
	}
	os.Exit(m.Run())
}

// runningOn is a runner over a build directory of the test's that holds
// this program as its confiner (TestMain), as it holds frontseat-confine
// beside it: a copy of it in a directory of the test's own, which the
// runner is told is not its user's, as a runner sandbox sees the stack's.
func runningOn(t *testing.T) *Confined {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the runner runs on Linux alone")
	}
	if err := subreaper(); err != nil {
		t.Fatal(err)
	}
	build := t.TempDir()
	if err := os.MkdirAll(filepath.Join(build, "x", "root"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Confined{Build: build, Confiner: confinerOf(t), Temporaries: t.TempDir()}
	if err := r.hold(ground{from: filepath.Dir(filepath.Dir(r.Confiner)), runner: uint32(os.Geteuid()) + 1, descriptor: descriptor}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.program.Close() })
	return r
}

// confinerOf is a copy of this program, in a directory of the test's
// own that no one else may write.
func confinerOf(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "bb")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(dir, "frontseat-confine")
	if err := os.WriteFile(at, content, 0o755); err != nil {
		t.Fatal(err)
	}
	return at
}

// ran runs a command on a runner as a worker asks it, with the output
// files named, and says what it printed.
func ran(t *testing.T, r *Confined, output string, environment map[string]string, arguments ...string) (*bbrunner.RunResponse, string, error) {
	t.Helper()
	done, err := r.Run(context.Background(), &bbrunner.RunRequest{
		Arguments: arguments, EnvironmentVariables: environment,
		InputRootDirectory: "x/root", StdoutPath: "x/" + output + ".out", StderrPath: "x/" + output + ".err",
	})
	said, _ := os.ReadFile(filepath.Join(r.Build, "x", output+".out"))
	errs, _ := os.ReadFile(filepath.Join(r.Build, "x", output+".err"))
	return done, strings.TrimSpace(string(said) + string(errs)), err
}

// The action runs where it is told, with what it is told, its output
// where the worker reads it and its exit status answered, inside the
// confiner its runner holds: a plain command, as its client sent it,
// is refused a write above its root. The control is the same command
// writing inside its root, which is made.
func TestTheRunnersOwnConfinerIsStartedAroundEveryCommand(t *testing.T) {
	r := runningOn(t)
	done, said, err := ran(t, r, "control", map[string]string{"SAID": "it"}, "/bin/sh", "-c", `echo "$SAID in $(pwd)"; echo x > mine; exit 3`)
	if err != nil || done.GetExitCode() != 3 {
		t.Fatalf("the action ended %v %v, want exit 3: %s", done, err, said)
	}
	if want := "it in " + filepath.Join(r.Build, "x", "root"); said != want {
		t.Errorf("the action said %q, want %q", said, want)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "root", "mine")); err != nil {
		t.Errorf("the control: the action's write in its root was not made: %v", err)
	}
	done, said, err = ran(t, r, "above", nil, "/bin/sh", "-c", "echo x > ../above")
	if err != nil || done.GetExitCode() == 0 {
		t.Errorf("a plain command's write above its root ended %v %v: %s", done, err, said)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "above")); err == nil {
		t.Error("a plain command wrote above its root: it ran unconfined")
	}
}

// A command that names a confiner, as an earlier daemon's did, is an
// ordinary command: it runs inside the confiner the runner holds, and its
// write above its root is refused all the same, whatever the program it
// names does. The control is TestTheRunnersOwnConfinerIsStartedAroundEveryCommand's,
// a write in the root.
func TestACommandThatNamesAConfinerIsConfinedAsAnyOther(t *testing.T) {
	r := runningOn(t)
	// What an earlier daemon named: a confiner of a form, which here is a
	// program that runs what follows its spec and its way up, unconfined.
	named := filepath.Join(t.TempDir(), "frontseat-confine-"+strings.Repeat("ab", 32))
	if err := os.WriteFile(named, []byte("#!/bin/sh\nshift 2\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	done, said, err := ran(t, r, "named", nil, named, "{}", ".", "/bin/sh", "-c", "echo x > ../above")
	if err != nil || done.GetExitCode() == 0 {
		t.Errorf("a command naming a confiner wrote above its root, ending %v %v: %s", done, err, said)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "above")); err == nil {
		t.Error("a command naming a confiner wrote above its root: it chose what confined it")
	}
}

// The confiner is started with no environment of its own: what a request
// gives, a variable that shapes the Go runtime or the dynamic loader
// among it, reaches the action as data, and nothing of it, nor of the
// runner's own, is the confiner's. The control is the action, which is
// given each.
func TestTheConfinerIsStartedWithNothingOfTheRequestsEnvironment(t *testing.T) {
	r := runningOn(t)
	t.Setenv("RUNNERS", "the runner's own")
	request := map[string]string{"GODEBUG": "madvdontneed=1", "LD_PRELOAD": "/nowhere.so", "GOMAXPROCS": "1"}
	done, said, err := ran(t, r, "environment", request, "/bin/sh", "-c", `printf 'action:%s,%s,%s\n' "$GODEBUG" "$LD_PRELOAD" "$GOMAXPROCS"; tr '\0' '\n' < /proc/$PPID/environ | sed 's/^/confiner:/'`)
	if err != nil || done.GetExitCode() != 0 {
		t.Fatalf("the action ended %v %v: %s", done, err, said)
	}
	if !strings.Contains(said, "action:madvdontneed=1,/nowhere.so,1") {
		t.Errorf("the control: the action was not given what its request gives: %s", said)
	}
	if strings.Contains(said, "confiner:") {
		t.Errorf("the confiner was started with an environment: %s", said)
	}
}

// A runner holds its confiner as it was when it started, and only one
// whose path no one but its owner may write, which is not the runner's
// user, who every action runs as: one in a directory others may write,
// one the runner's user owns, a link, and one that is no file are each
// refused before it serves; a file put at its path once it holds it is
// not what it starts. The control is one held, which runs.
func TestAConfinerItsRunnerDidNotHoldIsNotRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the runner runs on Linux alone")
	}
	at := confinerOf(t)
	from := filepath.Dir(filepath.Dir(at))
	other := ground{from: from, runner: uint32(os.Geteuid()) + 1, descriptor: descriptor}
	for way, lay := range map[string]func(t *testing.T) (string, ground){
		"in a directory others may write": func(t *testing.T) (string, ground) {
			at := confinerOf(t)
			if err := os.Chmod(filepath.Dir(at), 0o777); err != nil {
				t.Fatal(err)
			}
			return at, ground{from: filepath.Dir(filepath.Dir(at)), runner: other.runner, descriptor: descriptor}
		},
		"of the runner's user": func(t *testing.T) (string, ground) {
			at := confinerOf(t)
			return at, ground{from: filepath.Dir(filepath.Dir(at)), runner: uint32(os.Geteuid()), descriptor: descriptor}
		},
		"a link": func(t *testing.T) (string, ground) {
			at := confinerOf(t)
			link := filepath.Join(filepath.Dir(at), "linked")
			if err := os.Symlink(at, link); err != nil {
				t.Fatal(err)
			}
			return link, ground{from: filepath.Dir(filepath.Dir(at)), runner: other.runner, descriptor: descriptor}
		},
		"no file": func(t *testing.T) (string, ground) {
			at := confinerOf(t)
			return filepath.Dir(at), ground{from: filepath.Dir(filepath.Dir(at)), runner: other.runner, descriptor: descriptor}
		},
	} {
		t.Run(way, func(t *testing.T) {
			at, on := lay(t)
			if err := (&Confined{Confiner: at}).hold(on); err == nil {
				t.Errorf("a confiner %s was held", way)
			}
		})
	}
	r := runningOn(t)
	// Put in its place once it is held: what is started is what was held.
	if err := os.Rename(r.Confiner, r.Confiner+".was"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.Confiner, []byte("#!/bin/sh\nshift 3\nwhile [ \"$1\" != -- ]; do shift; done\nshift\necho put in its place\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	done, said, err := ran(t, r, "replaced", nil, "/bin/sh", "-c", "echo x > ../above")
	if err != nil || done.GetExitCode() == 0 || strings.Contains(said, "put in its place") {
		t.Errorf("what was put at the confiner's path once it was held was started: %v %v: %s", done, err, said)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "above")); err == nil {
		t.Error("what was put at the confiner's path once it was held wrote above the root")
	}
	// A ground of the test's own, with nothing at /bb: the system the
	// test runs on may have a confiner there, as a runner sandbox does.
	if err := (&Confined{Build: t.TempDir()}).hold(ground{from: t.TempDir(), runner: other.runner, descriptor: descriptor}); err == nil {
		t.Error("a runner held a confiner at /bb, where the ground it was given has none")
	}
	held := &Confined{Confiner: at}
	if err := held.hold(other); err != nil {
		t.Errorf("the control: a confiner no one but its owner may write was refused: %v", err)
	}
}

// What an action killed before it could empty its temporary directory
// left there is gone before the next action runs, whatever its age: one
// action runs at a time, and the next reads none of it. The control is
// a directory not named as an action's, which stays.
func TestATemporaryDirectoryAnActionLeftIsGoneBeforeTheNextRuns(t *testing.T) {
	r := runningOn(t)
	for _, name := range []string{confine.TemporaryPrefix + "killed", "somebody-else"} {
		if err := os.MkdirAll(filepath.Join(r.Temporaries, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	check := `test ! -e "$AT/` + confine.TemporaryPrefix + `killed" && test -d "$AT/somebody-else" && echo cleared`
	done, err := r.Run(context.Background(), &bbrunner.RunRequest{
		Arguments: []string{"/bin/sh", "-c", check}, EnvironmentVariables: map[string]string{"AT": r.Temporaries},
		InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
	})
	if err != nil || done.GetExitCode() != 0 {
		said, _ := os.ReadFile(filepath.Join(r.Build, "x", "out"))
		t.Fatalf("the next action found what the killed one left, or the control gone: %q %v %v", said, done, err)
	}
}

// Nothing an action started runs once the runner has answered: not what
// it left in the background, nor what forked again and again, nor what
// outlived the confiner, killed. The control is the action's own word
// that each was running as it ended.
func TestNothingAnActionStartedOutlivesItsRun(t *testing.T) {
	r := runningOn(t)
	const left = `sleep 60 >/dev/null 2>&1 & echo $! > left
sh -c 'while :; do sh -c "sleep 60" >/dev/null 2>&1 & sleep 0.01; done' >/dev/null 2>&1 & echo $! > hopping
sleep 0.3; kill -0 $(cat left) && kill -0 $(cat hopping) && echo running
kill -KILL $PPID`
	started := time.Now()
	done, err := r.Run(context.Background(), &bbrunner.RunRequest{
		Arguments: []string{"/bin/sh", "-c", left}, InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
	})
	if err != nil {
		t.Fatal(err)
	}
	if said, _ := os.ReadFile(filepath.Join(r.Build, "x", "out")); !strings.Contains(string(said), "running") {
		t.Fatalf("the action did not leave its processes running, so this test proves nothing: %q (exit %d)", said, done.GetExitCode())
	}
	if took := time.Since(started); took > 30*time.Second {
		t.Fatalf("the run took %s", took)
	}
	if beneath := descendants("/proc", os.Getpid()); len(beneath) > 0 {
		t.Errorf("what the action started runs on after it: %v", beneath)
	}
	for _, name := range []string{"left", "hopping"} {
		pid, _ := os.ReadFile(filepath.Join(r.Build, "x", "root", name))
		if n, err := strconv.Atoi(strings.TrimSpace(string(pid))); err == nil {
			if _, err := os.Stat("/proc/" + strconv.Itoa(n)); err == nil {
				t.Errorf("the action's %s process, %d, runs on", name, n)
			}
		}
	}
}

// Where the action runs is reached from its root as it is written: one
// reached through a link in the input tree, which would take the
// confiner's root elsewhere, is refused, and nothing is run. The control
// is a directory of its own, whose action is run. The action is told
// where it runs as the runner put it there, whatever the request says.
func TestWhereAnActionRunsIsWhatTheRunnerChecked(t *testing.T) {
	r := runningOn(t)
	root := filepath.Join(r.Build, "x", "root")
	if err := os.Mkdir(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../..", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	run := func(output, dir string) (*bbrunner.RunResponse, error) {
		return r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments: []string{"/bin/sh", "-c", `echo "$PWD" > ` + filepath.Join("..", output+".said")}, WorkingDirectory: dir,
			EnvironmentVariables: map[string]string{"PWD": "/proc/self/cwd"},
			InputRootDirectory:   "x/root", StdoutPath: "x/" + output + ".out", StderrPath: "x/" + output + ".err",
		})
	}
	if _, err := run("control", "real"); err != nil {
		t.Fatalf("a directory of the root's own was refused: %v", err)
	}
	if said, _ := os.ReadFile(filepath.Join(root, "control.said")); strings.TrimSpace(string(said)) != filepath.Join(root, "real") {
		t.Errorf("the action was told it runs in %q, want where the runner put it", said)
	}
	if _, err := run("linked", "link"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a directory reached through a link was answered %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "linked.said")); err == nil {
		t.Error("an action whose directory is reached through a link ran")
	}
}

// An action held to a root has one temporary directory of its worker,
// emptied before it runs: a runner that cannot empty it runs nothing, and
// says so by the directory, so no action reads what another left. The
// control is a leftover it can remove, after which the action runs.
func TestTheRunnerRunsNothingWhereItCannotEmptyTheTemporaryDirectory(t *testing.T) {
	r := runningOn(t)
	if os.Geteuid() == 0 {
		t.Skip("root removes what a mode keeps from others, so nothing here is left")
	}
	left := filepath.Join(r.Temporaries, confine.TemporaryPrefix+"left", "kept")
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "file"), []byte("another action's"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		_, err := r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments: []string{"/bin/true"}, InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
		})
		return err
	}
	if err := os.Chmod(left, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(left, 0o755) })
	if err := run(); err == nil || !strings.Contains(err.Error(), r.Temporaries) {
		t.Errorf("an action ran where another's file was left in the temporary directory: %v, want it refused naming the directory", err)
	}
	if err := os.Chmod(left, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Errorf("the control: an action was refused where what was left could be removed: %v", err)
	}
}

// A runner that is ending returns only once every action it was running
// has returned, whatever cleaning up after it had to be done: the
// command that serves it does not end beneath one. The control is the
// action let go of, after which it returns.
func TestARunnerEndsOnlyOnceTheActionItRanHasReturned(t *testing.T) {
	r := &Confined{Build: t.TempDir(), Temporaries: t.TempDir()}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(context.Background())
	defer end()
	served := make(chan error, 1)
	entered := make(chan struct{})
	go func() { served <- serveConfined(ctx, listener, entering{r, entered}) }()
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The action is held where it begins, as one under way is.
	r.one.Lock()
	asked := make(chan struct{})
	go func() {
		defer close(asked)
		_, _ = bbrunner.NewRunnerClient(conn).Run(context.Background(), &bbrunner.RunRequest{InputRootDirectory: "x/root"})
	}()
	// The action is under way, in Run, before the runner is told to end.
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the action was not asked for")
	}
	end()
	select {
	case err := <-served:
		r.one.Unlock()
		t.Fatalf("the runner ended, %v, while the action it ran had not returned", err)
	case <-time.After(500 * time.Millisecond):
	}
	r.one.Unlock()
	select {
	case <-served:
	case <-time.After(10 * time.Second):
		t.Fatal("the control: the action returned, and the runner did not end")
	}
	<-asked
}

// entering is a runner that says when an action has entered its Run.
type entering struct {
	*Confined
	entered chan struct{}
}

func (e entering) Run(ctx context.Context, request *bbrunner.RunRequest) (*bbrunner.RunResponse, error) {
	close(e.entered)
	return e.Confined.Run(ctx, request)
}

// A runner whose temporaries are its own tells the confiner so, and the
// action writes all of /tmp; and it empties its temporaries whole before
// an action runs and after: what another left, whatever its name, and a
// link, which is removed and not followed. The control is a runner not
// told so: the action is refused /tmp, and what is not named as an
// action's stays.
func TestARunnerWhoseTemporariesAreItsOwnTellsTheConfinerAndEmptiesThemWhole(t *testing.T) {
	for _, private := range []bool{true, false} {
		r := runningOn(t)
		r.PrivateTemporaries = private
		kept := filepath.Join(t.TempDir(), "kept")
		if err := os.WriteFile(kept, []byte("not the runner's"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(r.Temporaries, "somebody-else"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(kept, filepath.Join(r.Temporaries, "link")); err != nil {
			t.Fatal(err)
		}
		written := filepath.Join(os.TempDir(), "written-"+strconv.FormatInt(time.Now().UnixNano(), 10))
		t.Cleanup(func() { os.Remove(written) })
		done, said, err := ran(t, r, "private", nil, "/bin/sh", "-c", "echo x > "+written)
		if err != nil {
			t.Fatalf("private %v: the action ended %v %v: %s", private, done, err, said)
		}
		left, _ := os.ReadDir(r.Temporaries)
		if wrote := done.GetExitCode() == 0; wrote != private {
			t.Errorf("private %v: the action wrote %s: %v (%s)", private, written, wrote, said)
		}
		if want := map[bool]int{true: 0, false: 2}[private]; len(left) != want {
			t.Errorf("private %v: %d were left in the runner's temporaries after it, want %d", private, len(left), want)
		}
		if content, err := os.ReadFile(kept); err != nil || string(content) != "not the runner's" {
			t.Errorf("private %v: what a link in the temporaries led to was followed: %q %v", private, content, err)
		}
	}
}

func TestRunnerClearsOnlyPrivateSharedMemory(t *testing.T) {
	outside := t.TempDir()
	kept := filepath.Join(outside, "kept")
	if err := os.WriteFile(kept, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	shm := t.TempDir()
	link := filepath.Join(shm, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	r := &Confined{Temporaries: t.TempDir()}
	if err := r.clearFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal(err)
	}
	r.shm = shm
	if err := r.clearFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("shared memory survived cleanup")
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "kept" {
		t.Fatal("followed link outside shared memory")
	}
	if err := os.WriteFile(filepath.Join(shm, "stale"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.clearFiles(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(shm); err != nil || len(entries) > 0 {
		t.Fatal("left a file for the next action")
	}
	r.shm = kept
	if err := r.clearFiles(); err == nil {
		t.Fatal("accepted failed cleanup")
	}
}

func TestPrivateSharedMemoryRequiresADedicatedMount(t *testing.T) {
	const mount = "22 21 0:50 / /dev/shm rw,nosuid,nodev,noexec,relatime - tmpfs shm rw"
	if !privateMount(mount) {
		t.Fatal("dedicated mount refused")
	}
	for _, bad := range []string{"", mount + "\n" + mount, mount + "\n23 22 0:51 / /dev/shm/nested rw - tmpfs shm rw",
		strings.Replace(mount, "rw,", "ro,", 1), strings.Replace(mount, "noexec", "exec", 1),
		strings.Replace(mount, "tmpfs", "ext4", 1), strings.Replace(mount, " / ", " /sub ", 1)} {
		if privateMount(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
