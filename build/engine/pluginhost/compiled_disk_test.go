package pluginhost_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
	"github.com/tetratelabs/wazero"
)

// The variables a test that keeps compiled plugins on disk tells the
// process it starts: Compiled changes what every host of a process
// shares, so it is told only in a process of its own.
const (
	compiledDirectory = "FRONTSEAT_TEST_COMPILED_DIRECTORY"
	compiledRole      = "FRONTSEAT_TEST_COMPILED_ROLE"
)

// inAProcessOfItsOwn runs the test that calls it again in a process of
// its own, told the directory and the role, and returns what that
// process printed; it fails the test where that process failed.
func inAProcessOfItsOwn(t *testing.T, directory, role string) string {
	t.Helper()
	out, err := aProcessOfItsOwn(t, directory, role)
	if err != nil {
		t.Fatalf("%s: %v\n%s", role, err, out)
	}
	return out
}

// aProcessOfItsOwn runs the test named again in a process of its own,
// told the directory and the role, and returns what it printed and how
// it ended.
func aProcessOfItsOwn(t *testing.T, directory, role string) (string, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	command.Env = append(os.Environ(), compiledDirectory+"="+directory, compiledRole+"="+role)
	out, err := command.CombinedOutput()
	return string(out), err
}

// keptModule is a module of a digest of its own: one of the real plugins
// with a custom section, which wasm ignores.
func keptModule(t *testing.T) []byte {
	t.Helper()
	base, err := testmodule.Plugin("npm")
	if err != nil {
		t.Fatal(err)
	}
	// A process told it is given the plugin built again is given another
	// module, of another digest.
	built := byte(1)
	if os.Getenv(compiledRole) == builtAgain {
		built = 2
	}
	return append(append([]byte{}, base...), 0, 6, 4, 'k', 'e', 'p', 't', built)
}

// builtAgain is the role of a process given the plugin as it is once it
// is built again: other bytes.
const builtAgain = "built again"

// A plugin built again is compiled, whatever was kept of the plugin it
// was before: what is kept is found by the module's content, so a test
// program that keeps beside the others (pluginhosttest.KeepCompiled)
// runs nothing of a plugin that is no longer the one it loads. The
// control: the same module, given again, is loaded from what was kept.
func TestAPluginBuiltAgainIsCompiledWhateverWasKeptOfItBefore(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory, before := keptByAFirstProcess(t)
	inAProcessOfItsOwn(t, directory, "the same again")
	if same := keptFiles(t, directory); len(before) != 1 || len(same) != 1 {
		t.Fatalf("the control: %d files kept of one module, and %d once it was loaded again, want one and one", len(before), len(same))
	}
	inAProcessOfItsOwn(t, directory, builtAgain)
	after := keptFiles(t, directory)
	if len(after) != 2 {
		t.Fatalf("%d files are kept once the plugin built again was loaded, want two: it was not compiled, so what was kept of the plugin before was run", len(after))
	}
	for _, name := range writtenAgain(before, after) {
		t.Errorf("%s, kept of the plugin before, was written again or removed", name)
	}
}

// child is what a process of a test's own does: keep compiled plugins in
// the directory it is told, and load the module.
func child(t *testing.T) {
	t.Helper()
	if err := pluginhost.Compiled(os.Getenv(compiledDirectory)); err != nil {
		t.Fatal(err)
	}
	loadAllocations(t, context.Background(), keptModule(t))
}

// What one process compiled and kept on disk another loads from there,
// compiling nothing: a process that compiles writes what it compiled
// anew, to a file of its own moved into place, and one that loads from
// disk leaves the file as it was. The control: the first process kept
// the module.
func TestAPluginKeptCompiledOnDiskIsLoadedByAnotherProcessWithoutCompiling(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory, before := keptByAFirstProcess(t)
	if len(before) == 0 {
		t.Fatal("the first process kept nothing on disk")
	}
	inAProcessOfItsOwn(t, directory, "again")
	after := keptFiles(t, directory)
	for _, name := range writtenAgain(before, after) {
		t.Errorf("%s was written again: the next process compiled the module again", name)
	}
}

// Processes that keep in one directory and compile the same plugin at
// the same moment, none having kept it yet, each load it, and what they
// leave is one whole copy the next process loads without compiling: each
// writes a file of its own and moves it into place, so none reads half
// of another's, and one that ends as another writes takes nothing with
// it. That is how the test programs of a gate share what they compile
// (pluginhosttest.KeepCompiled). The control: something was kept.
func TestProcessesThatCompileOnePluginAtOnceEachLoadItAndKeepItWhole(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	const atOnce = 6
	type ended struct {
		printed string
		err     error
	}
	each := make(chan ended, atOnce)
	for range atOnce {
		go func() {
			printed, err := aProcessOfItsOwn(t, directory, "at once")
			each <- ended{printed, err}
		}()
	}
	for range atOnce {
		if one := <-each; one.err != nil {
			t.Errorf("a process that compiled beside the others: %v\n%s", one.err, one.printed)
		}
	}
	before := keptFiles(t, directory)
	if len(before) == 0 {
		t.Fatal("the processes kept nothing on disk")
	}
	if len(before) != 1 {
		t.Errorf("%d files are kept of one module compiled by %d processes at once, want one, and nothing left of a file being written", len(before), atOnce)
	}
	inAProcessOfItsOwn(t, directory, "after")
	after := keptFiles(t, directory)
	for _, name := range writtenAgain(before, after) {
		t.Errorf("%s was written again: the process after compiled the module again, so what the others left was not whole", name)
	}
}

// keptByAFirstProcess is a directory of the test's own a process has
// loaded the module in, keeping it, and what it kept there.
func keptByAFirstProcess(t *testing.T) (directory string, kept map[string]os.FileInfo) {
	t.Helper()
	directory = filepath.Join(t.TempDir(), "compiled")
	inAProcessOfItsOwn(t, directory, "first")
	return directory, keptFiles(t, directory)
}

// writtenAgain are the files kept before that are not the same files
// after: written again, or gone.
func writtenAgain(before, after map[string]os.FileInfo) []string {
	var names []string
	for name, was := range before {
		if now, there := after[name]; !there || !os.SameFile(was, now) {
			names = append(names, name)
		}
	}
	return names
}

// keptFiles is every file compiled code is kept in beneath the directory,
// by its path.
func keptFiles(t *testing.T, directory string) map[string]os.FileInfo {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "*", "wazero-*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]os.FileInfo{}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = info
	}
	return files
}

// Compiled code on disk that is not whole costs time and nothing else:
// the plugin loads, compiled in memory, and what could not be used is
// removed. The control: wazero
// alone, told the same directory, fails to compile the module.
func TestCompiledCodeOnDiskThatCannotBeUsedFailsNoLoad(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	inAProcessOfItsOwn(t, directory, "keeps")
	kept, err := filepath.Glob(filepath.Join(directory, "*", "wazero-*", "*"))
	if err != nil || len(kept) == 0 {
		t.Fatalf("nothing was kept on disk (%v)", err)
	}
	for _, file := range kept {
		if err := os.WriteFile(file, []byte("not whole"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	cache, err := wazero.NewCompilationCacheWithDir(filepath.Dir(filepath.Dir(kept[0])))
	if err != nil {
		t.Fatal(err)
	}
	// Configured as a host's runtime is, which wazero keys what it
	// compiled by.
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true).WithCompilationCache(cache))
	if _, err := rt.CompileModule(ctx, keptModule(t)); err == nil {
		t.Fatal("wazero compiled the module beside code on disk that is not whole: the control shows nothing")
	}
	_ = rt.Close(ctx)

	inAProcessOfItsOwn(t, directory, "loads beside what is not whole")
	for _, file := range kept {
		if held, err := os.ReadFile(file); err == nil && string(held) == "not whole" {
			t.Errorf("%s, which could not be used, was left on disk", filepath.Base(file))
		}
	}
	if info, err := os.Lstat(filepath.Dir(kept[0])); err != nil || !info.IsDir() {
		t.Errorf("the directory the daemons beside keep in was removed (%v)", err)
	}
}

// A directory others may write is not kept in, being machine code a
// daemon runs. The control: the same directory, its user's alone, is.
func TestCompiledPluginsAreKeptOnlyInADirectoryOfTheirUsersAlone(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		if err := pluginhost.Compiled(os.Getenv(compiledDirectory)); err != nil {
			t.Fatal(err)
		}
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	if err := os.Mkdir(directory, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o777); err != nil {
		t.Fatal(err)
	}
	// Refused before anything changes, so in this process.
	if err := pluginhost.Compiled(directory); err == nil || !strings.Contains(err.Error(), "others may write it") {
		t.Fatalf("a directory others may write was not refused: %v", err)
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, directory, "its user's alone")
}

// What another version of wazero kept for this architecture and system
// is removed; what one kept for another architecture, and what is no
// version's, is left. The control: this version's own is kept.
func TestWhatAnotherVersionCompiledForThisMachineIsRemoved(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	inAProcessOfItsOwn(t, directory, "keeps")
	ours := thisVersion(t, directory)
	configured := filepath.Dir(ours)
	older := filepath.Join(configured, "wazero-v0.0.1-"+runtime.GOARCH+"-"+runtime.GOOS)
	elsewhere := filepath.Join(configured, "wazero-v0.0.1-otherarch-"+runtime.GOOS)
	notes := filepath.Join(configured, "notes")
	for _, made := range []string{older, elsewhere, notes} {
		if err := os.Mkdir(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	inAProcessOfItsOwn(t, directory, "loads again")
	for path, there := range map[string]bool{older: false, elsewhere: true, notes: true, ours: true} {
		if _, err := os.Stat(path); (err == nil) != there {
			t.Errorf("%s: there %v, and was to be %v", filepath.Base(path), err == nil, there)
		}
	}
}

// What this version keeps beneath the directory that is not as it would
// have written it (a file others may read or write, a file it did not
// write, a link where its directory is) is removed before any of it is
// read, and what a link led to is left as it was. The control: what it
// wrote itself is kept, and read.
func TestCompiledCodeThisUserDidNotKeepIsRemovedBeforeItIsRead(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	inAProcessOfItsOwn(t, directory, "keeps")
	before := keptFiles(t, directory)
	inAProcessOfItsOwn(t, directory, "reads what it kept")
	after := keptFiles(t, directory)
	for _, name := range writtenAgain(before, after) {
		t.Fatalf("the control: %s, which it kept itself, was not kept", name)
	}
	version := filepath.Dir(func() string {
		for name := range before {
			return name
		}
		return ""
	}())

	planted := filepath.Join(version, "planted")
	if err := os.WriteFile(planted, []byte("machine code"), 0o644); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, directory, "beside a file others may read")
	if _, err := os.Stat(planted); err == nil {
		t.Error("a file others may read was left where compiled code is read")
	}
	for name := range before {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s, which it kept itself, was removed beside a file others may read: %v", filepath.Base(name), err)
		}
	}

	aside := t.TempDir()
	led := filepath.Join(aside, "led")
	if err := os.WriteFile(led, []byte("machine code"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(version, "link")
	if err := os.Symlink(led, link); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, directory, "beside a link")
	if _, err := os.Lstat(link); err == nil {
		t.Error("a link was left where compiled code is read")
	}
	if _, err := os.Stat(led); err != nil {
		t.Errorf("what a link led to was touched: %v", err)
	}

	elsewhere := t.TempDir()
	theirs := filepath.Join(elsewhere, "theirs")
	if err := os.WriteFile(theirs, []byte("machine code"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(version); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, version); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, directory, "where its directory is a link")
	if info, err := os.Lstat(version); err != nil || !info.IsDir() {
		t.Errorf("the link was not replaced by a directory of its own (%v)", err)
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Errorf("what the link led to was touched: %v", err)
	}
}

// A directory that cannot be kept in refuses it, and a host made after
// loads its plugins all the same, compiling them in memory. The control:
// the same process loads the module.
func TestADirectoryThatCannotBeKeptInIsRefusedAndPluginsLoadAllTheSame(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		if err := pluginhost.Compiled(os.Getenv(compiledDirectory)); err == nil {
			t.Fatal("a directory that cannot be kept in was taken")
		}
		loadAllocations(t, context.Background(), keptModule(t))
		return
	}
	file := filepath.Join(t.TempDir(), "compiled")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, file, "a file where the directory is")
	inAProcessOfItsOwn(t, filepath.Join(t.TempDir(), "absent", "compiled"), "beneath a directory that is not there")
}

// Another version's directory that a daemon holds is not removed, since
// that daemon compiles into it still; once it lets go, it is. The control
// is that release.
func TestAnotherVersionsDirectoryADaemonHoldsIsKept(t *testing.T) {
	if os.Getenv(compiledRole) != "" {
		child(t)
		return
	}
	directory := filepath.Join(t.TempDir(), "compiled")
	inAProcessOfItsOwn(t, directory, "keeps")
	older := filepath.Join(filepath.Dir(thisVersion(t, directory)), "wazero-v0.0.1-"+runtime.GOARCH+"-"+runtime.GOOS)
	if err := os.Mkdir(older, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(older+".lock", os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	inAProcessOfItsOwn(t, directory, "beside a version a daemon holds")
	if _, err := os.Stat(older); err != nil {
		t.Fatalf("a directory a daemon holds was removed: %v", err)
	}
	_ = lock.Close()
	inAProcessOfItsOwn(t, directory, "once it is let go of")
	if _, err := os.Stat(older); err == nil {
		t.Fatal("the control: a directory no daemon holds was kept")
	}
}

// thisVersion is the one directory this version of wazero keeps its code
// in for this machine, beneath the directory compiled plugins are kept in.
func thisVersion(t *testing.T, directory string) string {
	t.Helper()
	ours, err := filepath.Glob(filepath.Join(directory, "*", "wazero-*-"+runtime.GOARCH+"-"+runtime.GOOS))
	if err != nil || len(ours) != 1 {
		t.Fatalf("this version keeps %v (%v)", ours, err)
	}
	return ours[0]
}
