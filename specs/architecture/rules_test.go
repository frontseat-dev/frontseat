// Package architecture holds module and feature boundaries to an explicit policy.
package architecture

import (
	"bytes"
	"encoding/json"

	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	gomodule "golang.org/x/mod/module"

	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	"github.com/frontseat-dev/frontseat/specs/internal/generated"
)

const module = "github.com/frontseat-dev/frontseat"

// An exact package is spelled without /**. Subtrees are deliberately explicit.
type policy struct {
	owner   string
	imports []string
}

var policies = []policy{
	{"plugins/go/modfile/cmd/modfile", []string{}},

	{"sdk/go/api/**", []string{"sdk/go/api/**"}},
	{"sdk/go/entity", []string{"sdk/go/api/**"}},
	// Rule names, filtering and enforcement are shared by both executors and the CLI.
	{"sdk/go/rules", []string{"sdk/go/api/frontseat/build/v1alpha1", "sdk/go/enum"}},
	{"sdk/go/buildclient", []string{"sdk/go/api/frontseat/build/**", "sdk/go/api/frontseat/type/**", "sdk/go/entity", "sdk/go/internal/transport"}},
	// A value of the API's enums said by its name or in words: one way,
	// for the SDK, the command line and the server, importing nothing of
	// the SDK beyond the API its tests say values of.
	{"sdk/go/enum", []string{"sdk/go/api/**", "sdk/go/enum"}},
	// A token presented to its origin alone, with no redirect followed:
	// the SDK's transport, and the server's Backstage client, present one
	// so.
	{"sdk/go/bearer", []string{}},
	// Its tests call a generated client over it.
	{"sdk/go/internal/transport", []string{"sdk/go/api/**", "sdk/go/bearer"}},
	// What the command line keeps and reads on this machine; what it asks
	// of a version control system about a checkout, and git, which
	// answers it.
	// The command line starts the build daemon of the directory it builds
	// of itself: it knows the daemon's life, and where a workspace's
	// manifest is.
	{"cli/internal/machine", []string{"sdk/go/api/**", "sdk/go/bearer", "build/daemon/lifecycle", "common/record/manifest"}},
	{"cli/internal/ui/**", []string{"sdk/go/api/**", "sdk/go/entity", "sdk/go/enum", "cli/internal/ui/**"}},
	// The binary is a thin main over the commands, which are the command
	// line's own (cli/internal/cmd).
	{"cli/cmd/frontseat", []string{"build/grid/embedded", "cli/internal/cmd", "core/telemetry", "common/confine", "common/runner/services", "common/runner/servicebridge"}},

	{"cli/internal/cmd", []string{"sdk/go/rules", "sdk/go/buildclient", "sdk/go/api/**", "sdk/go/entity", "sdk/go/enum", "cli/internal/machine", "cli/internal/ui/**", "core/telemetry", "core/plain", "build/daemon/lifecycle"}},
	{"core/telemetry", []string{}},
	// Git as frontseat runs it, hardened, and how it writes a remote: one
	// implementation for the client's adapter and a workspace's.
	{"common/git", []string{"common/confine"}},

	{"internal/testing/**", []string{"internal/testing/**"}},

	{"core/httpserver", []string{}},
	{"core/image", []string{}},
	{"common/confine", []string{}},

	{"core/poll", []string{}},

	{"core/keyed", []string{}},
	// A directory taken for one process by the lock of a file in it,
	// waited a moment for where a program being started holds it still:
	// one, for a build daemon's state and the directory of its builds.
	{"core/lockfile", []string{}},

	{"core/plain", []string{}},

	{"common/record/records", []string{}},
	// The file a build daemon is told its settings in, as it is written:
	// its shape alone, for whoever writes it and whoever reads it.
	{"common/record/buildfile", []string{"common/record/records"}},
	// What a test service is held to: one check, for the daemon and the grid's runner.
	{"common/runner/services", []string{"core/lockfile", "common/runner/servicebridge", "common/confine", "core/image", "common/runner/runnerapi/**", "common/runner/testservice", "sdk/go/api/**", "sdk/go/entity"}},
	{"common/runner/servicebridge", []string{"common/confine"}},
	{"common/runner/cmd/frontseat-services-bridge", []string{"common/runner/servicebridge"}},
	{"common/runner/testservice", []string{"sdk/go/api/**", "sdk/go/entity", "core/image", "core/plain"}},
	// The service reads the directory and delegates actions to execution.
	{"build/daemon/service", []string{"build/execution/cache", "sdk/go/rules", "sdk/go/api/**", "sdk/go/entity", "sdk/go/enum", "core/poll", "build/engine/pluginapi/**", "build/execution/publish", "build/execution/tools", "core/telemetry", "build/daemon/service", "build/engine/evaluate", "build/engine/graph", "build/engine/plan", "build/engine/release", "build/engine/source", "build/execution", "build/execution/access", "build/execution/download", "build/execution/program", "build/execution/run", "build/engine/history", "build/engine/model", "build/engine/wire", "build/engine/pluginhost", "common/record", "common/vcs", "build/daemon/directory", "common/record/manifest", "core/page", "core/refusal"}},
	// A directory as a build reads it: the workspace's manifest in it,
	// and its repositories' history through the version control port.
	{"build/daemon/directory", []string{"build/daemon/directory", "common/record/manifest", "common/record", "common/vcs"}},
	// The workspace's manifest, which what fills a directory writes and
	// a build reads.
	{"common/record/manifest", []string{"common/record/manifest", "common/record/records", "common/record", "sdk/go/entity", "internal/testing/testfiles"}},
	{"build/engine/history", []string{"sdk/go/api/**", "core/lockfile"}},
	// The plugin contract's Go, generated for the daemon alone.
	{"build/engine/pluginapi/**", []string{"sdk/go/api/**"}},
	// What a worker's runner is told to start for a test, generated
	// from the contracts (api/buf.gen.runner.yaml): no API, the server's
	// own.
	{"common/runner/runnerapi/**", []string{"sdk/go/api/**"}},
	// How a List is cut into pages, and how a service refuses by name:
	// shared by the services, and importing nothing of this repository.
	{"core/page", nil},
	{"core/refusal", nil},
	{"dice", []string{}},
	{"build/engine/model", []string{}},
	{"build/engine/wire", []string{"sdk/go/api/**", "build/engine/pluginapi/**", "build/engine/model"}},
	{"build/engine/pattern", []string{}},
	{"build/engine/pins", []string{}},
	{"build/engine/pluginhost", []string{"sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "core/telemetry", "build/engine/pattern", "core/plain", "common/runner/testservice"}},
	{"build/engine/pluginhost/conformance", []string{"sdk/go/api/**", "build/engine/pluginapi/**", "build/engine/pluginhost"}},
	{"build/engine/evaluate", []string{"dice", "sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "core/telemetry", "build/engine/catalog", "build/engine/config", "build/engine/evaluate", "build/engine/graph", "build/engine/internal/yamlnode", "build/engine/plan", "build/engine/source", "build/engine/model", "build/engine/wire", "build/engine/pins", "build/engine/pluginhost", "build/engine/pattern", "common/record", "common/runner/testservice", "common/runner/runnerapi/**"}},
	{"build/engine/catalog", []string{"sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**"}},
	{"build/engine/release", []string{"sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "build/engine/release", "build/engine/config", "build/engine/model", "common/vcs"}},
	{"build/engine/graph", []string{"build/engine/pattern", "sdk/go/entity", "build/engine/graph", "build/engine/config", "build/engine/model", "common/record"}},
	{"build/engine/plan", []string{"build/engine/pins", "dice", "build/engine/pattern", "sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "build/engine/plan", "build/engine/graph", "build/engine/model", "common/record"}},
	{"build/engine/config", []string{"build/engine/pattern", "sdk/go/rules", "sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "build/engine/model", "build/engine/catalog", "build/engine/internal/yamlnode", "common/runner/testservice"}},
	{"build/engine/source", []string{"dice", "build/engine/source", "build/engine/pattern"}},
	{"build/engine/internal/yamlnode", []string{}},
	{"build/execution", []string{}},
	{"build/execution/cache", []string{"build/execution", "build/execution/cache"}},
	// How a grid that asks who a daemon is, is asked: one answer, for the
	// grid's dial and its asset service's, and for nothing else.
	{"build/execution/access", []string{}},
	{"build/execution/reapi", []string{"core/telemetry", "build/execution", "build/execution/access", "common/confine"}},
	{"build/execution/download", []string{"core/telemetry", "build/execution", "build/execution/access"}},
	{"build/execution/tools", []string{"build/execution/cache", "core/telemetry", "build/execution", "build/engine/pins", "common/runner/testservice", "common/confine"}},
	{"build/execution/tools/toolstest", []string{"build/execution"}},
	// It tells the host where a test program keeps what it compiles
	// (KeepCompiled), and knows nothing else of the build.
	{"build/engine/pluginhost/pluginhosttest", []string{"sdk/go/api/**", "build/engine/pluginapi/**", "build/engine/pattern", "build/engine/pluginhost"}},
	{"build/engine/catalog/catalogtest", []string{}},
	{"build/engine/source/sourcetest", []string{"build/engine/source"}},
	// A daemon's life asked, for a test, as the command line asks it: with
	// the daemon's token, presented to the daemon alone (bearer).
	{"build/daemon/lifecycle/lifetest", []string{"sdk/go/bearer"}},
	{"build/execution/reapi/reapitest", []string{"build/execution", "build/execution/reapi"}},
	{"build/engine/plan/plantest", []string{"build/engine/plan", "build/engine/model"}},
	{"build/execution/stage", []string{"dice", "build/engine/pattern", "core/telemetry", "build/execution", "build/execution/download", "build/execution/tools", "build/engine/plan", "build/engine/source", "sdk/go/api/**", "build/engine/pluginapi/**", "build/engine/pluginhost", "common/confine", "core/image", "common/runner/testservice", "common/runner/runnerapi/**"}},
	{"build/execution/schedule", []string{"dice", "core/telemetry", "build/execution", "build/engine/plan", "build/engine/model"}},
	{"build/execution/here", []string{"build/execution", "build/execution/tools", "build/engine/source", "build/engine/pluginapi/**", "core/keyed"}},
	{"build/execution/publish", []string{"common/confine", "build/execution", "build/execution/here", "build/execution/tools", "build/engine/plan", "build/engine/source", "core/plain", "build/engine/pluginhost"}},
	{"build/execution/fix", []string{"core/telemetry", "build/execution", "build/execution/here", "build/execution/tools", "build/engine/plan", "build/engine/source", "build/engine/model", "build/engine/pattern", "build/engine/pins"}},
	{"build/execution/program", []string{"build/engine/source", "build/execution/here", "build/execution/stage", "sdk/go/api/**", "build/engine/pluginapi/**", "build/execution", "build/execution/tools", "build/engine/plan", "build/engine/model", "common/confine"}},
	{"build/execution/run", []string{"build/execution/cache", "sdk/go/rules", "sdk/go/enum", "sdk/go/api/**", "sdk/go/entity", "build/engine/pluginapi/**", "core/telemetry", "build/execution", "build/execution/download", "build/execution/tools", "build/execution/fix", "build/execution/stage", "build/execution/schedule", "build/engine/plan", "build/engine/source", "build/engine/model", "common/runner/runnerapi/**"}},
	{"common/record", []string{"sdk/go/entity", "common/record"}},
	{"common/vcs", []string{"common/vcs"}},
	{"common/vcs/git", []string{"common/vcs", "common/git"}},
	// The one package that names the version control system the server's
	// programs use, which each program that composes one is given by.
	{"common/vcs/chosen", []string{"common/vcs/git"}},

	{"specs/buildtest", []string{"build/daemon/service", "core/telemetry", "internal/testing/**", "sdk/go/api/**", "common/vcs/chosen"}},

	{"build/daemon/settings", []string{"build/daemon/service", "common/record/buildfile"}},

	{"build/grid/internal/action", []string{"common/confine"}},
	{"build/grid/internal/protocol", []string{}},
	{"build/grid/storage", []string{"build/grid/internal/protocol"}},
	{"build/grid/embedded", []string{"build/grid/internal/action", "build/grid/internal/protocol", "common/confine"}},
	{"build/daemon/lifecycle", []string{"build/grid/storage", "build/daemon/service", "build/daemon/settings", "build/engine/source", "common/record/manifest", "common/vcs/chosen", "core/httpserver", "core/lockfile", "core/refusal", "core/telemetry"}},

	{"specs/**", []string{"common/record", "common/record/manifest", "common/vcs/chosen", "sdk/go/buildclient", "sdk/go/api/**", "sdk/go/entity", "internal/testing/**", "core/telemetry", "specs/internal/**"}},

	{"specs/cmd/**", []string{"specs/internal/**", "internal/testing/**"}},
	{"specs/internal/**", []string{"specs/internal/**"}},
}

var forTests = []string{"internal/testing", "specs", "build/engine/pluginhost/conformance", "build/execution/tools/toolstest", "build/engine/source/sourcetest", "build/daemon/lifecycle/lifetest", "build/execution/reapi/reapitest", "build/engine/plan/plantest", "build/engine/pluginhost/pluginhosttest", "build/engine/catalog/catalogtest"}

func beneath(path, root string) bool { return path == root || strings.HasPrefix(path, root+"/") }

// theBuild are the daemon's packages: the build service, its engine,
// its execution and its plugin host, and buildtest, and not its binary.
var theBuild = []string{"build/daemon/service", "build/engine", "build/execution", "specs/buildtest"}

// ofTheBuild is whether a directory is of the daemon's build.
func ofTheBuild(dir string) bool {
	return slices.ContainsFunc(theBuild, func(root string) bool { return beneath(dir, root) })
}

var starters = []string{"specs/buildtest"}

func testSupport(path string) bool {
	for _, root := range forTests {
		if beneath(path, root) {
			return true
		}
	}
	return false
}

// forATest is whether a Go file is a test's and no program's: a test
// file, or a file of the test support, wherever it is (forTests).
func forATest(file string) bool {
	file = filepath.ToSlash(file)
	return strings.HasSuffix(file, "_test.go") || testSupport(filepath.ToSlash(filepath.Dir(file)))
}

// owner is the one policy among rules that owns a file, the most
// specific, and none where two are equally so. It is given the rules
// and reads no variable of the package, so a test that tries rules of
// its own writes none and runs beside the tests that read policies.
func owner(rules []policy, file string) *policy {
	dir := filepath.ToSlash(filepath.Dir(file))
	var found *policy
	ambiguous := false
	for i := range rules {
		p := &rules[i]
		base, subtree := strings.CutSuffix(p.owner, "/**")
		matches := dir == p.owner || subtree && beneath(dir, base)
		if matches && (found == nil || len(base) > len(strings.TrimSuffix(found.owner, "/**"))) {
			found = p
			ambiguous = false
		} else if matches && len(base) == len(strings.TrimSuffix(found.owner, "/**")) {
			ambiguous = true
		}
	}
	if ambiguous {
		return nil
	}
	return found
}

const buildbarnExecution = "github.com/buildbarn/bb-remote-execution"
const recordingFork = "github.com/frontseat-dev/bb-remote-execution"

func TestRecordingSchemaIsSharedWithTheGrid(t *testing.T) {
	t.Parallel()
	const schema = buildbarnExecution + "/pkg/proto/inputrootaccess"
	const client = "build/execution/reapi/observed.go"
	if !permits(client, schema) || permits(client, buildbarnExecution+"/pkg/builder") || permits("cli/main.go", schema) {
		t.Fatal("only the recording schema is shared with the REAPI client")
	}
	var selected struct {
		Version string
		Replace struct{ Path, Version string }
	}
	goJSON(t, repositoryRoot(t), &selected, "list", "-m", "-json", buildbarnExecution)
	if !recordingReplacement(buildbarnExecution, selected.Version, selected.Replace.Path, selected.Replace.Version) {
		t.Fatal("the selected Buildbarn version must resolve to the pinned recorder fork")
	}
}

func recordingReplacement(original, base, replacement, revision string) bool {
	return original == buildbarnExecution && replacement == recordingFork &&
		gomodule.IsPseudoVersion(base) && gomodule.IsPseudoVersion(revision)
}

func TestOnlyPinnedRecorderReplacesAnExternalModule(t *testing.T) {
	t.Parallel()
	const version = "v0.0.0-20260101000000-abcdef012345"
	if !recordingReplacement(buildbarnExecution, version, recordingFork, version) ||
		recordingReplacement(buildbarnExecution, "", recordingFork, version) ||
		recordingReplacement(buildbarnExecution, version, recordingFork, "") ||
		recordingReplacement("example.com/other", version, recordingFork, version) ||
		recordingReplacement(buildbarnExecution, version, "example.com/other", version) {
		t.Fatal("only the version-specific recorder fork may replace an external module")
	}
}

func TestOnlyGridImportsBuildbarn(t *testing.T) {
	t.Parallel()
	const library = "github.com/buildbarn/bb-storage/pkg/blobstore"
	if !permits("build/grid/storage/storage.go", library) || permits("build/daemon/lifecycle/storage.go", library) || permits("build/execution/executor.go", "github.com/buildbarn/bb-remote-execution/pkg/runner") {
		t.Fatal("only build/grid may import Buildbarn libraries")
	}
	if !permits("build/daemon/lifecycle/storage.go", module+"/build/grid/storage") || permits("cli/internal/cmd/daemon.go", module+"/build/grid/storage") {
		t.Fatal("the daemon owns the grid integration")
	}
}

func permits(file, imported string) bool {
	if imported == buildbarnExecution+"/pkg/proto/inputrootaccess" && filepath.ToSlash(filepath.Dir(file)) == "build/execution/reapi" {
		return true
	}
	if beneath(imported, "github.com/buildbarn") {
		return beneath(filepath.ToSlash(file), "build/grid")
	}
	path, local := strings.CutPrefix(imported, module+"/")
	if !local {
		return true
	}
	for _, part := range strings.Split(path, "/") {
		if part == "testdata" || part == "target" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	p := owner(policies, file)
	if p == nil {
		return false
	}
	dir := filepath.ToSlash(filepath.Dir(file))
	test := strings.HasSuffix(file, "_test.go")
	if test && (path == dir || path == "core/telemetry") {
		return true
	}
	if testSupport(path) {
		if !test && !testSupport(dir) {
			return false
		}
		starts := slices.ContainsFunc(starters, func(root string) bool { return beneath(path, root) })

		if starts && (beneath(dir, "internal/testing")) && !slices.ContainsFunc(starters, func(root string) bool { return beneath(path, root) && beneath(dir, root) }) {
			return false
		}
		// Acceptance specs can start implementations only in their setup file.
		if starts && beneath(dir, "specs") {
			return filepath.Base(file) == "support_test.go"
		}
		if (beneath(path, "internal/testing")) && !starts {
			return true
		}
	}
	// Internal unit tests can inspect their feature's collaborators, but cannot
	// bypass the feature boundary or make a client link a server. They read
	// a stream to its end as any client of the API does, with the SDK's
	// reader (sdk/go).
	if test && ofTheBuild(dir) && (beneath(path, "sdk/go/api") || path == "sdk/go/entity" || beneath(path, "build/engine/pluginapi") || path == "build/engine/source" || path == "build/execution/reapi") {
		return true
	}
	// A server's test reads what it was refused by its reason as any
	// client of the API does, with the SDK's one reader of it
	// (frontseat.Reason).
	if test && dir == "build/daemon/service" && path == "sdk/go/buildclient" {
		return true
	}

	// Evaluation's tests load a real plugin as the host's own tests do.
	if test && (dir == "build/engine/pluginhost" || dir == "build/engine/evaluate") && path == "build/engine/pluginhost/conformance" {
		return true
	}
	// A test is given a repository held in memory as pluginhosttest holds
	// it, and the catalog files catalogtest writes.
	if test && ofTheBuild(dir) && (path == "build/engine/pluginhost/pluginhosttest" || path == "build/engine/catalog/catalogtest") {
		return true
	}
	// These tests exercise cache reuse with a real consumer.
	if test && (dir == "build/execution/reapi" || dir == "build/execution/stage" || dir == "build/execution/publish") && path == "build/execution/cache" {
		return true
	}
	// A test grid can use the same tool fixtures across packages.
	if test && ofTheBuild(dir) && path == "build/execution/tools/toolstest" {
		return true
	}
	// A test is given a repository of the files it names, as a run sees
	// it, as sourcetest gives it, and the test grid as reapitest dials it.
	if test && ofTheBuild(dir) && (path == "build/engine/source/sourcetest" || path == "build/execution/reapi/reapitest") {
		return true
	}
	// The test of a build daemon's life over the build daemon itself
	// composes them as the daemon's program does (lifecycle.Serve), in a
	// package of its own, the life importing the build: no part of the
	// build imports the life.
	if test && dir == "build/daemon/service" && strings.HasSuffix(file, "/yields_test.go") && path == "build/daemon/lifecycle" {
		return true
	}
	// A daemon's life is asked by its tests, and by that one, as the
	// command line asks it, as lifetest asks it.
	if test && (dir == "build/daemon/lifecycle" || dir == "build/daemon/service" && strings.HasSuffix(file, "/yields_test.go")) && path == "build/daemon/lifecycle/lifetest" {
		return true
	}
	// A watch's tests are given daemons that wait for what a build read
	// to change as a build daemon waits, by the engine's own look, as
	// sourcetest gives it: the command line itself looks at no file.
	if test && dir == "cli/internal/cmd" && path == "build/engine/source/sourcetest" {
		return true
	}
	// A test of the plan, and of what schedules it, is given the actions
	// it is about as plantest writes them.
	if test && ofTheBuild(dir) && path == "build/engine/plan/plantest" {
		return true
	}
	if test && ofTheBuild(dir) && (path == "build/engine/pattern" || path == "build/engine/pins") {
		return true
	}

	if test && dir == "build/daemon/service" && path == "common/vcs/chosen" {
		return true
	}
	if test && file == "build/daemon/lifecycle/output_cache_test.go" && (path == "build/execution/cache" || path == "build/execution" || path == "build/execution/reapi" || path == "build/execution/reapi/reapitest") {
		return true
	}
	if test && file == "build/daemon/lifecycle/embedded_test.go" && (path == "build/execution/cache" || path == "build/execution" || path == "common/confine") {
		return true
	}
	if file == "build/daemon/service/build.go" && (path == "build/execution/reapi" || path == "build/grid/embedded") {
		return true
	}
	for _, allowed := range p.imports {
		if root, all := strings.CutSuffix(allowed, "/**"); all && beneath(path, root) || path == allowed {
			return true
		}
	}
	return false
}

func TestEverySourceFileHasAnOwnerAndObeysItsImports(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, p := range policies {
		if _, err := os.Stat(filepath.Join(root, strings.TrimSuffix(p.owner, "/**"))); err != nil {
			t.Errorf("missing policy owner %s: %v", p.owner, err)
		}
	}
	for file, imports := range importsUnder(t, root, root) {
		if owner(policies, file) == nil {
			t.Errorf("%s has no ownership rule", file)
		}
		for _, imp := range imports {
			if !permits(file, imp) {
				t.Errorf("%s cannot import %s", file, imp)
			}
		}
	}
}

func unquote(t *testing.T, literal string) string {
	t.Helper()
	value, err := strconv.Unquote(literal)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// importsUnder returns the imports of every Go file under dir that
// belongs to any repository module, by path relative to root.
func importsUnder(t *testing.T, root, dir string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, source := range goSources(t, root, dir) {
		rel := filepath.FromSlash(source.rel)
		// A file that imports nothing is a file all the same.
		out[rel] = nil
		for _, imp := range source.file.Imports {
			out[rel] = append(out[rel], unquote(t, imp.Path.Value))
		}
	}
	return out
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// versionControl are the packages that name a version control system,
// one on each side: a workspace's, which brings a repository and reads
// its history, and the client's, which reads a checkout of this machine.
// Each is chosen by the one package beside it and by nothing else.
var versionControl = map[string]string{
	"common/vcs/git": "common/vcs/chosen",
}

// gitItself is git as both version control packages run it and read
// its remotes: it names git, and only they import it.
const gitItself = "common/git"

// named is the package that names a version control system a file is
// of, and whether it is of one.
func named(file string) (string, bool) {
	for adapter := range versionControl {
		if strings.HasPrefix(filepath.ToSlash(file), adapter+"/") {
			return adapter, true
		}
	}
	if strings.HasPrefix(filepath.ToSlash(file), gitItself+"/") {
		return gitItself, true
	}
	return "", false
}

// ignoreSyntax is the matcher for the gitignore pattern syntax, allowed
// anywhere: it is the syntax of .frontseatignore and runs no git.
const ignoreSyntax = "github.com/go-git/go-git/v5/plumbing/format/gitignore"

// Frontseat knows no version control system by name: on each side one
// package runs git and reads what git writes, the package beside it
// chooses it, and whatever else asks goes through the interface it
// implements.
func TestOnlyOnePackageNamesAVersionControlSystem(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	apart := func(file string) bool {
		file = filepath.ToSlash(file)
		if _, is := named(file); is || strings.HasSuffix(file, "_test.go") {
			return true
		}
		for _, prefix := range forTests {
			if strings.HasPrefix(file, prefix) {
				return true
			}
		}
		return false
	}
	for file, imports := range importsUnder(t, root, root) {
		if apart(file) {
			continue
		}
		for _, imp := range imports {
			if chooser, is := versionControl[strings.TrimPrefix(imp, module+"/")]; is && filepath.ToSlash(filepath.Dir(file)) != chooser {
				t.Errorf("%s imports %s: only %s chooses that version control system", file, imp, chooser)
			}
			if imp == module+"/"+gitItself {
				t.Errorf("%s imports %s: only a version control package runs git", file, imp)
			}
			// The one thing of go-git's anything else may use is its matcher
			// for the gitignore pattern syntax, which .frontseatignore is
			// written in: a style of ignore file, not a version control
			// system (owner, 2026-11-08). Nothing else of git's is.
			if imp == ignoreSyntax {
				continue
			}
			if strings.Contains(imp, "git-urls") || strings.Contains(imp, "go-git") || strings.Contains(imp, "git2go") {
				t.Errorf("%s imports %s: what git is and how it writes a remote is a version control package's to know", file, imp)
			}
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			// What a file imports is held to above.
			if _, imported := n.(*ast.ImportSpec); imported {
				return false
			}
			literal, is := n.(*ast.BasicLit)
			if !is || literal.Kind != token.STRING {
				return true
			}
			// The program by its name, by a path to it, or as the first
			// word of a command line.
			if words := strings.Fields(strings.Trim(literal.Value, "\"`")); len(words) > 0 && filepath.Base(words[0]) == "git" {
				t.Errorf("%s names git (%s): only a version control package runs it", file, literal.Value)
			}
			return true
		})
	}
}

// workspaceModules are the modules go.work uses, by their directories:
// the one place they are written.
func workspaceModules(t *testing.T, root string) []string {
	t.Helper()
	work, used := readGoWork(t, root)
	// Each local module is replaced by its directory. The recorder is
	// the only external replacement and both revisions must be pinned.
	var replaced []string
	fork := false
	for _, each := range work.Replace {
		if !fork && recordingReplacement(each.Old.Path, each.Old.Version, each.New.Path, each.New.Version) {
			fork = true
			continue
		}
		dir := filepath.ToSlash(filepath.Clean(each.New.Path))
		if each.Old.Path != module+"/"+dir {
			t.Errorf("go.work replaces %s with %s, which is not that module's directory", each.Old.Path, each.New.Path)
		}
		replaced = append(replaced, dir)
	}
	slices.Sort(replaced)
	if !slices.Equal(replaced, used) {
		t.Errorf("go.work replaces %v and uses %v: each module it uses is replaced by its directory, and nothing else", replaced, used)
	}
	return used
}

// goWork is a go.work as the go command reads it.
type goWork struct {
	Use     []struct{ DiskPath string }
	Replace []struct {
		Old struct{ Path, Version string }
		New struct{ Path, Version string }
	}
}

// readGoWork reads the go.work at root, and the directories of the
// modules it uses, sorted. It names the go.work it reads, so that one
// the environment names is not read in its place.
func readGoWork(t *testing.T, root string) (goWork, []string) {
	t.Helper()
	var work goWork
	if err := json.Unmarshal(goOutput(t, root, []string{"GOWORK=" + filepath.Join(root, "go.work")}, "work", "edit", "-json"), &work); err != nil {
		t.Fatal(err)
	}
	var used []string
	for _, use := range work.Use {
		used = append(used, filepath.ToSlash(filepath.Clean(use.DiskPath)))
	}
	slices.Sort(used)
	return work, used
}

// Go itself parses manifests. Every go.mod of the repository is a module
// go.work uses, and every module go.work uses has one, declaring the path
// of its directory and replacing nothing: resolving a sibling is go.work's.
func TestEveryGoModuleIsInTheWorkspaceAndValidation(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	want := workspaceModules(t, root)
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && (d.Name() == "target" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == "go.mod" {
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if !slices.Equal(found, want) {
		t.Fatalf("module files %v, want those go.work uses, %v", found, want)
	}
	for _, dir := range want {
		var mod struct {
			Module  struct{ Path string }
			Replace []json.RawMessage
		}
		goJSON(t, filepath.Join(root, dir), &mod, "mod", "edit", "-json")
		if mod.Module.Path != module+"/"+dir {
			t.Errorf("%s declares %s", dir, mod.Module.Path)
		}
		if len(mod.Replace) > 0 {
			t.Errorf("%s has replacements: local resolution belongs to go.work", dir)
		}
	}
}
func goJSON(t *testing.T, dir string, out any, args ...string) {
	t.Helper()
	if err := json.Unmarshal(goOutput(t, dir, nil, args...), out); err != nil {
		t.Fatal(err)
	}
}

// goOutput is what the go command prints in dir, given env beside this
// process's, failing the test with what it complained of where it fails.
func goOutput(t *testing.T, dir string, env []string, args ...string) []byte {
	t.Helper()
	raw, complained, err := goRun(dir, env, args...)
	if err != nil {
		t.Fatalf("go %v: %v: %s", args, err, complained)
	}
	return raw
}

// goRun runs the go command in dir, given env beside this process's, and
// says what it printed and what it complained of.
func goRun(dir string, env []string, args ...string) (printed, complained []byte, err error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	printed, err = cmd.Output()
	return printed, stderr.Bytes(), err
}

// cargoPackage is one package of the Cargo workspace, as cargo says it.
type cargoPackage struct {
	Name         string
	ManifestPath string `json:"manifest_path"`
	// Publish is the registries it may be published to: none where it
	// says publish = false, and nil where it says nothing.
	Publish      *[]string
	Version      string
	Description  string
	License      string
	Dependencies []cargoDependency
}

// cargoDependency is one dependency of a crate, as cargo says it: Kind
// is "dev" for a dependency of its tests alone, and empty otherwise.
type cargoDependency struct {
	Name string
	Path string
	Kind string
	// Req is the version it is required at: "*" where none is named.
	Req string
	// Source is where it comes from: empty for a path, "git+…" for a
	// git repository; Registry names a registry other than crates.io.
	Source   string
	Registry string
}

// cargoPackages are the packages of the Cargo workspace: cargo's word.
func cargoPackages(t *testing.T, root string) []cargoPackage {
	t.Helper()
	cmd := exec.Command("cargo", "metadata", "--no-deps", "--format-version", "1")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ Packages []cargoPackage }
	if err = json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	return data.Packages
}

func TestRustCratesUseTheSDKAndNeverAnotherPlugin(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, p := range cargoPackages(t, root) {
		rel, err := filepath.Rel(root, p.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		// A plugin is a crate at plugins/<name>. A crate nested in a
		// plugin's directory is that plugin's own, as plugins/release has
		// its clone of a parser: it is no plugin, and only its plugin may
		// depend on it.
		own := filepath.Dir(p.ManifestPath)
		plugin := strings.HasPrefix(filepath.ToSlash(rel), "plugins/") && strings.Count(filepath.ToSlash(rel), "/") == 2
		sdk := false
		for _, d := range p.Dependencies {
			if d.Path == "" {
				continue
			}
			if !localDependencyAllowed(root, p.Name, own, plugin, d) {
				t.Errorf("%s depends on local crate %s at %s", p.Name, d.Name, d.Path)
			}
			sdk = sdk || d.Name == "frontseat-plugin"
		}
		if plugin && !sdk {
			t.Errorf("%s does not use the shared SDK", p.Name)
		}
	}
}

// localDependencyAllowed says whether a crate may depend on a crate of
// the repository. A plugin uses the SDK and nothing else of the
// repository but a crate nested in its own directory; the SDK, whose
// contract types are committed, depends on no crate of the repository,
// and nor does what generates them. The SDK's testkit
// (frontseat-plugin-test) is the one exception, and only for tests: the
// SDK and any crate may have it as a dev-dependency, and none as more.
func localDependencyAllowed(root, name, own string, plugin bool, d cargoDependency) bool {
	at := filepath.Clean(d.Path)
	return (name != "frontseat-plugin" && at == filepath.Join(root, "sdk", "plugin")) ||
		(d.Kind == "dev" && at == filepath.Join(root, "sdk", "plugin-test")) ||
		(plugin && strings.HasPrefix(at+string(filepath.Separator), own+string(filepath.Separator)))
}

// The testkit is a dependency of tests alone: a plugin or the SDK may
// have it as a dev-dependency, and no crate as a dependency of what it
// builds; another plugin is refused either way, and the SDK is allowed
// to a plugin.
func TestTheTestkitIsADependencyOfTestsAlone(t *testing.T) {
	t.Parallel()
	root := "/r"
	own := filepath.Join(root, "plugins", "go")
	for _, c := range []struct {
		name string
		d    cargoDependency
		want bool
	}{
		{"frontseat-plugin-go", cargoDependency{Path: "/r/sdk/plugin-test", Kind: "dev"}, true},
		{"frontseat-plugin", cargoDependency{Path: "/r/sdk/plugin-test", Kind: "dev"}, true},
		{"frontseat-plugin-go", cargoDependency{Path: "/r/sdk/plugin-test"}, false},
		{"frontseat-plugin-go", cargoDependency{Path: "/r/sdk/plugin"}, true},
		{"frontseat-plugin", cargoDependency{Path: "/r/sdk/plugin"}, false},
		{"frontseat-plugin-go", cargoDependency{Path: "/r/plugins/cargo", Kind: "dev"}, false},
	} {
		if got := localDependencyAllowed(root, c.name, own, c.name != "frontseat-plugin", c.d); got != c.want {
			t.Errorf("%s depending on %+v: allowed %v, want %v", c.name, c.d, got, c.want)
		}
	}
}

// The Go SDK is what a program outside this repository builds on, from a
// module proxy: it requires no module of this repository, which no proxy
// serves at v0.0.0, and links no package of it but its own.
func TestTheGoSDKRequiresNothingOfThisRepository(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	var mod struct {
		Require []struct{ Path string }
		Replace []json.RawMessage
	}
	goJSON(t, filepath.Join(root, "sdk/go"), &mod, "mod", "edit", "-json")
	var required []string
	for _, each := range mod.Require {
		required = append(required, each.Path)
	}
	for _, found := range ofThisRepository(required) {
		t.Errorf("the Go SDK requires %s, of this repository", found)
	}
	if len(mod.Replace) > 0 {
		t.Error("the Go SDK replaces a module")
	}
	cmd := exec.Command("go", "list", "-deps", "-test", "-f", "{{.ImportPath}}", "./sdk/go/...")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, linked := range strings.Fields(string(raw)) {
		// The SDK's own package, and its tests' (sdk/go_test, sdk/go.test).
		sdk := strings.TrimSuffix(strings.TrimSuffix(linked, ".test"), "_test")
		if strings.HasPrefix(linked, module+"/") && sdk != module+"/sdk/go" && !strings.HasPrefix(linked, module+"/sdk/go/") {
			t.Errorf("the Go SDK links %s", linked)
		}
	}
	// And it builds as a third party has it: alone, out of any workspace,
	// from nothing but the modules its go.sum locks, which are what it
	// needs and no more.
	alone := filepath.Join(t.TempDir(), "sdk")
	if err := os.CopyFS(alone, os.DirFS(filepath.Join(root, "sdk/go"))); err != nil {
		t.Fatal(err)
	}
	for _, each := range []struct {
		flags string
		args  []string
	}{
		{"-mod=readonly", []string{"build", "./..."}},
		{"-mod=readonly", []string{"vet", "./..."}},
		{"", []string{"mod", "tidy", "-diff"}},
	} {
		cmd := exec.Command("go", each.args...)
		cmd.Dir = alone
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS="+each.flags)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("the Go SDK alone: go %s: %v\n%s", strings.Join(each.args, " "), err, out)
		}
	}
}

// ofThisRepository are the modules of this repository among those
// required, but the Go SDK itself.
func ofThisRepository(required []string) []string {
	var found []string
	for _, path := range required {
		if strings.HasPrefix(path, module+"/") && path != module+"/sdk/go" {
			found = append(found, path)
		}
	}
	return found
}

func TestAModuleOfThisRepositoryRequiredIsFound(t *testing.T) {
	t.Parallel()
	if found := ofThisRepository([]string{"connectrpc.com/connect/v2", "google.golang.org/protobuf", "github.com/frontseat-dev/ssh"}); len(found) != 0 {
		t.Errorf("modules of elsewhere were taken for this repository's: %v", found)
	}
	refused := []string{module + "/internal/telemetry", module + "/cli", module + "/sdk/go/other"}
	if found := ofThisRepository(append([]string{"google.golang.org/protobuf"}, refused...)); !slices.Equal(found, refused) {
		t.Errorf("found %v, want %v", found, refused)
	}
}

// Generated Go is named so (*.pb.go, *.connect.go) only beneath where a
// Buf template of the contracts writes: the name is what jscpd leaves out
// (mise.toml), so a file written by hand under such a name elsewhere
// would be hidden from it.
func TestGeneratedGoIsOnlyWhereATemplateWritesIt(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	outs, err := generated.All(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) == 0 {
		t.Fatal("no template of the contracts writes anything")
	}
	var named []string
	err = filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if at != root && (d.Name() == "target" || d.Name() == "testdata" || d.Name() == "dist" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, at)
		named = append(named, rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, stray := range generatedElsewhere(named, outs) {
		t.Errorf("%s is named as generated Go and is beneath no template's output", stray)
	}
}

// generatedElsewhere are the files named as generated Go that are beneath
// none of the outputs.
func generatedElsewhere(files, outs []string) []string {
	var stray []string
	for _, file := range files {
		if !strings.HasSuffix(file, ".pb.go") && !strings.HasSuffix(file, ".connect.go") {
			continue
		}
		if !slices.ContainsFunc(outs, func(out string) bool { return beneath(filepath.ToSlash(file), filepath.ToSlash(out)) }) {
			stray = append(stray, file)
		}
	}
	return stray
}

func TestGeneratedGoElsewhereIsFound(t *testing.T) {
	t.Parallel()
	outs := []string{"sdk/go/api", "build/engine/pluginapi"}
	held := []string{"sdk/go/api/frontseat/build/v1alpha1/run.pb.go", "sdk/go/api/x/xconnect/x.connect.go", "build/engine/pluginapi/p/p.pb.go", "build/daemon/service/build.go"}
	if stray := generatedElsewhere(held, outs); len(stray) != 0 {
		t.Errorf("generated Go where a template writes it was refused: %v", stray)
	}
	refused := []string{"build/daemon/service/hand.pb.go", "client/x.connect.go", "sdk/go/apix/y.pb.go"}
	if stray := generatedElsewhere(append(slices.Clone(held), refused...), outs); !slices.Equal(stray, refused) {
		t.Errorf("found %v, want %v", stray, refused)
	}
}

// api/ holds the contracts and nothing else: the protos, Buf's
// configuration, the API entities' catalog files, and prose about them.
// What is generated from the contracts, and every library over them, is
// in the SDKs and the daemon.
func TestTheContractsDirectoryHoldsNoCode(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	var files []string
	err := filepath.WalkDir(filepath.Join(root, "api"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range notContracts(files) {
		t.Errorf("%s is in api/, which holds the contracts alone", file)
	}
}

// notContracts are the files of those given that are not a contract's: a
// proto, Buf's workspace or a template of its, a catalog file, or prose.
func notContracts(files []string) []string {
	var out []string
	for _, file := range files {
		base := filepath.Base(file)
		buf := base == "buf.yaml" || base == "buf.lock" || base == "buf.gen.yaml" || strings.HasPrefix(base, "buf.gen.") && strings.HasSuffix(base, ".yaml")
		if !buf && base != "catalog-info.yaml" && !strings.HasSuffix(base, ".proto") && !strings.HasSuffix(base, ".md") {
			out = append(out, file)
		}
	}
	return out
}

func TestCodeAmongTheContractsIsFound(t *testing.T) {
	t.Parallel()
	held := []string{"api/buf.yaml", "api/buf.gen.sdk.yaml", "api/build-proto/catalog-info.yaml", "api/build-proto/frontseat/build/v1alpha1/run.proto", "api/plugin-proto/ABI.md"}
	if found := notContracts(held); len(found) != 0 {
		t.Errorf("contracts taken for code: %v", found)
	}
	refused := []string{"api/gen/go/frontseat/build/v1alpha1/run.pb.go", "api/entity/go.mod", "api/entity/go.sum", "api/Cargo.toml", "api/src/lib.rs", "api/build.rs", "api/buf.gen.yaml.go", "api/gen.sh"}
	if found := notContracts(append(slices.Clone(held), refused...)); !slices.Equal(found, refused) {
		t.Errorf("found %v, want %v", found, refused)
	}
}

// clientShares is what the command line links of this repository beyond
// itself, the Go SDK and the build daemon (clientBuilds), each with why:
// nothing else of the repository is a client's.
var clientShares = map[string]string{
	"common/git":     "git, as frontseat runs it over a checkout: the command line reads a checkout of this machine with it",
	"common/confine": "what git ends a process group with, the confiner's one way past a sandbox's refusal of a signal to a group (owner's ruling, 2026-11-19)",
	"core/telemetry": "the command line's telemetry, which it hands the SDK's client",
}

var clientBuilds = []string{
	"build/daemon/lifecycle", "build/daemon/settings", "build/daemon/service", "build/daemon/directory", "dice", "build/engine", "build/execution", "build/grid/embedded", "build/grid/storage", "build/grid/internal",
	"common/record", "common/runner", "common/vcs",
	"core/httpserver", "core/image", "core/keyed", "core/lockfile", "core/page", "core/plain", "core/poll", "core/refusal",
}

func notAClients(linked string) string {
	path, local := strings.CutPrefix(linked, module+"/")
	switch {
	case !local || beneath(path, "cli") || beneath(path, "sdk/go") || clientShares[path] != "":
		return ""
	case testSupport(path):
		return "client links test support " + path
	case slices.ContainsFunc(clientBuilds, func(part string) bool { return beneath(path, part) }):
		return ""
	}
	return "client links " + path + ", which is no client's (clientShares, clientBuilds)"
}

// Ask Go what the client actually links. This also sees imported fixture or
// generated packages that a source-directory walk might otherwise exclude.
func TestClientProductionDependencyClosure(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	platforms := map[string][2]string{
		"native":      {runtime.GOOS, runtime.GOARCH},
		"linux-arm64": {"linux", "arm64"},
		"linux-amd64": {"linux", "amd64"},
	}
	linked := map[string]bool{}
	for name, platform := range platforms {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("go", "list", "-deps", "-json", "./cli/...")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOOS="+platform[0], "GOARCH="+platform[1], "CGO_ENABLED=0")
			raw, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			for {
				var pkg struct{ ImportPath string }
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				linked[strings.TrimPrefix(pkg.ImportPath, module+"/")] = true
				if why := notAClients(pkg.ImportPath); why != "" {
					t.Error(why)
				}
			}
		})
	}
	// The list holds what is linked and nothing kept for later.
	for shared := range clientShares {
		if !linked[shared] {
			t.Errorf("clientShares names %s, which the command line does not link", shared)
		}
	}
	for _, part := range clientBuilds {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(linked)), func(path string) bool { return beneath(path, part) }) {
			t.Errorf("clientBuilds names %s, of which the command line links nothing", part)
		}
	}
}

func TestWhatIsNoClientsIsFound(t *testing.T) {
	t.Parallel()
	for linked, refused := range map[string]bool{
		"connectrpc.com/connect":                         false,
		module + "/cli/internal/cmd":                     false,
		module + "/sdk/go/api/frontseat/build/v1alpha1":  false,
		module + "/common/git":                           false,
		module + "/stack/local":                          true,
		module + "/stack/image":                          true,
		module + "/stack":                                true,
		module + "/stack/box":                            true,
		module + "/build/daemon/service":                 false,
		module + "/build/daemon/lifecycle":               false,
		module + "/build/engine/model":                   false,
		module + "/common/vcs/chosen":                    false,
		module + "/workspace/box/supervisor":             true,
		module + "/build/execution/tools/toolstest":      true,
		module + "/build/grid/worker":                    true,
		module + "/sandbox":                              true,
		module + "/workspace/server/controlplane":        true,
		module + "/workspace/box/source":                 true,
		module + "/core/secretfile":                      true,
		module + "/internal/testing/testfiles":           true,
		module + "/internal/testing/testgrid":            true,
		module + "/sandbox/internal/testing/testsandbox": true,
		module + "/sandbox/internal/testing/testbuild":   true,
		module + "/workspace/server/controlplanetest":    true,
		module + "/workspace/server/toldtest":            true,
		module + "/specs/buildtest":                      true,
	} {
		if why := notAClients(linked); (why != "") != refused {
			t.Errorf("%s: %q, want refused %v", linked, why, refused)
		}
	}
}

// gate is how a task asks the gate program (specs/cmd/gate)
// to run a verb over every module go.work uses.
// A public constructor must not force callers to name its private runtime.
func TestPublicFeatureSignaturesHideImplementationTypes(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, entry := range []string{"sandbox", "sandbox/driver", "sandbox/driver/openshell"} {
		paths, err := filepath.Glob(filepath.Join(root, entry, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		var files []*ast.File
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		for _, leak := range publicLeaks(files) {
			t.Errorf("%s exposes private implementation %s", entry, leak)
		}
	}
}

// Follow package-local aliases, types and inferred exported variables as well
// as direct selectors. Each declaration keeps its own file's import aliases.
func publicLeaks(files []*ast.File) []string {
	type declaration struct {
		node    ast.Node
		imports map[string]string
	}
	local := map[string]declaration{}
	methods := map[string][]declaration{}
	var public []declaration
	for _, file := range files {
		imports := map[string]string{}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			name := filepath.Base(path)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			imports[name] = path
		}
		add := func(name string, node ast.Node) {
			if node == nil {
				return
			}
			d := declaration{node, imports}
			local[name] = d
			if ast.IsExported(name) {
				public = append(public, d)
			}
		}
		for _, node := range file.Decls {
			switch d := node.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						add(s.Name.Name, s)
					case *ast.ValueSpec:
						for i, name := range s.Names {
							var value ast.Node = s.Type
							if value == nil && len(s.Values) > 0 {
								at := i
								if at >= len(s.Values) {
									at = 0
								}
								value = s.Values[at]
							}
							add(name.Name, value)
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil {
					add(d.Name.Name, d.Type)
					continue
				}
				name := receiverName(d.Recv.List[0].Type)
				if name != "" && ast.IsExported(d.Name.Name) {
					method := declaration{d.Type, imports}
					methods[name] = append(methods[name], method)
					if ast.IsExported(name) {
						public = append(public, method)
					}
				}
			}
		}
	}
	var leaks []string
	seen := map[ast.Node]bool{}
	var walk func(declaration)
	walk = func(d declaration) {
		if d.node == nil || seen[d.node] {
			return
		}
		seen[d.node] = true
		ast.Inspect(d.node, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := n.X.(*ast.Ident); ok {
					path := d.imports[pkg.Name]
					// What is of this repository, in no SDK and not on the
					// list of what frontseat-enterprise may import, is the
					// repository's own: no one outside can name it.
					if own, of := strings.CutPrefix(path, module+"/"); of && !forOutsiders(own) {
						leaks = append(leaks, path+"."+n.Sel.Name)
					}
				}
				return false
			case *ast.Ident:
				if next, ok := local[n.Name]; ok {
					walk(next)
					for _, method := range methods[n.Name] {
						walk(method)
					}
				}
				return false
			case *ast.StructType:
				for _, field := range n.Fields.List {
					exported := len(field.Names) == 0
					for _, name := range field.Names {
						exported = exported || ast.IsExported(name.Name)
					}
					if exported {
						walk(declaration{field.Type, d.imports})
					}
				}
				return false
			case *ast.Field:
				walk(declaration{n.Type, d.imports})
				return false
			case *ast.FuncLit:
				walk(declaration{n.Type, d.imports})
				return false
			}
			return true
		})
	}
	for _, d := range public {
		walk(d)
	}
	return leaks
}

// Normalize both ordinary and instantiated pointer/value receivers.
func receiverName(receiver ast.Expr) string {
	for {
		switch r := receiver.(type) {
		case *ast.Ident:
			return r.Name
		case *ast.StarExpr:
			receiver = r.X
		case *ast.IndexExpr:
			receiver = r.X
		case *ast.IndexListExpr:
			receiver = r.X
		default:
			return ""
		}
	}
}

func cyclic(edges map[string][]string) bool {
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) bool
	visit = func(at string) bool {
		if visiting[at] {
			return true
		}
		if done[at] {
			return false
		}
		visiting[at] = true
		for _, next := range edges[at] {
			if visit(next) {
				return true
			}
		}
		delete(visiting, at)
		done[at] = true
		return false
	}
	for at := range edges {
		if visit(at) {
			return true
		}
	}
	return false
}
func TestLocalModuleRequirementsAreAcyclic(t *testing.T) {
	t.Parallel()
	modules := workspaceModules(t, repositoryRoot(t))
	edges, _ := moduleRequires(t, repositoryRoot(t), modules)
	for dir, required := range edges {
		for _, local := range required {
			if !slices.Contains(modules, local) {
				t.Errorf("%s requires unowned module %s", dir, local)
			}
		}
	}
	if cyclic(edges) {
		t.Errorf("local module requirement cycle: %v", edges)
	}
	if cyclic(map[string][]string{"client": {"api"}}) || !cyclic(map[string][]string{"client": {"api"}, "api": {"client"}}) {
		t.Fatal("module cycle controls failed")
	}
}

func TestEquallySpecificOwnersAreRejected(t *testing.T) {
	t.Parallel()
	if owner(policies, "sdk/go/entity/proto.go") == nil {
		t.Fatal("the unique owner must be allowed")
	}
	for _, duplicate := range []string{"sdk/go/entity", "sdk/go/entity/**"} {
		rules := append(slices.Clone(policies), policy{duplicate, []string{"server/**"}})
		if owner(rules, "sdk/go/entity/proto.go") != nil {
			t.Errorf("ambiguous ownership %s accepted", duplicate)
		}
	}
}

// moduleOrder is the Go modules of the repository from the bottom up:
// each requires only modules beneath it in this list, which is what the
// repository is built of, in the order it is built. Go holds none of
// it: under go.work a package imports any module of the workspace,
// required or not. So what a package may import of another module is
// held here, import by import
// (TestAPackageImportsOnlyWhatItsModuleRequiresBeneathIt): the module is
// beneath its own in this list, and its go.mod requires it itself; the
// rules of each package (policies) are beside that, and finer. A module
// added goes where what it requires is beneath it; one that would need a
// module below to require one above is refused, and the code is cut
// instead.
var moduleOrder = []string{
	"plugins/go/modfile",
	"sdk/go",
	// What a test of any module is helped by, and what every program is
	// built on.
	"internal/testing",
	"core",
	// What some parts use and others do not, each a module of its own.
	"common/confine",
	"common/git",
	"common/vcs",
	"common/record",

	"common/runner",

	"dice",
	"build/grid",
	"build/engine",
	"build/execution",
	"build/daemon",

	// The programs, each a thin main over the part it runs.

	"cli",
	"specs",
}

// moduleOf is the module a file or a package's directory is of: the
// longest module directory it is beneath; "" for one of none.
func moduleOf(path string) string {
	path = filepath.ToSlash(path)
	found := ""
	for _, dir := range moduleOrder {
		if beneath(path, dir) && len(dir) > len(found) {
			found = dir
		}
	}
	return found
}

// above returns each requirement that is not beneath the module that
// requires it, in an order of modules, as "module requires other".
func above(order []string, requires map[string][]string) []string {
	var out []string
	for dir, required := range requires {
		at := slices.Index(order, dir)
		for _, other := range required {
			if beneath := slices.Index(order, other); at < 0 || beneath < 0 || beneath >= at {
				out = append(out, dir+" requires "+other)
			}
		}
	}
	slices.Sort(out)
	return out
}

// The modules are built from the bottom up: each requires only modules
// beneath it in moduleOrder, and every module of the workspace is in it.
// So a change to one rebuilds what is above it and nothing beside it.
func TestAModuleRequiresOnlyWhatIsBeneathIt(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	modules := workspaceModules(t, root)
	if listed := slices.Sorted(slices.Values(moduleOrder)); !slices.Equal(listed, modules) {
		t.Fatalf("the order names %v, and the workspace's modules are %v", listed, modules)
	}
	requires, _ := moduleRequires(t, root, modules)
	for _, each := range above(moduleOrder, requires) {
		t.Errorf("%s, which is not beneath it: a module requires only what is beneath it in moduleOrder", each)
	}
	// The controls: a requirement beneath is allowed; one above, of
	// itself, or of a module the order does not name, is found.
	order := []string{"low", "middle", "high"}
	if found := above(order, map[string][]string{"high": {"low", "middle"}, "middle": {"low"}}); len(found) != 0 {
		t.Errorf("requirements beneath were found: %v", found)
	}
	if found := above(order, map[string][]string{"low": {"high"}, "middle": {"middle", "absent"}}); !slices.Equal(found, []string{"low requires high", "middle requires absent", "middle requires middle"}) {
		t.Errorf("of the requirements above, found %v", found)
	}
}

// moduleRequires reads, of each module, the modules of this repository
// its go.mod requires, by their directories: all of them, and those it
// requires itself, for what its own packages import (not // indirect).
func moduleRequires(t *testing.T, root string, modules []string) (all, itself map[string][]string) {
	t.Helper()
	all, itself = map[string][]string{}, map[string][]string{}
	for _, dir := range modules {
		var mod struct {
			Require []struct {
				Path     string
				Indirect bool
			}
		}
		goJSON(t, filepath.Join(root, dir), &mod, "mod", "edit", "-json")
		for _, require := range mod.Require {
			local, ok := strings.CutPrefix(require.Path, module+"/")
			if !ok {
				continue
			}
			all[dir] = append(all[dir], local)
			if !require.Indirect {
				itself[dir] = append(itself[dir], local)
			}
		}
	}
	return all, itself
}

// crossings returns each import, by a file, of a package of another
// module of the repository that its own module may not reach: one that
// is not beneath it in moduleOrder, or that its go.mod does not require
// itself. A test file is held as any other: a test builds with its
// module.
func crossings(requires, imports map[string][]string) []string {
	var out []string
	for file, imported := range imports {
		file = filepath.ToSlash(file)
		from := moduleOf(file)
		for _, each := range imported {
			path, local := strings.CutPrefix(each, module+"/")
			to := moduleOf(path)
			switch {
			case !local || to == from && to != "":
			case from == "" || to == "":
				out = append(out, fmt.Sprintf("%s imports %s: one of them is of no module in moduleOrder", file, path))
			case slices.Index(moduleOrder, to) > slices.Index(moduleOrder, from):
				out = append(out, fmt.Sprintf("%s imports %s, of the module %s, which is not beneath its own, %s, in moduleOrder", file, path, to, from))
			case !slices.Contains(requires[from], to):
				out = append(out, fmt.Sprintf("%s imports %s, of the module %s, which %s/go.mod does not require itself", file, path, to, from))
			}
		}
	}
	slices.Sort(out)
	return out
}

// Under go.work a package imports any module of the workspace, whatever
// its go.mod says. So every import, a test's too, of a package of
// another module is held to the order of the modules and to what the
// importing module's go.mod requires itself.
func TestAPackageImportsOnlyWhatItsModuleRequiresBeneathIt(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	_, requires := moduleRequires(t, root, workspaceModules(t, root))
	for _, each := range crossings(requires, importsUnder(t, root, root)) {
		t.Error(each)
	}
	// The controls: an import within a module, of a module beneath that
	// is required, and of what is not this repository's are allowed; an
	// import of a module above, of one beneath that go.mod does not
	// require, and of what is of no module are found, in a test too.
	required := map[string][]string{"core": {"internal/testing"}, "build/engine": {"core"}, "cli": {"build/engine", "internal/testing"}}
	allowed := map[string][]string{
		"build/engine/box/box.go": {module + "/build/engine/local", module + "/core/plain", "os"},
		"core/poll/poll_test.go":  {module + "/internal/testing/testrun"},
		"cli/service_test.go":     {module + "/build/engine/internal/testing/testgrid", module + "/cli/internal/testing/drivertest", "connectrpc.com/connect"},
		"cli/driver/driver.go":    {module + "/cli"},
	}
	if found := crossings(required, allowed); len(found) != 0 {
		t.Errorf("imports beneath and required were found: %v", found)
	}
	refused := map[string][]string{
		"internal/testing/testfiles/tree.go": {module + "/build/engine/local"},
		"core/poll/poll_test.go":             {module + "/cli/internal/testing/testcli"},
		"cli/service.go":                     {module + "/core/poll"},
		"build/engine/engine.go":             {module + "/server/internal/build"},
	}
	want := []string{
		"build/engine/engine.go imports server/internal/build: one of them is of no module in moduleOrder",
		"cli/service.go imports core/poll, of the module core, which cli/go.mod does not require itself",
		"core/poll/poll_test.go imports cli/internal/testing/testcli, of the module cli, which is not beneath its own, core, in moduleOrder",
		"internal/testing/testfiles/tree.go imports build/engine/local, of the module build/engine, which is not beneath its own, internal/testing, in moduleOrder",
	}
	if found := crossings(required, maps.Clone(refused)); !slices.Equal(found, want) {
		t.Errorf("of the imports planted, found %v, want %v", found, want)
	}
}
