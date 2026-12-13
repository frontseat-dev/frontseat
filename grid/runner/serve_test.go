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

// aForm is a confiner's form, as its name holds it.
var aForm = strings.Repeat("ab", 32)

// A command is run only where it begins with a confiner of a form, then
// a spec, then the way up to the action's own input root. The control is
// that command, which is run.
func TestOnlyAConfinedCommandIsRun(t *testing.T) {
	const confiners = "/bb/frontseat-confine-"
	root, dir := "/slot/build/x/root", "/slot/build/x/root/repo/module"
	control := []string{confiners + aForm, "{}", "../..", "go", "build"}
	if err := confined(confiners, control, dir, root); err != nil {
		t.Fatalf("a confined command was refused: %v", err)
	}
	for name, arguments := range map[string][]string{
		"another program":            {"/bin/sh", "-c", "anything", "x"},
		"a confiner of no form":      {confiners + "x", "{}", "../..", "go"},
		"a confiner elsewhere":       {"/tmp/frontseat-confine-" + aForm, "{}", "../..", "go"},
		"a confiner told no spec":    {confiners + aForm, "install", "/bb", "x"},
		"a confiner told a word":     {confiners + aForm, "at", "/", "x"},
		"a way up that is no way up": {confiners + aForm, "{}", "../x", "go"},
		"a way up beyond the root":   {confiners + aForm, "{}", "../../..", "go"},
		"a way up short of the root": {confiners + aForm, "{}", "..", "go"},
		"a confiner with no command": {confiners + aForm, "{}", "../.."},
		"nothing":                    nil,
	} {
		if err := confined(confiners, arguments, dir, root); err == nil {
			t.Errorf("%s was run: %q", name, arguments)
		}
	}
}

// knowing is a confiner of the test's that knows private temporaries:
// asked, it says so, noting that it was asked in a file beside it; told,
// it sets TOLD to private.
const knowing = "#!/bin/sh\nif [ \"$1\" = knows ]; then echo asked >> \"$0.asked\"; [ \"$2\" = " + confine.PrivateTemporaries + " ] && echo yes; exit 0; fi\nif [ \"$1\" = " + confine.PrivateTemporaries + " ]; then TOLD=private; shift; fi\nexport TOLD\nshift 2\n\"$@\"\n"

// older is a confiner of a form from before private temporaries: told
// anything but a spec, the way up and a command, it fails, as one did,
// noting that it was in a file beside it.
const older = "#!/bin/sh\ncase \"$1\" in {*) ;; *) echo asked >> \"$0.asked\"; echo not a spec >&2; exit 127;; esac\nshift 2\n\"$@\"\n"

// runningOn is a runner over a build directory of the test's, whose
// confiners are a program of the test's that runs what it is told after
// the spec and the way up as its child, as a confiner does once it has
// confined it, with TOLD set to private where it was told its
// temporaries are its slot's alone (confine.PrivateTemporaries).
func runningOn(t *testing.T) (*Confined, string) {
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
	confiners := filepath.Join(t.TempDir(), "frontseat-confine-")
	if err := os.WriteFile(confiners+aForm, []byte(knowing), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Confined{Build: build, Confiners: confiners, Temporaries: t.TempDir()}, confiners + aForm
}

// The action runs where it is told, with what it is told, its output
// where the worker reads it and its exit status answered; a command that
// is not confined is refused and not run.
func TestTheRunnerRunsAConfinedActionAndRefusesAnother(t *testing.T) {
	r, confiner := runningOn(t)
	run := func(output string, arguments ...string) (*bbrunner.RunResponse, error) {
		return r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments: arguments, EnvironmentVariables: map[string]string{"SAID": "it"},
			InputRootDirectory: "x/root", StdoutPath: "x/" + output + ".out", StderrPath: "x/" + output + ".err",
		})
	}
	done, err := run("control", confiner, "{}", ".", "/bin/sh", "-c", `echo "$SAID in $(pwd)"; exit 3`)
	if err != nil || done.GetExitCode() != 3 {
		t.Fatalf("the action ended %v %v, want exit 3", done, err)
	}
	if said, _ := os.ReadFile(filepath.Join(r.Build, "x", "control.out")); strings.TrimSpace(string(said)) != "it in "+filepath.Join(r.Build, "x", "root") {
		t.Errorf("the action said %q", said)
	}
	_, err = run("refused", "/bin/sh", "-c", "echo ran > ran", "x")
	if status.Code(err) != codes.PermissionDenied {
		t.Errorf("a command with no confiner was answered %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "root", "ran")); err == nil {
		t.Error("a command with no confiner ran")
	}
}

// What an action killed before it could empty its temporary directory
// left there is gone before the next action runs, whatever its age: one
// action runs at a time, and the next reads none of it. The control is
// a directory not named as an action's, which stays.
func TestATemporaryDirectoryAnActionLeftIsGoneBeforeTheNextRuns(t *testing.T) {
	r, confiner := runningOn(t)
	for _, name := range []string{confine.TemporaryPrefix + "killed", "somebody-else"} {
		if err := os.MkdirAll(filepath.Join(r.Temporaries, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	check := `test ! -e "$AT/` + confine.TemporaryPrefix + `killed" && test -d "$AT/somebody-else" && echo cleared`
	done, err := r.Run(context.Background(), &bbrunner.RunRequest{
		Arguments: []string{confiner, "{}", ".", "/bin/sh", "-c", check}, EnvironmentVariables: map[string]string{"AT": r.Temporaries},
		InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
	})
	if err != nil || done.GetExitCode() != 0 {
		said, _ := os.ReadFile(filepath.Join(r.Build, "x", "out"))
		t.Fatalf("the next action found what the killed one left, or the control gone: %q %v %v", said, done, err)
	}
}

// A runner whose temporaries are its own tells the confiner so, before
// the spec, and empties them whole before an action runs and after: what
// another left, whatever its name, and a link, which is removed and not
// followed. The control is a runner not told so: the confiner is told
// nothing, and what is not named as an action's stays.
func TestARunnerWhoseTemporariesAreItsOwnTellsTheConfinerAndEmptiesThemWhole(t *testing.T) {
	for _, private := range []bool{true, false} {
		r, confiner := runningOn(t)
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
		done, err := r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments:            []string{confiner, "{}", ".", "/bin/sh", "-c", `echo "told=$TOLD found=$(ls -A "$AT" | tr '\n' ' ')"; echo x > "$AT/written"`},
			EnvironmentVariables: map[string]string{"AT": r.Temporaries}, InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
		})
		said, _ := os.ReadFile(filepath.Join(r.Build, "x", "out"))
		if err != nil || done.GetExitCode() != 0 {
			t.Fatalf("private %v: the action ended %v %v: %q", private, done, err, said)
		}
		left, _ := os.ReadDir(r.Temporaries)
		want, wantLeft := "told=private found=", 0
		if !private {
			want, wantLeft = "told= found=link somebody-else ", 3
		}
		if got := strings.TrimSpace(string(said)); got != strings.TrimSpace(want) || len(left) != wantLeft {
			t.Errorf("private %v: the action said %q, want %q, and %d were left after it, want %d", private, got, want, len(left), wantLeft)
		}
		if content, err := os.ReadFile(kept); err != nil || string(content) != "not the runner's" {
			t.Errorf("private %v: what a link led to is %q (%v)", private, content, err)
		}
	}
}

// A runner whose temporaries are its own asks each form of the confiner
// once whether it knows them, and tells only one that does: a form from
// before them, which says no, runs its action as it ever did, and one
// that knows is told, asked once however many actions it runs. One that
// could not be asked, not installed yet, is asked again once it is.
func TestARunnerTellsOnlyAConfinerThatKnowsPrivateTemporaries(t *testing.T) {
	r, knows := runningOn(t)
	r.PrivateTemporaries = true
	before := filepath.Join(filepath.Dir(knows), "frontseat-confine-"+strings.Repeat("cd", 32))
	if err := os.WriteFile(before, []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(confiner, output string) string {
		t.Helper()
		done, err := r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments:          []string{confiner, "{}", ".", "/bin/sh", "-c", `echo "told=$TOLD"`},
			InputRootDirectory: "x/root", StdoutPath: "x/" + output + ".out", StderrPath: "x/" + output + ".err",
		})
		said, _ := os.ReadFile(filepath.Join(r.Build, "x", output+".out"))
		failed, _ := os.ReadFile(filepath.Join(r.Build, "x", output+".err"))
		if err != nil || done.GetExitCode() != 0 {
			t.Fatalf("the action ended %v %v: %q %q", done, err, said, failed)
		}
		return strings.TrimSpace(string(said))
	}
	for _, output := range []string{"first", "second"} {
		if got := run(before, "before-"+output); got != "told=" {
			t.Errorf("a form from before private temporaries said %q, want told nothing", got)
		}
		if got := run(knows, output); got != "told=private" {
			t.Errorf("a form that knows private temporaries said %q, want told", got)
		}
	}
	for _, form := range []string{before, knows} {
		if noted, _ := os.ReadFile(form + ".asked"); strings.Count(string(noted), "asked") != 1 {
			t.Errorf("%s was asked %d times, want once", filepath.Base(form), strings.Count(string(noted), "asked"))
		}
	}
	later := filepath.Join(filepath.Dir(knows), "frontseat-confine-"+strings.Repeat("ef", 32))
	if r.knows(later) {
		t.Error("a form not installed was taken to know private temporaries")
	}
	if err := os.WriteFile(later, []byte(knowing), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := run(later, "later"); got != "told=private" {
		t.Errorf("a form that knows, installed after it was asked, said %q, want told", got)
	}
}

// Nothing an action started runs once the runner has answered: not what
// it left in the background, nor what forked again and again, nor what
// outlived the confiner, killed. The control is the action's own word
// that each was running as it ended.
func TestNothingAnActionStartedOutlivesItsRun(t *testing.T) {
	r, confiner := runningOn(t)
	const left = `sleep 60 >/dev/null 2>&1 & echo $! > left
sh -c 'while :; do sh -c "sleep 60" >/dev/null 2>&1 & sleep 0.01; done' >/dev/null 2>&1 & echo $! > hopping
sleep 0.3; kill -0 $(cat left) && kill -0 $(cat hopping) && echo running
kill -KILL $PPID`
	started := time.Now()
	done, err := r.Run(context.Background(), &bbrunner.RunRequest{
		Arguments: []string{confiner, "{}", ".", "/bin/sh", "-c", left}, InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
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
	r, confiner := runningOn(t)
	root := filepath.Join(r.Build, "x", "root")
	if err := os.Mkdir(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../..", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	run := func(output, dir string) (*bbrunner.RunResponse, error) {
		return r.Run(context.Background(), &bbrunner.RunRequest{
			Arguments: []string{confiner, "{}", "..", "/bin/sh", "-c", `echo "$PWD" > ` + filepath.Join(r.Build, "x", output+".said")}, WorkingDirectory: dir,
			EnvironmentVariables: map[string]string{"PWD": "/proc/self/cwd"},
			InputRootDirectory:   "x/root", StdoutPath: "x/" + output + ".out", StderrPath: "x/" + output + ".err",
		})
	}
	if _, err := run("control", "real"); err != nil {
		t.Fatalf("a directory of the root's own was refused: %v", err)
	}
	if said, _ := os.ReadFile(filepath.Join(r.Build, "x", "control.said")); strings.TrimSpace(string(said)) != filepath.Join(root, "real") {
		t.Errorf("the action was told it runs in %q, want where the runner put it", said)
	}
	if _, err := run("linked", "link"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a directory reached through a link was answered %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Join(r.Build, "x", "linked.said")); err == nil {
		t.Error("an action whose directory is reached through a link ran")
	}
}

// An action held to a root has one temporary directory of its worker,
// emptied before it runs: a runner that cannot empty it runs nothing, and
// says so by the directory, so no action reads what another left. The
// control is a leftover it can remove, after which the action runs.
func TestTheRunnerRunsNothingWhereItCannotEmptyTheTemporaryDirectory(t *testing.T) {
	r, confiner := runningOn(t)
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
			Arguments: []string{confiner, "{}", ".", "/bin/true"}, InputRootDirectory: "x/root", StdoutPath: "x/out", StderrPath: "x/err",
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
