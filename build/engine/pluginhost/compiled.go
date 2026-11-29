package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
)

// Wazero 1.12 initializes its process-wide version cache during runtime
// construction without synchronization (internal/version.GetWazeroVersion),
// and when a compilation cache is kept on disk. This package owns every
// runtime and every cache; serialize their construction, while each host's
// compilation and execution remain independent.
var runtimeCreation sync.Mutex

// Compiled is what has been compiled, which every host made of it shares
// (Host): a module is compiled once, and a host made after another has
// loaded it loads it from here. Wazero keeps a module's machine code only
// while some runtime holds it, so a runtime of its own holds each plugin
// that has loaded, whatever host loaded it and whether or not that host
// is closed, until it is closed itself (Close).
//
// One is kept in memory alone, the process's (New), which lasts as long
// as the process, or in a directory too (Kept), from where a process
// loads what another compiled.
type Compiled struct {
	mu sync.Mutex
	// cache is what every runtime made of it shares.
	cache wazero.CompilationCache
	// holder holds what has loaded, by its digest; made with the first.
	holder wazero.Runtime
	held   map[string]bool
	// directory is where it is kept on disk, this package's own, which
	// release lets go of; empty where it is kept in memory alone.
	directory string
	release   func()
	// log is told, once, that what was kept on disk could not be used
	// (failed): its hosts then compile in memory alone.
	log    io.Writer
	failed bool
}

// inMemory is what this process has compiled and keeps nowhere else.
var inMemory = &Compiled{cache: wazero.NewCompilationCache()}

// Kept is what is compiled kept in a directory too, from where a process
// loads what another compiled: a daemon whose host is made of it compiles
// each plugin once on its machine, not once each time it starts. The
// directory is made where it is not; what is kept there is machine code
// a daemon runs, so the directory must be its user's, which no one else
// may write (closed), and everything this program keeps beneath it is
// held to its user alone before wazero reads any of it (cleared). Where
// it cannot be used it is refused, and its caller compiles in memory
// (New): what is kept on disk only ever saves time. Where it can no
// longer be used later, log, where there is one, is told so once.
//
// What is kept is beneath a directory of this package's own naming, for
// how its runtimes are configured (configured) and for the wazero this
// program is built with, its architecture and its system (built): wazero
// lays out what it keeps there as it likes, and nothing here knows how.
// What a program built with another wazero kept, for this machine's
// architecture and system, is removed once no daemon holds it.
func Kept(dir string, log io.Writer) (*Compiled, error) {
	if err := madeClosed(dir); err != nil {
		return nil, err
	}
	// Wazero keys what it keeps by the module, the processor and its own
	// version, and not by how the runtime is configured, which is
	// compiled in: the code of one configuration is kept apart from
	// another's.
	dir = filepath.Join(dir, configured)
	if err := madeClosed(dir); err != nil {
		return nil, err
	}
	ours := filepath.Join(dir, built())
	// Held until it is closed, so that no daemon built with another
	// wazero removes the directory this one keeps in.
	release, err := lockShared(ours + ".lock")
	if err != nil {
		return nil, fmt.Errorf("pluginhost: keeping compiled plugins in %s: %w", dir, err)
	}
	cache, err := opened(ours)
	if err != nil {
		release()
		return nil, err
	}
	removeOthers(ours)
	return &Compiled{cache: cache, directory: ours, release: release, log: log}, nil
}

// opened is wazero's cache of a directory compiled plugins are kept in,
// everything in the directory held to its user alone before wazero reads
// any of it, and again once wazero has made what it makes there.
func opened(ours string) (wazero.CompilationCache, error) {
	if err := cleared(ours); err != nil {
		return nil, err
	}
	if err := madeClosed(ours); err != nil {
		return nil, err
	}
	runtimeCreation.Lock()
	cache, err := wazero.NewCompilationCacheWithDir(ours)
	runtimeCreation.Unlock()
	if err != nil {
		return nil, fmt.Errorf("pluginhost: keeping compiled plugins in %s: %w", ours, err)
	}
	if err := cleared(ours); err != nil {
		_ = cache.Close(context.Background())
		return nil, err
	}
	return cache, nil
}

// Host returns a host that shares what is compiled here. Close it when
// done, before this is closed. Where what was kept on disk could not be
// used, it is one that compiles in memory, as New's.
func (c *Compiled) Host(ctx context.Context) (*Host, error) {
	if c.unusable() {
		c = inMemory
	}
	shared, err := c.sharing(ctx)
	if err != nil {
		return nil, err
	}
	return &Host{shared: shared}, nil
}

// Close lets go of what is compiled here and of its directory, once
// every host made of it is closed. What is kept on disk stays there.
func (c *Compiled) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	if c.holder != nil {
		err = c.holder.Close(ctx)
	}
	err = errors.Join(err, c.cache.Close(ctx))
	if c.release != nil {
		c.release()
	}
	return err
}

// sharing is a runtime a host loads plugins on, and what it shares of
// what is compiled.
type sharing struct {
	rt wazero.Runtime
	of *Compiled
}

// sharing is a runtime that shares what is compiled here.
func (c *Compiled) sharing(ctx context.Context) (*sharing, error) {
	rt, err := hostRuntime(ctx, c.cache)
	if err != nil {
		return nil, err
	}
	return &sharing{rt: rt, of: c}, nil
}

// madeClosed makes a directory compiled plugins are kept in where it is
// not, and holds it to one only its user may write (closed).
func madeClosed(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("pluginhost: keeping compiled plugins in %s: %w", dir, err)
	}
	return closed(dir)
}

// closed holds a directory compiled plugins are kept in to one that only
// its user may write: a directory, no link, that neither its group nor
// others may write. It is no secret: who reads it learns what the
// plugins, which are no secret either, compile to.
func closed(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !ours(info) {
		return fmt.Errorf("pluginhost: the directory compiled plugins are kept in, %s, is no directory, is another's or others may write it: it is its user's alone (chmod 700)", dir)
	}
	return nil
}

// ours is whether this process's user owns a file.
func ours(info os.FileInfo) bool {
	owner, known := info.Sys().(*syscall.Stat_t)
	return known && int(owner.Uid) == os.Geteuid()
}

// cleared holds a directory compiled plugins are kept in, and everything
// beneath it, to what this user alone made, before any of it is read.
// Wazero checks nothing of what it reads there but each file's header and
// checksum, which whoever writes a file can make, and what is read there
// is run. A directory must be a directory, no link, that no one else may
// read or write, and is removed whole where it is not (a link is removed,
// and what it led to is not): it was made by someone else, or while the
// directory above was open to others. A file must be a regular file of
// this user's that no one else may read or write, and one that is not is
// removed alone, so that its directory stays for the daemons beside that
// keep in it; one gone as it is looked at, moved into place or let go of
// by one of them, is none. What is removed is this package's own: it is
// beneath the directory it names and tells wazero to keep in.
func cleared(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("pluginhost: looking at compiled plugins in %s: %w", dir, err)
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !ours(info) {
		return removed(dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("pluginhost: looking at compiled plugins in %s: %w", dir, err)
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err == nil && info.IsDir():
			err = cleared(path)
		case err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ours(info):
			err = removed(path)
		default:
			err = nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// removed removes what was kept compiled and is not this user's alone;
// one gone already is removed.
func removed(path string) error {
	if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("pluginhost: removing compiled plugins that were not this user's alone, in %s: %w", path, err)
	}
	return nil
}

// emptied removes every file beneath a directory compiled plugins are
// kept in and leaves its directories, which the daemons beside that keep
// in it write into still.
func emptied(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

// built names the wazero this program is built with, as its build says,
// with its architecture and its system: what a directory of compiled
// plugins is named for. A program whose build does not say, a test's, is
// named dev, and wazero keeps its versions apart there itself.
func built() string {
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/tetratelabs/wazero" && dep.Version != "" && dep.Version != "(devel)" {
				version = dep.Version
			}
		}
	}
	return version + machine
}

// machine ends the name of a directory of compiled plugins: this
// machine's architecture and system.
const machine = "-" + runtime.GOARCH + "-" + runtime.GOOS

// removeOthers removes, beside the directory compiled plugins are kept
// in, what a program built with another wazero kept for this machine's
// architecture and system: that is this package's own, named as it names
// one, and nothing built as this program is reads it. One of another
// architecture or system, which a home shared between machines holds, is
// left, and so is whatever is not named so.
func removeOthers(ours string) {
	dir, name := filepath.Split(ours)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if other := entry.Name(); other != name && entry.IsDir() && strings.HasSuffix(other, machine) {
			removeUnheld(dir, other)
		}
	}
}

// removeUnheld removes another's directory where no daemon holds
// it (lockShared), as frontseat-archive's pruner did: one that does
// compiles into it still.
func removeUnheld(dir, name string) {
	lock := filepath.Join(dir, name+".lock")
	release, held, err := lockExclusive(lock)
	if err != nil || held {
		return
	}
	defer release()
	if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
		return
	}
	// A daemon that opened the lock before it went holds a file no
	// longer at its path, and takes it again (lockShared).
	_ = os.Remove(lock)
}

// configured names how every runtime of the package is configured
// (configuration), which what is compiled is compiled with: one changed
// is named anew, and keeps its code apart.
const configured = "terminating"

// compileWorkers is how many of a module's functions are compiled at once:
// compiling the largest plugin (backstage, 1.1 MB) took 348–384 ms with
// one, 162–186 ms with two and 88–105 ms with four, and no less with
// sixteen, measured 2026-11-28 on an Apple M-series laptop of 16 cores.
// A daemon loads its plugins at once (LoadAll), so a machine of fewer
// processors is given no more workers than it has: the memory each holds
// while it compiles is not measured for twelve modules at once.
const compileWorkers = 4

// compiling is a context a module is compiled under, by compileWorkers or
// as many processors as Go runs on, whichever is fewer.
func compiling(ctx context.Context) context.Context {
	return experimental.WithCompilationWorkers(ctx, min(compileWorkers, runtime.GOMAXPROCS(0)))
}

// configuration is how every runtime of the package runs a module, which
// is compiled into it: the runtimes that share what is compiled share it.
func configuration() wazero.RuntimeConfig {
	return wazero.NewRuntimeConfig().
		WithMemoryLimitPages(memoryLimitPages).
		WithCloseOnContextDone(true)
}

func newRuntime(ctx context.Context, cache wazero.CompilationCache) wazero.Runtime {
	runtimeCreation.Lock()
	defer runtimeCreation.Unlock()
	return wazero.NewRuntimeWithConfig(ctx, configuration().WithCompilationCache(cache))
}

// hold keeps a module that has loaded compiled here, until this is
// closed. Its host holds it as this is called, so compiling it again is
// taking it from the cache. A module that could not be held is compiled
// again by the next host to load it, which costs time and nothing else.
func (c *Compiled) hold(module []byte, digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held[digest] {
		return
	}
	if c.holder == nil {
		c.holder, c.held = newRuntime(context.Background(), c.cache), map[string]bool{}
	}
	if _, err := c.holder.CompileModule(context.Background(), module); err == nil {
		c.held[digest] = true
	}
}

// onDisk is whether what is compiled here is kept on disk.
func (c *Compiled) onDisk() bool { return c.directory != "" }

// unusable is whether what was kept on disk could not be used, after
// which its hosts compile in memory alone.
func (c *Compiled) unusable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failed
}

// drop removes what was kept on disk and could not be used, once, saying
// why, and leaves its directories for the daemons beside that keep in
// them. This process compiles in memory from now on; the next one
// compiles what it needs again, and keeps it.
func (c *Compiled) drop(why error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failed {
		return
	}
	c.failed = true
	if err := emptied(c.directory); err != nil {
		why = errors.Join(why, err)
	}
	if c.log != nil {
		fmt.Fprintf(c.log, "compiled plugins kept in %s could not be used, and are compiled in memory from now on: %v\n", c.directory, why)
	}
}

// compile compiles a module on the host's runtime, and says which it is
// loaded on. Where compiled code is kept on disk and that fails, as
// wazero fails a compile whose code on disk could not be read or written
// (an entry that is not whole, a disk that is full), the module is
// compiled again on a runtime that compiles in memory alone and loaded
// there, and what was kept on disk is removed (drop). A module that does
// not compile in memory either is refused as it is.
func (h *Host) compile(ctx context.Context, module []byte) (*sharing, wazero.CompiledModule, error) {
	ctx = compiling(ctx)
	kept := h.shared.of
	var why error
	if !kept.unusable() {
		compiled, err := h.shared.rt.CompileModule(ctx, module)
		if err == nil || !kept.onDisk() {
			return h.shared, compiled, err
		}
		why = err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.memory == nil {
		memory, err := inMemory.sharing(ctx)
		if err != nil {
			return nil, nil, err
		}
		h.memory = memory
	}
	again, err := h.memory.rt.CompileModule(ctx, module)
	if err != nil {
		return nil, nil, err
	}
	if why != nil {
		kept.drop(why)
	}
	return h.memory, again, nil
}
