package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"

	"github.com/frontseat-dev/frontseat/build/daemon/service"
	"github.com/frontseat-dev/frontseat/build/daemon/settings"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/common/record/manifest"
	"github.com/frontseat-dev/frontseat/common/vcs/chosen"
	"github.com/frontseat-dev/frontseat/core/telemetry"
)

// Builds is the directory beneath a daemon's state its builds are kept
// in, named by the form they are kept in: builds kept in another form,
// by a daemon from before a change to how a build is written, are not
// read, and are the operator's to delete. It moves when a kept build
// would otherwise be read as something it was not.
const Builds = "builds-4"

// Files is the file in a daemon's state where what it knew of the
// directory's files is saved when it ends, for the daemon after it: read
// once the state is taken, and written before it is let go of.
const Files = "files"

// idleFor is how long a build daemon has nothing to do before it ends
// itself, where it is told no other: what it knew of its files is kept,
// so the daemon after it reads only what changed. Bazel's server waits
// three hours.
const idleFor = 3 * time.Hour

// Options are what a build daemon is started with, by the command that
// would ask it.
type Options struct {
	// Directory is the directory it builds, and State its state
	// directory, which is that directory's alone.
	Directory, State string
	// Settings names the remote settings file. Empty selects the installed plugins and local execution.
	Settings string
	// Compiled is the directory it keeps compiled plugins in, which every
	// daemon its user starts shares; none, it keeps them in memory alone.
	Compiled string
	// Version is the program the command that starts it took it for
	// (Made.Program): a daemon that finds itself another does not start.
	// Empty, nothing is held to it.
	Version string
	// Idle is how long it has nothing to do before it ends itself;
	// zero, three hours.
	Idle time.Duration
}

// Serve is a build daemon for a directory: it serves the build API on
// the loopback, to whoever presents its token, over that directory, its
// plugins and its grid, and says where in its state directory (Told). It
// knows no control plane and no workspace's name: a directory, and what
// its settings tell it. It ends when the context does, or once it has
// had nothing to do for long enough.
func Serve(ctx context.Context, o Options) error {
	if o.State == "" {
		return errors.New("the build daemon was given no directory to keep its state in")
	}
	o, err := absolute(o)
	if err != nil {
		return err
	}
	// What the daemon is made of is looked at as it is read: a write
	// after shows to whoever waits for what a build read to change, and
	// the command that waits starts the daemon of it as it is then.
	program, err := os.Executable()
	if err != nil {
		return err
	}
	made, read, err := madeAndRead(ctx, time.Now(), o.Settings, program, nil)
	if err != nil {
		return err
	}
	// The command that started it said what program it took this for,
	// and will look for a daemon that says that: one that finds itself
	// another, its file replaced between the two, would be found by none.
	if o.Version != "" && o.Version != read.Made.Program {
		return errors.New("this program is not the one the command that started it read: its file was replaced in between, and the next command starts the daemon of the one there now")
	}
	directory := o.Directory
	// What it starts begins in the directory it builds.
	if err := os.Chdir(directory); err != nil {
		return fmt.Errorf("the directory to build: %w", err)
	}
	alone, err := Alone(directory)
	if err != nil {
		return err
	}
	// The directory is taken before anything of the daemon is made in
	// it, and let go of after everything of it has ended: of two daemons
	// started at once one is refused here, and the one that starts where
	// another ended finds nothing of it.
	held, err := Take(o.State)
	if err != nil {
		return err
	}
	defer held.Release()
	signals, stop, err := telemetry.Setup(ctx, "frontseat")
	defer func() {
		if err := telemetry.Ended(stop); err != nil {
			fmt.Fprintln(os.Stderr, "frontseat: telemetry:", err)
		}
	}()
	if err != nil {
		return err
	}
	ctx = apart(signals.Context(ctx))
	config := service.Config{Workspace: directory, System: chosen.System(), Plugins: read.Modules, Grid: read.Settings.Grid, Platform: read.Settings.Platform, Platforms: read.Settings.Platforms, Telemetry: signals, Builds: filepath.Join(o.State, Builds), Compiled: o.Compiled, Files: filepath.Join(o.State, Files), Program: read.Made.Program, Given: read.Settings.Given, Mounted: alone, Log: os.Stderr, Made: made}
	if read.Settings.Grid.Address == "" {
		root, err := ConfigDirectory()
		if err != nil {
			return err
		}
		storage, err := OpenStorage(ctx, filepath.Join(root, "storage"))
		if err != nil {
			return err
		}
		config.LocalStorage = storage.conn
		config.WorkerCPU = int64(read.Settings.WorkerCPU)
		config.WorkerMemory = read.Settings.WorkerMemory
	} else {
		config.OutputCache = func(ctx context.Context) (*grpc.ClientConn, error) {
			root, err := ConfigDirectory()
			if err != nil {
				return nil, err
			}
			storage, err := OpenStorage(ctx, filepath.Join(root, "storage"))
			if err != nil {
				return nil, err
			}
			return storage.conn, nil
		}
	}
	daemon, err := service.New(ctx, config)
	if err != nil {
		return err
	}
	idle := o.Idle
	if idle == 0 {
		idle = idleFor
	}
	// The build is closed by the daemon's life, once it serves no more
	// and before the directory is let go of: its runs joined, and what it
	// keeps in the directory released.
	return held.Keep(ctx, Life{State: o.State, Said: Info{Version: read.Made.Program, Settings: read.Made.Settings, Directory: directory, Environment: Environment(read.Settings.Given)}, Handler: daemon.Handler, Busy: daemon.Busy, Yields: daemon.Yields, Idle: idle, Ended: daemon.Close})
}

// apart is a context that is part of no trace. A daemon is started by a
// command and outlives it: what it serves afterwards is each caller's
// own, a trace of its own or the one the caller says, and never a part
// of the command that happened to start the daemon, whose trace would
// otherwise hold every build the daemon ever made.
func apart(ctx context.Context) context.Context {
	return trace.ContextWithSpanContext(ctx, trace.SpanContext{})
}

// Made is what a daemon is made of, each a digest of content: a command
// that finds a daemon made of anything else starts another.
type Made struct {
	// Program is this program: its own file's content, so that a program
	// built again is another, whatever version it says.
	Program string
	// Settings is what the daemon was told and what that has it load:
	// the settings file's bytes, every plugin module they load, by its
	// name and its content, and the authorities the grid is known by, if
	// the settings name any.
	Settings string
}

// Loaded is a daemon's settings as they were read, with what they load
// and what that makes a daemon.
type Loaded struct {
	Settings settings.Settings
	// Modules are the plugins' modules, in the order of
	// Settings.Plugins: the bytes the digest was made of, which are the
	// ones a daemon loads.
	Modules [][]byte
	Made    Made
}

// Read reads a daemon's settings from a file, with what they load, and
// says what a daemon of them is made of. The command line asks it of
// every command, and a daemon when it starts: the one function that says
// what a daemon is. Everything is identified by its content, read
// whole, and by nothing a file system says of it: a file written again
// in place, at the same size and time, is another. The settings are read
// once, and the bytes parsed are the bytes digested; the directory of
// plugins is listed once, and each plugin's module loaded is the one
// digested. What cannot be read is an error that names its path, never
// left out. The authorities are read once, as the settings are parsed:
// the grid is checked against, known by and identified by those very
// bytes, and their file is not read again.
//
// It keeps no plugin's module (Loaded.Modules is nil): a command asks
// only what a daemon is, and a daemon reads its modules as it starts
// (madeAndRead).
func Read(path string) (Loaded, error) {
	program, err := os.Executable()
	if err != nil {
		return Loaded{}, err
	}
	return readOf(path, program, nil, nil)
}

// readOf is Read, of this program's own file at a path (Made.Program),
// each file read through made (source.Looks.Read), which holds it as it
// was read, and the directory of plugins held as it was listed
// (source.Looks.Lists); a nil made holds nothing. meanwhile, where it
// is given, is called once the settings are read and before what they
// name is: a test's way in between.
//
// Each part is a file of its own, by the path it is read by: a path
// that is two parts (the grid's authorities named as the settings, the
// settings among the plugins, this program's own file one of them) is
// refused, by which parts it is, before the second is read. Read twice,
// the file would be held to both readings, and one written between them
// would hold what one used and not the other, answering every wait for
// as long as the daemon lived (source.Looks.Await).
func readOf(path, program string, made *source.Looks, meanwhile func()) (Loaded, error) {
	parts := map[string]string{}
	part := func(file, role string) error {
		if was, named := parts[file]; named {
			return fmt.Errorf("%s and %s are one file: each part of a daemon is a file of its own", was, role)
		}
		parts[file] = role
		return nil
	}
	var read settings.Settings
	var told, authorities string
	if path == "" {
		var err error
		read, err = installed(program, made)
		if err != nil {
			return Loaded{}, err
		}
		told = "embedded"
	} else {
		if err := part(path, "the build's settings"); err != nil {
			return Loaded{}, err
		}
		var raw []byte
		opened := false
		var err error
		told, err = made.Read(path, func(file io.Reader) (err error) {
			opened = true
			raw, err = settings.From(file, path)
			return err
		})
		if err != nil {
			if !opened {
				err = fmt.Errorf("the build's settings: %w", err)
			}
			return Loaded{}, err
		}
		if meanwhile != nil {
			meanwhile()
		}
		// The authorities are read as the settings are parsed, once: the
		// bytes the grid is checked against are those it is known by and
		// the daemon is identified by.
		read, err = settings.Parse(raw, path, func(file string) ([]byte, error) {
			if err := part(file, "the grid's authorities"); err != nil {
				return nil, err
			}
			var known []byte
			hash, err := made.Read(file, func(r io.Reader) (err error) {
				known, err = service.Authorities(r, file)
				return err
			})
			authorities = hash
			return known, err
		})
		if err != nil {
			return Loaded{}, err
		}
		if read.WorkerCPU > 0 {
			local, err := installedPlugins(program)
			if err != nil {
				return Loaded{}, err
			}
			local.WorkerCPU, local.WorkerMemory = read.WorkerCPU, read.WorkerMemory
			read = local
		}
	}
	made.Lists(read.PluginDirectory, settings.Module)
	// Settings identity includes every input by content. Executables
	// use programID and other files use their SHA-256 digest.
	digest := sha256.New()
	said := func(name, hash string) {
		fmt.Fprintf(digest, "%d:%s:%s\n", len(name), name, hash)
	}
	said("settings", told)
	for _, plugin := range read.Plugins {
		if err := part(plugin, "a plugin"); err != nil {
			return Loaded{}, err
		}
	}
	if err := part(program, "this program's own file"); err != nil {
		return Loaded{}, err
	}
	// Plugins come first in the result arrays. Both executables use the
	// same block digest, with watch data taken from the same read.
	itself := len(read.Plugins)
	files := append(slices.Clone(read.Plugins), program)
	if read.Grid.Address == "" {
		if tool, err := exec.LookPath("mise"); err == nil && filepath.IsAbs(tool) {
			files = append(files, tool)
		}
	}
	hashes, modules, errs := make([]string, len(files)), make([][]byte, len(files)), make([]error, len(files))
	at, readers := make(chan int), min(len(files), runtime.GOMAXPROCS(0))
	var reading sync.WaitGroup
	for range readers {
		reading.Go(func() {
			for i := range at {
				if i >= itself {
					errs[i] = made.Consume(files[i], func(r io.Reader) (err error) {
						hashes[i], err = programID(r)
						return err
					})
					continue
				}
				hashes[i], errs[i] = made.Read(files[i], func(r io.Reader) (err error) {
					if made != nil {
						modules[i], err = io.ReadAll(r)
						return err
					}
					return drain(r)
				})
			}
		})
	}
	// Start large executables first. Keep digest assembly deterministic
	// regardless of the order in which the readers finish.
	for i := len(files) - 1; i >= itself; i-- {
		at <- i
	}
	for i := range read.Plugins {
		at <- i
	}
	close(at)
	reading.Wait()
	if mise := itself + 1; mise < len(files) {
		if errs[mise] != nil {
			return Loaded{}, fmt.Errorf("mise: %w", errs[mise])
		}
		said("mise "+files[mise], hashes[mise])
	}
	loaded := Loaded{Settings: read}
	for i, plugin := range read.Plugins {
		if errs[i] != nil {
			return Loaded{}, fmt.Errorf("a plugin the build's settings load: %w", errs[i])
		}
		said("plugin "+filepath.Base(plugin), hashes[i])
		if made != nil {
			loaded.Modules = append(loaded.Modules, modules[i])
		}
	}
	if read.Grid.Authorities != "" {
		said("authorities", authorities)
	}
	if errs[itself] != nil {
		return Loaded{}, fmt.Errorf("this program's own file: %w", errs[itself])
	}
	loaded.Made = Made{Program: hashes[itself], Settings: hex.EncodeToString(digest.Sum(nil))}
	return loaded, nil
}

// drain reads a file to its end and keeps nothing of it, a large part at
// a time, into a part every drain shares (parts): io.Discard reads one of
// a few kilobytes.
func drain(r io.Reader) error {
	part := parts.Get().(*[]byte)
	defer parts.Put(part)
	for {
		_, err := r.Read(*part)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// parts is what drain reads into.
var parts = sync.Pool{New: func() any {
	part := make([]byte, 256<<10)
	return &part
}}

// madeAndRead reads what a daemon of a file of settings is made of
// (Read) as it looks at it, at a time, the clock's now, for whoever
// waits for what a build read to change, and holds the look to the very
// bytes read (source.Looks.Read): each part is looked at as it is
// opened, before it is read, so a write after shows, and nothing is
// waited for; one that had not settled is read again once it has, and
// answered only where it does not hold what the daemon read, as is a
// part written within the moment its times are told in, at its size,
// and a part that looks otherwise: one written again with what it held
// is no change (source.Looks.Await).
// What it is made of is said by one reading: the settings read once,
// the directory of plugins listed once and held as it was listed
// (source.Looks.Lists), each part read once; so nothing the daemon used
// goes unheld. Of this program's own file (program), that is what the
// daemon read of it, which says what program it is (Made.Program).
// Not held: what runs is what the system loaded when the daemon
// started, before the look, and that is not read; the file replaced
// between and put back before the look leaves the daemon running a
// program none of this saw. meanwhile is readOf's. It returns when the
// context ends, with its error.
func madeAndRead(ctx context.Context, at time.Time, told, program string, meanwhile func()) (*source.Looks, Loaded, error) {
	made, err := source.Beside(ctx, at)
	if err != nil {
		return nil, Loaded{}, err
	}
	loaded, err := readOf(told, program, made, meanwhile)
	if err != nil {
		return nil, Loaded{}, err
	}
	return made, loaded, nil
}

// absolute is what a daemon is started with, each path made whole from
// where it was started: it then runs in the directory it builds, and
// whatever it holds by a path is held wherever it runs.
func absolute(o Options) (Options, error) {
	for _, path := range []*string{&o.Directory, &o.State, &o.Settings, &o.Compiled} {
		if *path == "" && path != &o.Directory {
			continue
		}
		whole, err := filepath.Abs(*path)
		if err != nil {
			return Options{}, err
		}
		*path = whole
	}
	return o, nil
}

// Environment is what the variables a publish may be given are where
// this is asked, as one word that says none of them: a daemon has those
// it was started with, and a command given another token for its forge,
// or none, is not served by it. A variable that is not set is not one
// set to nothing.
func Environment(given []string) string {
	digest := sha256.New()
	for _, name := range given {
		value, set := os.LookupEnv(name)
		fmt.Fprintf(digest, "%d:%s=%t:%d:%s\n", len(name), name, set, len(value), value)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// Alone says whether a directory is one repository the build was given,
// as a job's checkout is, and not a workspace of several: a workspace
// says what it holds in its manifest, which whatever fills it writes,
// and a checkout has none.
func Alone(directory string) (bool, error) {
	_, err := os.Stat(filepath.Join(directory, filepath.FromSlash(manifest.File)))
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	}
	return false, fmt.Errorf("the directory to build: %w", err)
}

// ConfigDirectory is shared by the command, the checkout daemon and local storage.
func ConfigDirectory() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "frontseat"), nil
}

// installed is used only when the command selected local execution.
// Observe the absent file so a watch switches modes if it appears.
func installed(program string, made *source.Looks) (settings.Settings, error) {
	root, err := ConfigDirectory()
	if err != nil {
		return settings.Settings{}, err
	}
	file := filepath.Join(root, "build.yaml")
	if _, err := os.Lstat(file); err == nil {
		return settings.Settings{}, fmt.Errorf("%s appeared during local startup, retry the command", file)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return settings.Settings{}, err
	}
	if made != nil {
		_, err := made.Read(file, func(io.Reader) error { return fmt.Errorf("%s appeared during local startup, retry the command", file) })
		if !errors.Is(err, fs.ErrNotExist) {
			return settings.Settings{}, err
		}
	}
	return installedPlugins(program)
}

func installedPlugins(program string) (settings.Settings, error) {
	binary, err := filepath.EvalSymlinks(program)
	if err != nil {
		return settings.Settings{}, err
	}
	bin := filepath.Dir(binary)
	if filepath.Base(bin) != "bin" || filepath.Base(binary) != "frontseat" {
		return settings.Settings{}, fmt.Errorf("local execution needs the installed bin/frontseat and plugins directories, found %s", binary)
	}
	dir := filepath.Join(filepath.Dir(bin), "plugins")
	for _, at := range []string{filepath.Dir(bin), bin, dir} {
		if err := trustedInstall(at, true); err != nil {
			return settings.Settings{}, err
		}
	}
	if err := trustedInstall(binary, false); err != nil {
		return settings.Settings{}, err
	}
	plugins, err := settings.Modules(dir)
	if err != nil {
		return settings.Settings{}, fmt.Errorf("load installed plugins: %w", err)
	}
	for _, plugin := range plugins {
		if err := trustedInstall(plugin, false); err != nil {
			return settings.Settings{}, err
		}
	}
	platform := settings.Platform(nil)
	platform["OSFamily"] = runtime.GOOS
	return settings.Settings{Plugins: plugins, PluginDirectory: dir, Platform: platform, Platforms: map[string]map[string]string{runtime.GOOS + "/" + runtime.GOARCH: platform}}, nil
}

// The installed distribution can belong to the user or the system.
func trustedInstall(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (stat.Uid != 0 && int(stat.Uid) != os.Geteuid()) || info.Mode().Perm()&0022 != 0 || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return fmt.Errorf("unsafe Frontseat installation at %s: expected a user or system owned path without links or write access for others", path)
	}
	return nil
}
