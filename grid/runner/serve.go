package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
// It runs every command confined: around the command its client sent,
// which names no confiner, it starts its own (frontseat-confine,
// installed with it at /bb, of its build), held open from before it
// served, told the action's own input root, so that no command, as any
// client of the grid may send, runs as it is, and no request says what
// confines its action, nor skips it. It runs one action at a time, and
// keeps whatever an action starts beneath it (a subreaper), so that it
// ends all of it before the next, whatever the action's confiner did or
// had done to it.
type Confined struct {
	bbrunner.UnimplementedRunnerServer

	// Build is the slot's build directory, what the worker's paths are
	// relative to (/slot/build).
	Build string
	// Confiner is the confiner the runner starts around every command
	// (confine.Confiner where it is empty), taken by Hold before the
	// runner serves and run as it was then.
	Confiner string
	// Temporaries is where a confiner makes an action's own temporary
	// directory (confine.Temporaries where it is empty).
	Temporaries string
	// PrivateTemporaries is whether Temporaries is this runner's alone,
	// no other runner's or program's, as a runner sandbox's /tmp is its
	// slot's: the confiner is then told so (confine.PrivateTmp), and lets
	// an action write all of it, and the runner empties it whole between
	// two actions. What starts the runner says it, never a request.
	PrivateTemporaries bool
	// PrivateSHM asserts that the runtime gives this runner an exclusive
	// shared memory mount. Never set from an action or its environment.
	PrivateSHM bool
	shm        string

	// one runs one action at a time.
	one sync.Mutex
	// program is the confiner as Hold opened it; nil until it has.
	program *os.File
}

// Hold takes the confiner the runner starts around every command, once,
// before the runner serves, and returns why it is not one a runner
// takes. What confines every action is the runner's own, of its build,
// at one path beside it: the operator's, by where the runner is
// installed, and never a client's of the grid, whose request names none.
// So it is held to what only whoever installed it could have put there,
// and to what was there when the runner started.
//
// It is held whole: its path is absolute and clean, leads through no
// link and is none, and neither it nor any directory on the way to it,
// from the system's root down, may be written by its group or by
// others; and it is a file the runner's user does not own, since every
// action runs as that user, and an action that could change it would
// choose what confines the next. Seen in a sandbox of rootless Podman,
// the file the stack's root owns is owned by no user the sandbox maps,
// which is no user of its. A sticky directory others write does not
// do: whoever owns an entry of it may put another in its place.
//
// It is opened here and started by what was opened (/proc/self/fd/3 of
// the process started, which is this file whatever is at its path by
// then: a rename or another file put there changes nothing), so the
// runner needs a /proc that names its own descriptors, and a file the
// system lets it execute: where either is not so, it says so here, by
// name, and not at its first action. A refusal repeats no path.
func (r *Confined) Hold() error {
	if r.PrivateSHM {
		if err := checkSharedMemory(); err != nil {
			return err
		}
		r.shm = confine.SharedMemory
	}
	return r.hold(ground{from: "/", runner: uint32(os.Geteuid()), descriptor: descriptor})
}

// The launcher guarantees an exclusive IPC namespace. Refuse to take
// ownership of an existing directory or a populated mount by mistake.
func checkSharedMemory() error {
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	if !privateMount(string(mounts)) {
		return errors.New("private shared memory requires a dedicated noexec tmpfs at /dev/shm")
	}
	entries, err := os.ReadDir(confine.SharedMemory)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("private shared memory is not empty at runner startup")
	}
	return nil
}

func privateMount(mounts string) bool {
	found := false
	for line := range strings.SplitSeq(mounts, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		fields := strings.Fields(left)
		if !ok || len(fields) < 6 {
			continue
		}
		if strings.HasPrefix(fields[4], confine.SharedMemory+"/") {
			return false
		}
		if fields[4] != confine.SharedMemory {
			continue
		}
		if found || fields[3] != "/" || !strings.HasPrefix(right, "tmpfs ") {
			return false
		}
		for _, option := range []string{"rw", "nodev", "nosuid", "noexec"} {
			if !strings.Contains(","+fields[5]+",", ","+option+",") {
				return false
			}
		}
		found = true
	}
	return found
}

// ground is what a runner holds its confiner against: the directory its
// path is held from down (the system's root), the user the runner runs
// as, which every action it runs is too, and how the system names a
// file the runner holds open. A test says others: its directories are
// beneath one others write, and it owns what it makes.
type ground struct {
	from       string
	runner     uint32
	descriptor func(*os.File) string
}

// descriptor is the system's name for a file the runner holds open, by
// which it starts one (Run) whatever is at the file's path by then.
func descriptor(file *os.File) string {
	return "/proc/self/fd/" + strconv.Itoa(int(file.Fd()))
}

// hold is Hold, on the ground it is told.
func (r *Confined) hold(on ground) error {
	at := r.Confiner
	if at == "" {
		at = confine.Confiner
	}
	file, info, err := whole(on, at)
	if err != nil {
		return fmt.Errorf("the runner's confiner %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		file.Close()
		return errors.New("the runner's confiner is no executable file")
	}
	if owner, known := ownerOf(info); !known || owner == on.runner {
		file.Close()
		return errors.New("the runner's confiner is the runner's user's, which every action runs as: an action could change what confines the next")
	}
	if err := runnable(on.descriptor(file), info); err != nil {
		file.Close()
		return err
	}
	r.program = file
	return nil
}

// whole opens what is at a path a runner holds, and says what it is,
// where the path is whole: absolute and clean beneath from, itself no
// link and leading through none, and it and every directory on the way
// to it, from from down, not its group's or others' to write. Otherwise
// why not, without the path. What it opened is what it looked at: the
// path is not followed again.
func whole(by ground, at string) (*os.File, fs.FileInfo, error) {
	beneath, err := filepath.Rel(by.from, at)
	if !filepath.IsAbs(at) || filepath.Clean(at) != at || err != nil || !filepath.IsLocal(beneath) || beneath == "." {
		return nil, nil, errors.New("is at no plain absolute path")
	}
	file, err := os.OpenFile(at, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("could not be opened, or is a link: %w", cause(err))
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, fmt.Errorf("could not be looked at: %w", cause(err))
	}
	on := by.from
	for _, step := range append([]string{""}, strings.Split(beneath, string(filepath.Separator))...) {
		on = filepath.Join(on, step)
		each, err := os.Lstat(on)
		if err != nil {
			file.Close()
			return nil, nil, fmt.Errorf("could not be reached: %w", cause(err))
		}
		if on == at {
			// The path leads to what was opened, and through no link:
			// each directory before it was looked at as one.
			if !os.SameFile(each, info) {
				file.Close()
				return nil, nil, errors.New("is a link, or was put there as it was looked at")
			}
		} else if !each.IsDir() {
			file.Close()
			return nil, nil, errors.New("is reached through a link, or through what is no directory")
		}
		if each.Mode().Perm()&0o022 != 0 {
			file.Close()
			return nil, nil, errors.New("may be written by others than its owner, or is in a directory that may: whoever may write there would choose it")
		}
	}
	return file, info, nil
}

// runnable returns why the runner cannot start a program by the file it
// opened (Run): the system does not name the runner's descriptors
// where a runner's are named (/proc/self/fd), as that file, or does not
// let the runner execute it, as where it is on a filesystem nothing is
// executed from.
func runnable(by string, info fs.FileInfo) error {
	if named, err := os.Stat(by); err != nil || !os.SameFile(named, info) {
		return errors.New("the runner cannot start its confiner by the file it opened: /proc/self/fd does not name the runner's own descriptors here, and a runner is served where it does")
	}
	if err := syscall.Access(by, 1); err != nil {
		return fmt.Errorf("the runner's confiner is not the runner's to execute, by the file it opened: %w", err)
	}
	return nil
}

// ownerOf is the user that owns what was looked at, where the system
// says.
func ownerOf(info fs.FileInfo) (uint32, bool) {
	stat, is := info.Sys().(*syscall.Stat_t)
	if !is {
		return 0, false
	}
	return stat.Uid, true
}

// ServeConfined serves the runner on a unix socket at listen until ctx
// ends. The runner is a subreaper from its start, and holds its
// confiner (Hold) before it serves.
func ServeConfined(ctx context.Context, listen string, r *Confined) error {
	if err := r.Hold(); err != nil {
		return err
	}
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

// Run runs an action's command, as its client sent it, inside the
// confiner the runner holds, told the request's environment as data and
// started with none of its own, writing its output where the request
// says, and ends everything it left before it answers.
func (r *Confined) Run(ctx context.Context, request *bbrunner.RunRequest) (*bbrunner.RunResponse, error) {
	r.one.Lock()
	defer r.one.Unlock()
	if r.program == nil {
		return nil, status.Error(codes.Internal, "the runner did not take its confiner before it served (Hold): nothing is run")
	}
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
	if len(request.GetArguments()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "the action names no command")
	}
	// The confiner finds its root from where it runs, as the system says
	// it is: a link in the input tree that the working directory leads
	// through would take it elsewhere than the root checked here, and the
	// root it is told is the root as the system says it is.
	real, err := unlinked(root, dir)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	up, err := filepath.Rel(dir, root)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "where the action runs is not beneath its input root")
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
	// The confiner the runner holds, as Hold opened it: the first file
	// the process is started with beyond its output, by which it is
	// started, whatever its path names now. Every command is the
	// action's own, whatever it is, a confiner's path among it: it runs
	// inside this one.
	var options []string
	if r.shm != "" {
		options = append(options, confine.PrivateSHM)
	}
	if r.PrivateTemporaries {
		options = append(options, confine.PrivateTmp)
	}
	arguments := confine.Command("/proc/self/fd/3", real, filepath.ToSlash(up), request.GetEnvironmentVariables(), request.GetArguments(), options...)
	command := exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	command.Dir = dir
	// None, and not the runner's: Go starts a command told nil with its
	// parent's environment.
	command.Env = []string{}
	command.Stdout, command.Stderr, command.ExtraFiles = stdout, stderr, []*os.File{r.program}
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

// clear ends every process an action left, and then removes every
// action's temporary directory: one action runs at a time, so none is a
// running action's, and one a killed action could not empty is not read
// by the next. What it could not remove it says, by the directory.
func (r *Confined) clear() error {
	end()
	return r.clearFiles()
}

func (r *Confined) clearFiles() error {
	if r.shm != "" {
		if err := confine.Clear(r.shm, true); err != nil {
			return err
		}
	}
	temporaries := r.Temporaries
	if temporaries == "" {
		temporaries = confine.Temporaries
	}
	return confine.Clear(temporaries, r.PrivateTemporaries)
}

// unlinked returns a root as the system says it is, or why a directory
// beneath it is not reached from it as it is written: a link on the way
// leads elsewhere.
func unlinked(root, dir string) (string, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", status.Errorf(codes.InvalidArgument, "the action's input root: %v", cause(err))
	}
	reached, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", status.Errorf(codes.InvalidArgument, "where the action runs: %v", cause(err))
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || reached != filepath.Join(real, rel) {
		return "", errors.New("where the action runs is reached through a link, which leads elsewhere than its input root: it is not run")
	}
	return real, nil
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
