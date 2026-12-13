package runner

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"

	bbrunner "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/frontseat-dev/frontseat/common/confine"
)

// Confined is the runner of a runner sandbox: what the worker asks to run
// each action, over Buildbarn's runner protocol, in place of bb_runner.
// It runs a command only where it begins with Frontseat's confiner, as
// the daemon writes every action's (frontseat-confine, of a form installed
// at /bb), held to the action's own input root: any other command, as
// any client of the grid may send, is refused, never run as it is. It
// runs one action at a time, and keeps whatever an action starts beneath
// it (a subreaper), so that it ends all of it before the next, whatever
// the action's confiner did or had done to it.
type Confined struct {
	bbrunner.UnimplementedRunnerServer

	// Build is the slot's build directory, what the worker's paths are
	// relative to (/slot/build).
	Build string
	// Confiners is what a confiner's path begins with, its form after it
	// (confine.Confiners where it is empty).
	Confiners string
	// Temporaries is where a confiner makes an action's own temporary
	// directory (confine.Temporaries where it is empty).
	Temporaries string
	// PrivateTemporaries is whether Temporaries is this runner's alone,
	// no other runner's or program's, as a runner sandbox's /tmp is its
	// slot's: the confiner is then told so (confine.PrivateTemporaries),
	// and lets an action write all of it, and the runner empties it whole
	// between two actions. What starts the runner says it, never a
	// request.
	PrivateTemporaries bool

	// one runs one action at a time.
	one sync.Mutex
	// knowing is, by its path, whether each form of the confiner asked
	// knows private temporaries (confine.PrivateTemporaries); one is
	// asked once, and a form from before them says no.
	knowing map[string]bool
}

// ServeConfined serves the runner on a unix socket at listen until ctx
// ends. The runner is a subreaper from its start.
func ServeConfined(ctx context.Context, listen string, r *Confined) error {
	if err := subreaper(); err != nil {
		return err
	}
	if err := os.Remove(listen); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", listen)
	if err != nil {
		return err
	}
	return serveConfined(ctx, l, r)
}

// serveConfined serves the runner on a listener until ctx ends, and
// returns once every action it was running has returned: what it cleans
// up after one is done before the command that serves it ends.
func serveConfined(ctx context.Context, l net.Listener, r bbrunner.RunnerServer) error {
	server := grpc.NewServer(grpc.WaitForHandlers(true))
	bbrunner.RegisterRunnerServer(server, r)
	serving, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-serving.Done()
		server.Stop()
	}()
	err := server.Serve(l)
	stop()
	<-stopped
	return err
}

// CheckReadiness answers that a path of the build directory the worker
// names is there, as bb_runner does.
func (r *Confined) CheckReadiness(_ context.Context, request *bbrunner.CheckReadinessRequest) (*emptypb.Empty, error) {
	at, err := r.within(request.GetPath())
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(at); err != nil {
		return nil, status.Errorf(codes.Internal, "the path is not in the build directory: %v", cause(err))
	}
	return &emptypb.Empty{}, nil
}

// Run runs an action's command, where it is one the runner runs (confined),
// with the environment the request gives and nothing else, writing its
// output where the request says, and ends everything it left before it
// answers.
func (r *Confined) Run(ctx context.Context, request *bbrunner.RunRequest) (*bbrunner.RunResponse, error) {
	r.one.Lock()
	defer r.one.Unlock()
	// What an action before it left, were the runner ever to have been
	// left anything, is ended before it starts, and so is what it leaves.
	// Where what it left in the temporary directories cannot be removed,
	// nothing is run: the next action would read it. What this action
	// leaves that cannot be removed is found so before the next.
	if err := r.clear(); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	defer func() { _ = r.clear() }()
	root, err := r.within(request.GetInputRootDirectory())
	if err != nil {
		return nil, err
	}
	dir, err := within(root, request.GetWorkingDirectory())
	if err != nil {
		return nil, err
	}
	confiners := r.Confiners
	if confiners == "" {
		confiners = confine.Confiners
	}
	if err := confined(confiners, request.GetArguments(), dir, root); err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	// The confiner finds its root from where it runs, as the system says
	// it is: a link in the input tree that the working directory leads
	// through would take it elsewhere than the root checked above.
	if err := unlinked(root, dir); err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	stdout, err := r.output(request.GetStdoutPath())
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	stderr, err := r.output(request.GetStderrPath())
	if err != nil {
		return nil, err
	}
	defer stderr.Close()
	arguments := request.GetArguments()
	if r.PrivateTemporaries && r.knows(arguments[0]) {
		arguments = append([]string{arguments[0], confine.PrivateTemporaries}, arguments[1:]...)
	}
	command := exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	command.Dir = dir
	command.Env = make([]string, 0, len(request.GetEnvironmentVariables()))
	for name, value := range request.GetEnvironmentVariables() {
		if name != "PWD" {
			command.Env = append(command.Env, name+"="+value)
		}
	}
	// Where it runs, as the runner put it there, never as the request says.
	command.Env = append(command.Env, "PWD="+dir)
	command.Stdout, command.Stderr = stdout, stderr
	if err := command.Start(); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "starting the action: %v", err)
	}
	if err := command.Wait(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, status.Errorf(codes.Internal, "waiting for the action: %v", err)
		}
	}
	return &bbrunner.RunResponse{ExitCode: int64(command.ProcessState.ExitCode())}, nil
}

// knows is whether the confiner at a path knows private temporaries: a
// form from before them is told nothing of them, and runs its action as
// it ever did, refusing to be asked as a form from before them refuses
// anything but a spec. Each form is asked once, and its answer kept: an
// answer is what a form that ran said, yes and ending well, or ending
// otherwise. One that could not be run, as one not installed yet, or did
// not answer in time is told nothing, and asked again by the next
// action. The runner runs one action at a time, so nothing else reads or
// writes what is kept.
func (r *Confined) knows(confiner string) bool {
	if knows, asked := r.knowing[confiner]; asked {
		return knows
	}
	said, err := confine.Ask(confiner, "knows", confine.PrivateTemporaries)
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		return false
	}
	if r.knowing == nil {
		r.knowing = map[string]bool{}
	}
	r.knowing[confiner] = err == nil && said == "yes"
	return r.knowing[confiner]
}

// clear ends every process an action left, and then removes every
// action's temporary directory, and everything else in their directory
// where it is this runner's alone (PrivateTemporaries), whose actions
// write all of it: one action runs at a time, so none is a running
// action's, and what a killed action left is not read by the next. What
// it could not remove it says, by the directory.
func (r *Confined) clear() error {
	end()
	temporaries := r.Temporaries
	if temporaries == "" {
		temporaries = confine.Temporaries
	}
	return confine.Clear(temporaries, r.PrivateTemporaries)
}

// confined returns why a command is not one the runner runs: one that
// begins with a confiner installed with the runner, of a form (its 64
// hexadecimal digits) at the confiners' path, and no other program; then
// a spec; then the way up from where it runs to its root, which is the
// action's input root. What the confiner is told is its own to check;
// what reaches it is a command the confiner confines, to the root it was
// given.
func confined(confiners string, arguments []string, dir, root string) error {
	if len(arguments) < 4 || !strings.HasPrefix(arguments[0], confiners) || !form.MatchString(strings.TrimPrefix(arguments[0], confiners)) {
		return errors.New("an action's command begins with Frontseat's confiner, and this one does not: it is not run")
	}
	if !strings.HasPrefix(arguments[1], "{") {
		return errors.New("an action's confiner is given a spec, and this one is not: it is not run")
	}
	up := arguments[2]
	for _, step := range strings.Split(up, "/") {
		if step != ".." && step != "." {
			return errors.New("the way up to the action's root is not .. or . alone: it is not run")
		}
	}
	if filepath.Join(dir, up) != root {
		return errors.New("the way up from where the action runs leads elsewhere than its input root: it is not run")
	}
	return nil
}

// form is a confiner's form as its name holds it.
var form = regexp.MustCompile("^[0-9a-f]{64}$")

// unlinked returns why a directory beneath a root is not reached from it
// as it is written: a link on the way leads elsewhere.
func unlinked(root, dir string) error {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "the action's input root: %v", cause(err))
	}
	reached, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "where the action runs: %v", cause(err))
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || reached != filepath.Join(real, rel) {
		return errors.New("where the action runs is reached through a link, which leads elsewhere than its input root: it is not run")
	}
	return nil
}

// within is a path the worker gives, beneath the build directory.
func (r *Confined) within(path string) (string, error) {
	return within(r.Build, path)
}

// within is a path beneath a directory, refused where it would leave it.
func within(dir, path string) (string, error) {
	if path == "" {
		return dir, nil
	}
	if !filepath.IsLocal(path) {
		return "", status.Error(codes.InvalidArgument, "a path the request names is not beneath its directory")
	}
	return filepath.Join(dir, path), nil
}

// cause is why the system refused a path, without the path: a client of
// the grid wrote it, and a refusal does not repeat it.
func cause(err error) error {
	var at *fs.PathError
	if errors.As(err, &at) {
		return at.Err
	}
	return err
}

// output opens an output file of the action's, made anew in the build
// directory, as bb_runner makes one: never one that is there already.
func (r *Confined) output(path string) (*os.File, error) {
	at, err := r.within(path)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND|syscall.O_NOFOLLOW, 0o666)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "opening an output file of the action's: %v", cause(err))
	}
	return file, nil
}
