package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/frontseat-dev/frontseat/specs/internal/reach"
	"github.com/frontseat-dev/frontseat/stack/local"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// A spec is chosen by what it is given (gate chosen). Each top-level
// test of a package is keyed by the content of everything it runs with
// beside the grid's cache: the test program, built once here, by its
// digest; every wasm module the tests are given (FRONTSEAT_TEST_ARTIFACTS);
// the stack, by the image its container runs; what go test is told;
// every value of the environment the specs are given, which is only what
// allowed names of the gate's (the confiner, FRONTSEAT_TEST_CONFINER,
// among it); what of the repository every spec reads beside its program
// (everyRead); and, for a spec that reaches the function that copies the
// repository whole (reach.WholeTree), every file a clone of it holds. A
// spec whose key has a recorded pass is not run; the rest are, the test
// program run as go test runs it, and each that passes is recorded under
// its key. A spec that failed, or passed some of the times it ran and not
// all, is never recorded; nor is anything where its program failed though
// no spec did, or where the stack changed while the specs ran; and where
// the records cannot be read as the gate's own, every spec runs.

// everyRead is what of the repository a spec of specs/build reads beside
// its program, whichever spec it is, as a path from the root: what
// testpins.Go and testpins.Own copy (mise.toml, mise.lock), what
// testforge.GeneratedGo takes of the Go SDK (its go.mod and go.sum), and
// the plugins' fixtures fixtureWorkspace copies (plugins/*/testdata). The
// architecture test holds that nothing else of specs/build, or of the test
// support, reads the repository's root
// (TestOnlyWhatTheGateKeysReadsTheRepositoryBesideASpec). The package's
// own directory, every file of it but its Go source, is read too.
var everyRead = []string{"mise.toml", "mise.lock", "sdk/go/go.mod", "sdk/go/go.sum", "plugins/*/testdata"}

// recorded is where the gate keeps the passes it recorded: the user's
// cache, shared by every checkout, since a key is of content alone.
func recorded() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "frontseat", "specs"), nil
}

// stackImage is the image the local stack's container runs, by its ID.
func stackImage(ctx context.Context) (string, error) {
	inspect := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.Image}}", local.Container)
	printed, err := inspect.Output()
	if err != nil {
		return "", fmt.Errorf("asking the container runtime what image %s runs: %w", local.Container, err)
	}
	return strings.TrimSpace(string(printed)), nil
}

// runIn runs a program in a directory with the environment given, what
// it prints going to out and what it complains of to the gate's, and
// returns its exit status.
func runIn(dir string, environment []string, out io.Writer, program string, arguments ...string) int {
	command := exec.Command(program, arguments...)
	command.Dir = dir
	command.Env = environment
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, out, complained
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return exit.ExitCode()
	default:
		return failed(fmt.Errorf("%s %s: %w", program, strings.Join(arguments, " "), err))
	}
}

// builds are the flags of go test that say how the test program is
// built, each a boolean; every other flag the gate may be given is the
// test program's own (-count, -v, -timeout, -parallel), as go test hands
// it on. -run, -list and -json are the gate's own here.
var builds = []string{"-race"}

// split reads what go test is told into what builds the test program
// and what the program itself is told.
func split(given []string) (build, told []string, err error) {
	for f := 0; f < len(given); f++ {
		field := given[f]
		name, value, valued := strings.Cut(strings.TrimPrefix(field, "-"), "=")
		if !strings.HasPrefix(field, "-") || name == "" {
			return nil, nil, fmt.Errorf("gate chosen takes flags of go test alone, not %s", field)
		}
		name = strings.TrimPrefix(name, "-")
		switch {
		case slices.Contains(builds, "-"+name):
			build = append(build, "-"+name)
		case name == "run" || name == "list" || name == "json" || name == "skip":
			return nil, nil, fmt.Errorf("gate chosen chooses what runs itself, and is not told -%s", name)
		case name == "v":
			// The program is told -test.v=test2json, which is -v.
		case name == "count" || name == "timeout" || name == "parallel" || name == "failfast" || name == "short" || name == "cpu":
			if !valued && name != "failfast" && name != "short" {
				if f+1 >= len(given) {
					return nil, nil, fmt.Errorf("-%s names no value", name)
				}
				f++
				value, valued = given[f], true
			}
			if valued {
				told = append(told, "-test."+name+"="+value)
			} else {
				told = append(told, "-test."+name)
			}
		default:
			return nil, nil, fmt.Errorf("gate chosen does not know what -%s does to what runs, so it cannot key it", name)
		}
	}
	return build, told, nil
}

// event is what go tool test2json says of a test, of which a gate reads
// what was printed and which tests passed.
type event struct {
	Action, Test, Output string
}

// passes reads the events test2json writes, line by line, prints what
// each says was printed, and counts, of each top-level test, the times
// it passed and whether it ever ended otherwise (failed, or skipped),
// and whether any failed.
type passes struct {
	line      []byte
	passed    map[string]int
	otherwise map[string]bool
	failed    bool
}

func (p *passes) Write(written []byte) (int, error) {
	p.line = append(p.line, written...)
	for {
		end := bytes.IndexByte(p.line, '\n')
		if end < 0 {
			return len(written), nil
		}
		p.read(p.line[:end])
		p.line = p.line[end+1:]
	}
}

func (p *passes) read(line []byte) {
	var each event
	if err := json.Unmarshal(line, &each); err != nil {
		fmt.Fprintf(said, "%s\n", line)
		return
	}
	fmt.Fprint(said, each.Output)
	if each.Test == "" || strings.Contains(each.Test, "/") {
		return
	}
	switch each.Action {
	case "pass":
		p.passed[each.Test]++
	case "fail":
		p.failed = true
		p.otherwise[each.Test] = true
	case "skip":
		p.otherwise[each.Test] = true
	}
}

// passedWhole is whether a spec passed every time it was asked to run,
// in a run that ended as its specs said: where the program failed though
// no spec said it failed (what ran after them, or a race outside them),
// none did.
func (p *passes) passedWhole(name string, times, code int) bool {
	if code != 0 && !p.failed {
		return false
	}
	return p.passed[name] == times && !p.otherwise[name]
}

// repetitions is how many times the program runs each spec it is told
// to: -count times for each value of -cpu.
func repetitions(flags []string) int {
	count, cpus := 1, 1
	for _, each := range flags {
		if value, ok := strings.CutPrefix(each, "-test.count="); ok {
			if n, err := strconv.Atoi(value); err == nil {
				count = n
			}
		}
		if value, ok := strings.CutPrefix(each, "-test.cpu="); ok {
			cpus = len(strings.Split(value, ","))
		}
	}
	return count * cpus
}

// allowed is what of the gate's environment the specs are given, by name
// or by the beginning of one: what finds and runs their tools (PATH,
// mise's, Go's, Rust's), whose they are and where they keep things
// (HOME, TMPDIR, XDG_*), how text is read, the container runtime, a
// proxy and the system's authorities, git told nothing of this machine's
// (GIT_CONFIG_*, the gate's own), and what the gate tells the tests
// (FRONTSEAT_TEST_*). Nothing else reaches them, so what changes a spec
// is in its key: every value given is.
var allowed = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG", "LC_",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"MISE_", "GOROOT", "GOPATH", "GOBIN", "GOCACHE", "GOMODCACHE", "GOPROXY", "GONOPROXY", "GOSUMDB", "GONOSUMDB", "GOPRIVATE", "GOTOOLCHAIN", "GOENV",
	"CARGO_HOME", "RUSTUP_HOME", "CARGO_TARGET_",
	"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"GIT_CONFIG_", "FRONTSEAT_TEST_",
}

// allow is the environment given with what allowed does not name taken
// out.
func allow(environment []string) []string {
	var out []string
	for _, each := range environment {
		name, _, _ := strings.Cut(each, "=")
		if slices.ContainsFunc(allowed, func(allowed string) bool {
			return name == allowed || (strings.HasSuffix(allowed, "_") && strings.HasPrefix(name, allowed))
		}) {
			out = append(out, each)
		}
	}
	return out
}

// chosen runs, of the specs of each package given ("./dir"), those whose
// key has no recorded pass, and says how many it ran.
func (by means) chosen(root string, packages, given, told []string) int {
	build, flags, err := split(given)
	if err != nil {
		return failed(err)
	}
	keep, why := by.keeping()
	if why != "" {
		fmt.Fprintln(complained, "gate: every spec runs and none is recorded:", why)
	}
	before, err := by.stackIs(context.Background())
	if err != nil {
		return failed(err)
	}
	told = allow(told)
	common := sha256.New()
	fmt.Fprintf(common, "stack %s\nflags %q\n", before, given)
	// Every value the specs are given, but where the repository and the
	// modules are, which are keyed by what they hold.
	for _, each := range slices.Sorted(slices.Values(told)) {
		switch name, value, _ := strings.Cut(each, "="); name {
		case testmodule.SourceVariable:
		case testmodule.Artifacts:
			if err := digestModules(common, value); err != nil {
				return failed(err)
			}
		default:
			fmt.Fprintf(common, "environment %q\n", each)
		}
	}
	for _, pkg := range packages {
		if code := by.chooseIn(root, pkg, build, flags, told, common.Sum(nil), before, keep); code != 0 {
			return code
		}
	}
	return 0
}

// keeping is the directory of records, where they can be read as the
// gate's own: a directory of this user's that no one else may read or
// write. Otherwise it says why not.
func (by means) keeping() (string, string) {
	dir, err := by.records()
	if err != nil {
		return "", err.Error()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err.Error()
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err.Error()
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !ok || int(owner.Uid) != os.Getuid() {
		return "", dir + " is not a directory of this user's alone"
	}
	return dir, ""
}

// chooseIn builds the test program of one package, keys each of its
// specs, runs those with no recorded pass and records those that passed.
func (by means) chooseIn(root, pkg string, build, flags, told []string, common []byte, stack, keep string) int {
	dir := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(pkg, "./")))
	made, err := os.MkdirTemp("", "frontseat-gate-")
	if err != nil {
		return failed(err)
	}
	// The directory is this call's own, made just above.
	defer os.RemoveAll(made)
	program := filepath.Join(made, "specs.test")
	if code := by.runIn(root, told, complained, "go", append(append([]string{"test", "-c", "-o", program}, build...), pkg)...); code != 0 {
		return code
	}
	var listed bytes.Buffer
	if code := by.runIn(dir, told, &listed, program, "-test.list", "."); code != 0 {
		return code
	}
	declared, err := reach.Read(dir, true)
	if err != nil {
		return failed(err)
	}
	key := sha256.New()
	key.Write(common)
	if err := digestFile(key, "program", program); err != nil {
		return failed(err)
	}
	if err := digestRead(key, root, dir); err != nil {
		return failed(err)
	}
	shared := key.Sum(nil)
	// What every spec runs before or beside it reaching the whole tree
	// has every spec read it.
	everyWhole := declared.Reaches("TestMain", reach.WholeTree) || declared.Reaches("init", reach.WholeTree)
	var tree []byte
	var specs []string
	keys := map[string]string{}
	for _, name := range strings.Fields(listed.String()) {
		if !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Example") {
			continue
		}
		specs = append(specs, name)
		of := sha256.New()
		of.Write(shared)
		fmt.Fprintf(of, "spec %s\n", name)
		// A spec the source does not declare as a test is not known not
		// to read the tree.
		if everyWhole || !slices.Contains(declared.Tests, name) || declared.Reaches(name, reach.WholeTree) {
			if tree == nil {
				if tree, err = wholeTree(root); err != nil {
					return failed(err)
				}
			}
			of.Write(tree)
		}
		keys[name] = hex.EncodeToString(of.Sum(nil))
	}
	ran, keep := passedBefore(specs, keys, keep)
	code := 0
	result := &passes{passed: map[string]int{}, otherwise: map[string]bool{}}
	if len(ran) > 0 {
		quoted := make([]string, len(ran))
		for i, name := range ran {
			quoted[i] = regexp.QuoteMeta(name)
		}
		arguments := append([]string{"tool", "test2json", "-t", "-p", pkg, program, "-test.v=test2json", "-test.run=^(" + strings.Join(quoted, "|") + ")$"}, flags...)
		code = by.runIn(dir, told, result, "go", arguments...)
		if len(result.line) > 0 {
			result.read(result.line)
		}
	}
	if keep != "" && len(ran) > 0 {
		if after, err := by.stackIs(context.Background()); err != nil || after != stack {
			fmt.Fprintln(complained, "gate: the stack changed while the specs ran, so no pass is recorded")
		} else {
			for _, name := range ran {
				if !result.passedWhole(name, repetitions(flags), code) {
					continue
				}
				if err := record(keep, keys[name], name); err != nil {
					fmt.Fprintln(complained, "gate: a pass was not recorded:", err)
				}
			}
		}
	}
	fmt.Fprintf(said, "gate: %s ran %d of %d specs; %d passed before with the same key\n", pkg, len(ran), len(specs), len(specs)-len(ran))
	return code
}

// passedBefore is, of the specs, each with no recorded pass under its
// key. Where a record cannot be looked at, every spec runs and none is
// recorded (keep is then empty).
func passedBefore(specs []string, keys map[string]string, keep string) (ran []string, kept string) {
	if keep == "" {
		return specs, ""
	}
	for _, name := range specs {
		info, err := os.Lstat(filepath.Join(keep, keys[name]))
		switch {
		case err == nil && info.Mode().IsRegular():
		case err == nil || errors.Is(err, fs.ErrNotExist):
			ran = append(ran, name)
		default:
			fmt.Fprintln(complained, "gate: every spec runs and none is recorded:", err)
			return specs, ""
		}
	}
	return ran, keep
}

// record keeps a pass under its key, written whole: the spec's name, so
// that a person reading the directory knows what each is of.
func record(dir, key, name string) error {
	beside, err := os.CreateTemp(dir, ".pass-*")
	if err != nil {
		return err
	}
	defer os.Remove(beside.Name())
	if _, err := beside.WriteString(name + "\n"); err != nil {
		beside.Close()
		return err
	}
	if err := beside.Close(); err != nil {
		return err
	}
	return os.Rename(beside.Name(), filepath.Join(dir, key))
}

// digestFile adds a file's content to a digest, under a name.
func digestFile(digest io.Writer, name, at string) error {
	file, err := os.Open(at)
	if err != nil {
		return err
	}
	defer file.Close()
	of := sha256.New()
	if _, err := io.Copy(of, file); err != nil {
		return err
	}
	_, err = fmt.Fprintf(digest, "%s %x\n", name, of.Sum(nil))
	return err
}

// digestModules adds every wasm module beneath the directory the tests
// are given to a digest, by its path there and its content.
func digestModules(digest io.Writer, dir string) error {
	return filepath.WalkDir(dir, func(at string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(at, ".wasm") {
			return err
		}
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			return err
		}
		return digestFile(digest, "module "+filepath.ToSlash(rel), at)
	})
}

// digestRead adds what of the repository every spec reads to a digest:
// each path of everyRead, a file or every file beneath a directory, and
// every file beneath the package's directory but its own Go source. A
// link is added as where it leads, and what is not there as that.
func digestRead(digest io.Writer, root, dir string) error {
	var tops []string
	for _, each := range everyRead {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(each)))
		if err != nil {
			return err
		}
		if len(found) == 0 {
			fmt.Fprintf(digest, "absent %s\n", each)
		}
		tops = append(tops, found...)
	}
	tops = append(tops, dir)
	slices.Sort(tops)
	for _, top := range slices.Compact(tops) {
		err := filepath.WalkDir(top, func(at string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			if filepath.Dir(at) == dir && strings.HasSuffix(at, ".go") {
				return nil // in the program
			}
			rel, err := filepath.Rel(root, at)
			if err != nil {
				return err
			}
			return digestEntry(digest, filepath.ToSlash(rel), at, entry.Type())
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// digestEntry adds one file to a digest: a link as where it leads, any
// other as its mode and content.
func digestEntry(digest io.Writer, name, at string, mode fs.FileMode) error {
	if mode&fs.ModeSymlink != 0 {
		target, err := os.Readlink(at)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(digest, "link %s %s\n", name, target)
		return err
	}
	info, err := os.Lstat(at)
	if err != nil {
		return err
	}
	return digestFile(digest, fmt.Sprintf("file %s %o", name, info.Mode().Perm()), at)
}

// wholeTree is the digest of every file a clone of the repository holds,
// as reach.WholeTree copies it: every file git tracks or would track,
// uncommitted ones too, leaving out only what the repository's own
// .gitignore files name.
func wholeTree(root string) ([]byte, error) {
	listing := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-per-directory=.gitignore")
	listing.Dir = root
	listing.Env = environment(os.Environ(), unsaid)
	listing.Stderr = complained
	listed, err := listing.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	names := strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00")
	slices.Sort(names)
	digest := sha256.New()
	for _, name := range names {
		if name == "" {
			continue
		}
		at := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			continue // listed, then deleted, as reach.WholeTree passes it over
		}
		if err != nil {
			return nil, err
		}
		if err := digestEntry(digest, name, at, info.Mode().Type()); err != nil {
			return nil, err
		}
	}
	return digest.Sum(nil), nil
}
