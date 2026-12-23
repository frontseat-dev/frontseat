// Package program runs a program where the build daemon runs. Each run
// gets a fresh directory with its declared sources, tools and any outputs
// brought from the grid. The directory is removed when the program exits
// or the caller stops it.
package program

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	execport "github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/here"
	"github.com/frontseat-dev/frontseat/build/engine/exec/stage"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// Bringer brings programs to where the daemon is.
type Bringer struct {
	// Grid writes a directory the grid holds here.
	Grid execport.Materializing
	// Kept is the directory what is brought is kept in, each program in
	// a directory of its own, for as long as it runs.
	Kept string
	// Platform is the workers' platform: what they built runs here only
	// where the daemon is on the same.
	Platform map[string]string
	Snapshot *source.Snapshot
	Tools    *tools.Provisioner
	Excerpts plan.Excerpter
}

// Brought is a program brought here, ready to start.
type Brought struct {
	// Label is the action that is the program.
	Label string
	// dir is all that was brought and all the program is given to write:
	// its root, as the action would have had it on a worker, and its
	// temporary files. It is removed with the program.
	dir string
	// program is the file to start, arguments what it is given first,
	// directory where it runs and environment its whole environment.
	program     string
	arguments   []string
	directory   string
	environment []string
}

// Bring writes what a program reads of what other actions left where
// the daemon is, each thing where it sits in the action's root, and
// finds the program among it. repository is the directory of the
// action's repository in the workspace. What is returned is removed by
// its Remove, or by Start's program ending.
func (b Bringer) Bring(ctx context.Context, repository string, action plan.Action, left map[string]execport.Held) (brought *Brought, err error) {
	label := action.Label.String()
	arguments := action.Declared.GetCommand().GetArguments()
	if !action.IsProgram() || len(arguments) == 0 {
		return nil, fmt.Errorf("%s is no program", label)
	}
	prepared := action.HasSources() || len(action.Declared.GetTools()) > 0
	if !prepared || len(left) != 0 {
		if err := tools.RunsHere(label+" was built for the workers'", b.Platform); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(b.Kept, 0o755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(b.Kept, "program-")
	if err != nil {
		return nil, err
	}
	// Its own to delete: a directory made here, for this program, which
	// nothing else names.
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	var staged execport.Action
	if prepared {
		if b.Snapshot == nil || b.Tools == nil {
			return nil, fmt.Errorf("%s needs its source snapshot and tool provisioner", label)
		}
		staged, err = stage.LocalProgram(ctx, b.Snapshot, b.Excerpts, action, b.Tools, left)
		if err != nil {
			return nil, err
		}
		if err := writeInputs(ctx, root, staged); err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		left = staged.Held
	}
	// What is brought is named by the grid, and by what a plugin said an
	// action leaves: each place is held to being beneath the root before
	// anything is written there.
	places := make([]string, 0, len(left))
	for at := range left {
		places = append(places, at)
	}
	sort.Strings(places)
	for i, at := range places {
		held := left[at]
		// Places are sorted, so one inside another comes right after it
		// or after others inside it: a directory is written whole, and
		// what sat inside one already written would be lost.
		for _, before := range places[:i] {
			if strings.HasPrefix(at, before+"/") {
				return nil, fmt.Errorf("%s is handed something at %s and at %s inside it: one would be written over the other", label, before, at)
			}
		}
		if !filepath.IsLocal(filepath.FromSlash(at)) {
			return nil, fmt.Errorf("%s is handed something at %q, which is not beneath its root", label, at)
		}
		if !prepared && !held.Directory {
			return nil, fmt.Errorf("%s reads the file %s another action left: a program is brought directories, and one file alone is not served yet", label, at)
		}
		into := filepath.Join(root, filepath.FromSlash(at))
		if err := os.MkdirAll(filepath.Dir(into), 0o755); err != nil {
			return nil, err
		}
		if prepared {
			if _, err := os.Lstat(into); !os.IsNotExist(err) {
				return nil, fmt.Errorf("%s: output %s overlaps a program input", label, at)
			}
		}
		if err := b.Grid.Materialize(ctx, held, into); err != nil {
			return nil, fmt.Errorf("%s: what it reads at %s could not be brought: %w", label, at, err)
		}
	}
	home, tmp := filepath.Join(root, filepath.FromSlash(tools.Home)), filepath.Join(dir, "tmp")
	directory := filepath.Join(root, filepath.FromSlash(repository), filepath.FromSlash(action.ProjectRoot))
	if prepared {
		directory = filepath.Join(root, filepath.FromSlash(staged.WorkingDirectory))
	}
	for _, each := range []string{home, tmp, directory} {
		if err := os.MkdirAll(each, 0o755); err != nil {
			return nil, err
		}
	}
	environment := append(tools.Local(home, tmp), tools.Assignments(action.Declared.GetCommand().GetEnvironment())...)
	var program string
	if prepared {
		environment, program, err = (here.Runner{Grid: b.Grid, Tools: b.Tools, Kept: b.Kept}).Ready(ctx, b.Snapshot, here.Asked{
			What: label, Label: label, Repository: repository, Tools: action.Declared.GetTools(),
			Variables: staged.Environment, Command: action.Declared.GetCommand(), Given: action.Environment,
			Root: root, Scratch: dir, Program: true,
		})
		if err != nil {
			return nil, err
		}
	}
	if program == "" {
		// The program is a declared input, in the home or
		// beneath the project, and nowhere else: followed through whatever
		// links lead to it, it is a file of what was brought.
		named := arguments[0]
		at := filepath.Join(directory, filepath.FromSlash(named))
		if rest, inHome := strings.CutPrefix(named, "~/"); inHome {
			at = filepath.Join(home, filepath.FromSlash(rest))
		}
		program, err = within(root, at)
		if err != nil {
			return nil, fmt.Errorf("%s runs %s, which nothing it reads left: %w", label, named, err)
		}
	}
	return &Brought{
		Label: label, dir: dir, program: program,
		arguments: slices.Clone(arguments[1:]), directory: directory, environment: environment,
	}, nil
}

// within returns a file as it is on the disk, any link followed, where
// it is a regular file that may be run and is beneath a directory.
func within(directory, at string) (string, error) {
	led, err := execport.Within(directory, at)
	switch {
	case errors.Is(err, execport.ErrOutside):
		return "", errors.New("it leads outside what was brought")
	case err != nil:
		return "", errors.New("there is no such file")
	}
	info, err := os.Stat(led)
	switch {
	case err != nil:
		return "", err
	case !info.Mode().IsRegular():
		return "", errors.New("it is not a file")
	case info.Mode()&0o111 == 0:
		return "", errors.New("it may not be run")
	}
	return led, nil
}

// Remove removes what was brought, and whatever the program wrote
// beside it. A program that was started removes it itself, when it
// ends. What the program left that may not be written, as the go
// command leaves the modules it fetched, is made so first. It is its own
// to delete: the directory Bring made for this program.
func (b *Brought) Remove() {
	if os.RemoveAll(b.dir) == nil {
		return
	}
	_ = filepath.WalkDir(b.dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(b.dir)
}

// grace is how long a program told to end is given to, and drain how
// long what it printed is read for once it has ended: something it
// started that left its group may hold its output open for as long as
// it likes, and the run does not wait for it. Each program takes them
// as it is started, so what it does after is its own to the end.
var grace, drain = 10 * time.Second, 2 * time.Second

// pipe makes a pipe a program's output is read through.
var pipe = os.Pipe

// Running is a program that was started.
type Running struct {
	command *exec.Cmd
	// ended is closed when the program has ended, everything it printed
	// has been said, and what was brought for it is removed.
	ended chan struct{}
	code  int
	once  sync.Once
	// stopping is why stopping it did less than it should, if it did.
	stopping error
	// grace and drain are those it was started with.
	grace, drain time.Duration
}

// Start starts the program with further arguments after its own. Each
// line it prints is said to printed, in the order it was printed on that
// stream, without its newline: true for standard error. A long line is
// said in parts, as Lines gives them, each but the last continuing; a
// line said is printed's only during the call. The
// program is the leader of a group of its own, so that what it starts
// ends with it. What was brought is removed where it could not be
// started, as it is once it has ended.
func (b *Brought) Start(arguments []string, printed func(stderr bool, line []byte, continues bool)) (*Running, error) {
	command := exec.Command(b.program, append(slices.Clone(b.arguments), arguments...)...)
	command.Dir, command.Env = b.directory, b.environment
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Its output is two pipes of the daemon's own, so that the program
	// is waited for by itself: something it started that still holds a
	// pipe does not keep it from being seen to have ended.
	var pipes [2]struct{ read, write *os.File }
	for i := range pipes {
		read, write, err := pipe()
		if err != nil {
			for _, made := range pipes[:i] {
				made.read.Close()
				made.write.Close()
			}
			b.Remove()
			return nil, err
		}
		pipes[i].read, pipes[i].write = read, write
	}
	command.Stdout, command.Stderr = pipes[0].write, pipes[1].write
	err := command.Start()
	for _, each := range pipes {
		each.write.Close()
	}
	if err != nil {
		for _, each := range pipes {
			each.read.Close()
		}
		b.Remove()
		return nil, fmt.Errorf("%s could not be started: %w", b.Label, err)
	}
	running := &Running{command: command, ended: make(chan struct{}), grace: grace, drain: drain}
	var reading sync.WaitGroup
	for i, each := range pipes {
		reading.Go(func() {
			// What could not be read, a pipe closed once the program
			// ended among it, ends what is said.
			_ = Lines(context.Background(), each.read, func(line []byte, continues bool) error {
				printed(i == 1, line, continues)
				return nil
			})
		})
	}
	go func() {
		_ = command.Wait()
		running.code = exitCode(command.ProcessState)
		// Whatever it started and left behind ends with it, and with
		// that the pipes: everything printed is then read to its end.
		// What left its group is not ended, and may hold a pipe: the
		// reading stops a moment after the program has, all the same.
		_ = running.signal(syscall.SIGKILL)
		read := make(chan struct{})
		go func() { reading.Wait(); close(read) }()
		select {
		case <-read:
		case <-time.After(running.drain):
			for _, each := range pipes {
				each.read.Close()
			}
			<-read
		}
		for _, each := range pipes {
			each.read.Close()
		}
		b.Remove()
		close(running.ended)
	}()
	return running, nil
}

// LineAtMost is how much of a line is read at once, in bytes: what
// Buildbarn sends of a blob at once. A longer line is said in parts, each
// of at most this and the few bytes the part before ended within (the
// start of a character, or a carriage return): at most three more.
const LineAtMost = 1 << 16

// ErrUnread is what Lines returns where what was printed could not be
// read.
var ErrUnread = errors.New("reading what was printed")

// Lines gives each line of what was printed to a stream, without what
// ends it, and the last where no newline ends it. A line longer than
// LineAtMost is given as several, cut between characters, every one but the last saying it continues, so that what
// is held of a stream is one part whatever was printed: a stream with
// no newline is not read whole. A line given is the caller's only
// during the call. It stops when ctx ends, or each fails, with that
// error; one that could not be read is ErrUnread.
func Lines(ctx context.Context, from io.Reader, each func(line []byte, continues bool) error) error {
	reader := bufio.NewReaderSize(from, LineAtMost)
	// cut is what a part ended within and is given with what follows it:
	// the start of a character, and a carriage return that may be half
	// of what ends the line. open says the last given continues.
	var cut []byte
	open := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		piece, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			whole := len(piece) - partial(piece)
			if whole > 0 && piece[whole-1] == '\r' {
				whole--
			}
			if err := each(append(cut, piece[:whole]...), true); err != nil {
				return err
			}
			cut, open = append(cut[:0], piece[whole:]...), true
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: %v", ErrUnread, err)
		}
		// A line that was given in parts is ended by its last, though
		// nothing follows its cut.
		if line := append(cut, piece...); len(line) > 0 || open {
			// A newline ends it, and one carriage return before it, or
			// before where the stream ends: another is the line's own.
			line = bytes.TrimSuffix(line, []byte("\n"))
			line = bytes.TrimSuffix(line, []byte("\r"))
			if err := each(line, false); err != nil {
				return err
			}
		}
		cut, open = cut[:0], false
		if err != nil {
			return nil
		}
	}
}

// partial is how many bytes at the end of a piece begin a character the
// piece does not hold the rest of.
func partial(piece []byte) int {
	for back := 1; back < utf8.UTFMax && back <= len(piece); back++ {
		if first := piece[len(piece)-back]; utf8.RuneStart(first) {
			if utf8.FullRune(piece[len(piece)-back:]) {
				return 0
			}
			return back
		}
	}
	return 0
}

// exitCode is what a program exited with: 128 and the signal's number
// where a signal ended it, as a shell says it.
func exitCode(state *os.ProcessState) int {
	if state == nil {
		return -1
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}

// Ended is closed when the program has ended.
func (r *Running) Ended() <-chan struct{} { return r.ended }

// ExitCode is what the program exited with, once it has ended.
func (r *Running) ExitCode() int {
	<-r.ended
	return r.code
}

// Stop tells the program, and whatever it started, to end, and ends
// them where they have not in time. It returns once the program has
// ended. Stopping one that has ended does nothing. Where a process of
// the group the program leads could not be signalled, the error says so:
// what it started may then be left behind.
func (r *Running) Stop() error {
	r.once.Do(func() {
		select {
		case <-r.ended:
			return
		default:
		}
		r.stopping = r.signal(syscall.SIGTERM)
		select {
		case <-r.ended:
		case <-time.After(r.grace):
			if err := r.signal(syscall.SIGKILL); err != nil && r.stopping == nil {
				r.stopping = err
			}
		}
	})
	<-r.ended
	return r.stopping
}

// signal sends a signal to the program's group: the program and what it
// started (confine.SignalGroup, which a sandbox's refusal of a signal to
// a group does not stop).
func (r *Running) signal(signal syscall.Signal) error {
	return confine.SignalGroup(r.command.Process.Pid, signal)
}
