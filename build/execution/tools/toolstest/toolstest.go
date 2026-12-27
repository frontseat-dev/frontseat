// Package toolstest answers, for a test whose grid runs nothing, what
// the tools package asks a grid itself: the environment mise gives an
// action's tools (tools.Provisioner's environ), and the directories an
// installation makes. One answer, for every such grid of the tests. It
// holds, too, the call to a grid that goes on after it was told to stop
// (Unwinding), which what joins a run's tools is tested with.
package toolstest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// root is the root a grid that runs nothing says it asked mise in.
const root = "/worker/build/0/root"

// Asks reports whether an action asks mise what its tools put in the
// environment.
func Asks(action execution.Action) bool {
	return action.Label == "mise env" || strings.HasPrefix(action.Label, "mise env ")
}

// Environment is what mise would answer it: each tool it holds on the
// path, before the system's directories.
func Environment(action execution.Action) execution.Result {
	return environment(action, nil)
}

// environment is what mise would answer an action, with what said says
// beside the path: a value written "./…" is beneath the root mise was
// asked in.
func environment(action execution.Action, said map[string]string) execution.Result {
	var dirs []string
	for at := range action.Held {
		if strings.Contains(at, "/mise/installs/") {
			dirs = append(dirs, path.Join(root, at, "bin"))
		}
	}
	sort.Strings(dirs)
	answer := map[string]string{"PATH": strings.Join(append(dirs, "/usr/bin", "/bin"), ":")}
	for name, value := range said {
		if rest, beneath := strings.CutPrefix(value, "./"); beneath {
			value = path.Join(root, rest)
		}
		answer[name] = value
	}
	printed, _ := json.Marshal(answer)
	return execution.Result{Stdout: append([]byte(root+"\n"), printed...)}
}

// Configured is a grid that runs nothing, whose mise answers that a
// repository's mise.toml puts Said in the environment beside the tools'
// path: a value written "./…" is beneath the root mise was asked in, as
// mise says a path of the repository's ({{config_root}}). It keeps each
// action that asked mise for an environment, and answers the rest as an
// install is answered.
type Configured struct {
	Said  map[string]string
	mu    sync.Mutex
	asked []execution.Action
}

// Execute implements execution.Executor.
func (c *Configured) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	if !Asks(action) {
		return Installed(action), nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, action)
	return environment(action, c.Said), nil
}

// Asked is each action that asked mise for an environment, in order.
func (c *Configured) Asked() []execution.Action {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

// Installed is what a grid answers an action that installs tools: each
// output it names, made, as a directory.
func Installed(action execution.Action) execution.Result {
	left := map[string]execution.Held{}
	for _, output := range action.Outputs {
		left[output] = execution.Held{Digest: execution.Digest{Hash: strings.Repeat("0", 64), Size: 1}, Directory: true}
	}
	return execution.Result{Outputs: left}
}

// Installs reports whether an action installs a tool.
func Installs(action execution.Action) bool {
	return strings.HasPrefix(action.Label, "mise install ")
}

// Unwinding is a call to a grid that is told to stop and goes on a
// while, as one does that is unwinding: it has returned only once the
// test lets it. As a grid, it holds so the install of a tool, and
// answers at once whatever else the tools package asks.
type Unwinding struct {
	begun, let chan struct{}
	once       sync.Once
	ended      atomic.Bool
}

// NewUnwinding is a call that has not begun.
func NewUnwinding() *Unwinding {
	return &Unwinding{begun: make(chan struct{}), let: make(chan struct{})}
}

// Hold is the call: it waits to be told to stop, and from then until it
// is let, and returns why it was stopped.
func (u *Unwinding) Hold(ctx context.Context) error {
	u.once.Do(func() { close(u.begun) })
	<-ctx.Done()
	<-u.let
	u.ended.Store(true)
	return ctx.Err()
}

// Execute implements execution.Executor.
func (u *Unwinding) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	switch {
	case Installs(action):
		return execution.Result{}, u.Hold(ctx)
	case Asks(action):
		return Environment(action), nil
	}
	return Installed(action), nil
}

// Begun returns once the call has begun, failing the test where it
// never does.
func (u *Unwinding) Begun(t testing.TB) {
	t.Helper()
	select {
	case <-u.begun:
	case <-time.After(time.Minute):
		t.Fatal("the grid was never asked what the test holds")
	}
}

// KeepsBack fails the test unless the call, which was told to stop,
// keeps back what must join it: returned, a channel closed when that has
// returned, is not closed while the call is unwinding, and is once the
// call is let and has ended. The control is that the call had not ended
// before it was let.
func (u *Unwinding) KeepsBack(t testing.TB, what string, returned <-chan struct{}) {
	t.Helper()
	select {
	case <-returned:
		t.Fatalf("%s returned while what it had the grid do was still unwinding", what)
	case <-time.After(100 * time.Millisecond):
	}
	if u.ended.Load() {
		t.Fatal("the control: the call to the grid had ended before it was let")
	}
	close(u.let)
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s never returned, though what it had the grid do had stopped", what)
	}
	if !u.ended.Load() {
		t.Errorf("%s returned, and what it had the grid do had not stopped", what)
	}
}

// Here is the platform of the workers as the daemon's own, so that what
// they install runs where the daemon is (tools.RunsHere).
func Here() map[string]string {
	isa := map[string]string{"arm64": "aarch64", "amd64": "x86-64"}[runtime.GOARCH]
	if isa == "" {
		isa = runtime.GOARCH
	}
	return map[string]string{"OSFamily": runtime.GOOS, "ISA": isa}
}

// Pins are a repository's mise.toml and mise.lock, by their paths
// beneath dir, pinning a tool of that name for a platform, as mise names
// one (tools.DaemonPlatform), by a checksum no grid that runs nothing
// reads.
func Pins(dir, tool, platform string) map[string]string {
	platform = strings.Replace(platform, "darwin-", "macos-", 1)
	return map[string]string{
		path.Join(dir, "mise.toml"): "[tools]\n" + tool + " = \"1.0.0\"\n",
		path.Join(dir, "mise.lock"): "[[tools." + tool + "]]\nversion = \"1.0.0\"\nbackend = \"aqua:example/" + tool + "\"\n\"platforms." + platform + "\" = { checksum = \"sha256:" + strings.Repeat("0", 64) + "\" }\n",
	}
}

// Letting is a grid that runs nothing and installs tools, and brings a
// tool's tree where the daemon is as a program of its tool's name that
// writes "ran" to the file it is given. Told it let its tools go
// (LetGo), it brings none, saying so (execution.ErrNotKept), and holds them
// again only once it has said so and installs them again, as the grid's
// executor stores a tree again only once it found the grid let it go.
type Letting struct {
	Configured
	// Tool is the tool's name, the program its tree holds.
	Tool string

	gone, found bool
	installs    int
}

// LetGo has the grid let go of every tool it installed.
func (l *Letting) LetGo() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gone = true
}

// Installs is how many times a tool was installed.
func (l *Letting) Installs() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.installs
}

// Execute implements execution.Executor.
func (l *Letting) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if Installs(action) {
		l.mu.Lock()
		l.installs++
		if l.found {
			l.gone, l.found = false, false
		}
		l.mu.Unlock()
	}
	return l.Configured.Execute(ctx, action)
}

// Materialize implements execution.Materializing.
func (l *Letting) Materialize(_ context.Context, held execution.Held, into string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone {
		l.found = true
		return fmt.Errorf("%s: %w", held.Digest.Hash, execution.ErrNotKept)
	}
	if err := os.MkdirAll(filepath.Join(into, "bin"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(into, "bin", l.Tool), []byte("#!/bin/sh\necho ran > \"$1\"\n"), 0o755)
}

// installer is what asks a grid for a tool (tools.Provisioner).
type installer interface {
	Installed(ctx context.Context, root string, files execution.Files, repository, tool string) (execution.Digest, string, error)
}

// Asked has a provisioner ask for the tool of a repository at the top of
// root, as an earlier build did, and, where let, the grid let it go
// since.
func (l *Letting) Asked(t testing.TB, p installer, root string, files execution.Files, let bool) {
	t.Helper()
	if _, _, err := p.Installed(t.Context(), root, files, ".", l.Tool); err != nil {
		t.Fatal(err)
	}
	if let {
		l.LetGo()
	}
}
