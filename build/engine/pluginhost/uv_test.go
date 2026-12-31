package pluginhost_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

const uvRoot = "[project]\nname = \"app\"\nversion = \"0.1.0\"\ndependencies = [\"lib\", \"idna==3.10\"]\n\n[tool.uv.sources]\nlib = { workspace = true }\n\n[tool.uv.workspace]\nmembers = [\"packages/*\"]\n"

// uvLock is a workspace's lock as uv 0.13 writes it: a virtual root, a
// member built from its directory, and one package of PyPI.
const uvLock = `version = 1
revision = 5
requires-python = ">=3.12"

[manifest]
members = [
    "app",
    "lib",
]

[[package]]
name = "app"
version = "0.1.0"
source = { virtual = "." }
dependencies = [
    { name = "idna" },
    { name = "lib" },
]

[[package]]
name = "idna"
version = "3.10"
source = { registry = "https://pypi.org/simple" }
sdist = { url = "https://files.pythonhosted.org/packages/f1/70/7703c29685631f5a7590aa73f1f1d3fa9a380e654b86af429e0934a32f7d/idna-3.10.tar.gz", hash = "sha256:12f65c9b470abda6dc35cf8e63cc574b1c52b11df2c86030af0ac09b01b13ea9", size = 190490, upload-time = "2024-09-15T18:07:39.745Z" }
wheels = [
    { url = "https://files.pythonhosted.org/packages/76/c6/c88e154df9c4e1a2a66ccf0005a88dfb2650c1dffb6f5ce603dfbd452ce3/idna-3.10-py3-none-any.whl", hash = "sha256:946d195a0d259cbba61165e88e65941f16e9b36ea6ddb97f00452bae8b1287d3", size = 70442, upload-time = "2024-09-15T18:07:37.964Z" },
]

[[package]]
name = "lib"
version = "0.1.0"
source = { editable = "packages/lib" }
`

// uvLaunch copies the fetch cache and syncs in a relocatable virtual
// environment. The interpreter link is relative to the staged Python.
const uvLaunch = `import os, shutil, subprocess, sys, tempfile
from pathlib import Path
def copied(source, target):
    shutil.copy2(source, target)
    os.chmod(target, os.stat(target).st_mode | 0o200)
cache = os.path.expanduser("~/.cache/uv")
copy = os.path.join(tempfile.mkdtemp(), "uv")
if os.path.isdir(cache):
    shutil.copytree(cache, copy, symlinks=True, copy_function=copied)
subprocess.run(["uv", "venv", "--relocatable", "--python", "python", "--no-python-downloads", "--offline", "--cache-dir", copy, ".venv"], check=True)
subprocess.run(sys.argv[1:] + ["--cache-dir", copy], check=True)
# uv makes the scripts relocatable. The staged interpreter moves with
# the action root too, so keep its path relative to the environment.
python = Path(".venv/bin/python")
target = python.resolve(strict=True)
python.unlink()
python.symlink_to(os.path.relpath(target, python.parent))
# With no fixed base home CPython follows the interpreter symlink.
config = Path(".venv/pyvenv.cfg")
config.write_text("".join(line for line in config.read_text().splitlines(keepends=True) if not line.startswith("home = ")))
`

// uvCompile is how the resolve starts uv pip compile: the pinned Python
// writes the build constraints after the first "--", and each group of
// requirements after a "--" of its own, into a file each, and runs the
// command before them over each group's file, held to the constraints'.
const uvCompile = `import os, subprocess, sys, tempfile
records = sys.argv[1]
words = sys.argv[2:]
at = words.index("--")
command, groups = words[:at], [[]]
for word in words[at + 1:]:
    if word == "--":
        groups.append([])
    else:
        groups[-1].append(word)
def written(lines):
    handle, path = tempfile.mkstemp(suffix=".in")
    os.write(handle, "".join(line + "\n" for line in lines).encode())
    os.close(handle)
    return path
constraints, groups = groups[0], groups[1:]
if constraints:
    command = command + ["--constraints", written(constraints)]
os.makedirs(records, exist_ok=True)
for n, group in enumerate(groups):
    ran = subprocess.run(command + ["--output-file", os.path.join(records, f"{n}.txt"), written(group)]).returncode
    if ran != 0:
        sys.exit(ran if ran > 0 else 128 - ran)
`

// uvThen is how the fetch starts its two commands: the pinned Python runs
// the one before the first "--" and, where it succeeded, the one after.
const uvThen = `import os, subprocess, sys
records, checked = sys.argv[1], sys.argv[2]
words = sys.argv[3:]
at = words.index("--")
for name in sorted(os.listdir(records)):
    ran = subprocess.run(words[:at] + ["--target", os.path.join(checked, name), "--requirements", os.path.join(records, name)]).returncode
    if ran != 0:
        sys.exit(ran if ran > 0 else 128 - ran)
os.execvp(words[at + 1], words[at + 1:])
`

func uvContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"uv": "0.13.10", "python": "3.13.18"}}
}

func uvSource() files {
	return files{
		"app/pyproject.toml":              uvRoot,
		"app/uv.lock":                     uvLock,
		"app/.python-version":             "3.13\n",
		"app/packages/lib/pyproject.toml": "[project]\nname = \"lib\"\nversion = \"0.1.0\"\n",
		"app/packages/lib/conftest.py":    "raise RuntimeError('analysis must never execute Python')\n",
	}
}

func uvFixture() conformance.Fixture {
	context := uvContext()
	sync := []string{"uv", "sync", "--locked", "--all-packages", "--python", "python", "--no-python-downloads"}
	// The resolve records what lib is built with, setuptools, at one
	// version with its files' sha256, reading no file; the fetch brings the record into
	// the cache checked, then syncs what the lock names of PyPI and none
	// of the workspace's own projects.
	pip := []string{"--no-config", "--default-index=https://pypi.org/simple", "--python", "python", "--no-python-downloads"}
	resolve := &pluginv1.Command{Arguments: append(append(append([]string{"python", "-c", uvCompile, ".frontseat-uv/records/", "uv", "pip", "compile"}, pip...), "--generate-hashes", "--no-header", "--no-annotate", "--", "--"), "setuptools>=40.8.0")}
	fetch := &pluginv1.Command{Arguments: append(append(append(append([]string{"python", "-c", uvThen, ".frontseat-uv/records/", ".frontseat-uv/checked", "uv", "pip", "install"}, pip...), "--require-hashes", "--"), sync...), "--no-install-workspace")}
	// Offline, uv is started by the pinned Python, which copies the
	// handed cache into the action's own temporary directory, and builds
	// the workspace's projects into wheels.
	install := &pluginv1.Command{Arguments: append(append([]string{"python", "-I", "-S", "-c", uvLaunch}, sync...), "--offline", "--no-editable", "--link-mode", "hardlink")}
	settings := []*pluginv1.Input{pluginhost.SourceInput("pyproject.toml"), pluginhost.SourceInput("uv.lock"), pluginhost.SourceInput(".python-version")}
	fetched := append(append([]*pluginv1.Input{}, settings...), pluginhost.SourceInput("packages/lib/pyproject.toml"), pluginhosttest.OutputInput("fetch/build"))
	installed := append(append([]*pluginv1.Input{}, settings...), pluginhost.SourceInput("packages/lib/**"), pluginhosttest.OutputInput("fetch/packages"))
	malformed := uvSource()
	malformed["app/uv.lock"] = strings.Replace(uvLock, "hash = \"sha256:946d", "hash = \"md5:946d", 1)
	return arrangingNothing(context, conformance.Fixture{
		Name: "uv",
		ABI:  59, Description: &pluginv1.DescribeResponse{Name: "uv", Interests: []string{"**/pyproject.toml", "!**/.venv/**", "!**/node_modules/**", "!**/testdata/**"}},
		Source: uvSource(),
		Absent: files{"app/pyproject.toml": "[tool.ruff]\n"}, Malformed: malformed, ErrorCode: "INVALID_LOCK",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "uv-workspace", Manifest: "app/pyproject.toml", Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "python-install", Name: "app"}, Artifacts: []*pluginv1.OutputRef{{Action: "install", Output: ".venv/"}}}}, Actions: []*pluginv1.Action{
			{Name: "fetch/build", Command: resolve, Outputs: []*pluginv1.Output{{Path: ".frontseat-uv/records/"}}, Tools: []string{"uv", "python"}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "fetch/packages", Command: fetch, Inputs: fetched, Outputs: []*pluginv1.Output{{Path: "~/.cache/uv/", Optional: true}}, Tools: []string{"uv", "python"}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "install", Command: install, Inputs: installed, Outputs: []*pluginv1.Output{{Path: ".venv/"}}, Tools: []string{"uv", "python"}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
		}}},
		Reads: []conformance.Observation{
			{Import: "read", Argument: "app/pyproject.toml", Found: true},
			{Import: "read", Argument: "app/uv.lock", Found: true},
			{Import: "glob", Argument: ".python-version\x00uv.toml\x00packages/lib/setup.py\x00packages/lib/setup.cfg", Directory: "app", Found: true},
		},
	})
}

// What the fetch cannot bring as the lock says is refused by its own
// reason through the real module; the control is the workspace, which is
// built.
func TestUvRefusesWhatItsFetchCannotBring(t *testing.T) {
	t.Parallel()
	uv := conformance.Plugin(t, "uv")
	analyze := func(s files) error {
		var answer pluginv1.AnalyzeResponse
		_, err := uv.Call(t.Context(), s, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: uvContext()}, &answer)
		return err
	}
	if err := analyze(uvSource()); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ from, to, reason string }{
		"another index": {"https://pypi.org/simple", "https://example.com/simple", "REGISTRY_NOT_SERVED"},
		"git":           {`{ registry = "https://pypi.org/simple" }`, `{ git = "https://github.com/kjd/idna?tag=v3.10" }`, "RESOLUTION_NOT_SERVED"},
		"beyond root":   {`{ editable = "packages/lib" }`, `{ editable = "../lib" }`, "RESOLUTION_NOT_SERVED"},
	} {
		t.Run(name, func(t *testing.T) {
			source := uvSource()
			source["app/uv.lock"] = strings.Replace(uvLock, c.from, c.to, 1)
			var failure *pluginhost.Error
			if err := analyze(source); !errors.As(err, &failure) || failure.Reason != c.reason {
				t.Fatalf("not refused by %s: %v", c.reason, err)
			}
		})
	}
}

func BenchmarkUvAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "uv")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: uvContext()}
	benchmarkAnalysis(b, plugin, "uv", uvSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkUvAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 316–345 us and 781 allocations
// on 2026-12-01: the manifest and the lock read as TOML, the settings
// beside them globbed, and two actions held by the host. npm's, beside
// it, measured 123–129 us and 596. On 2026-12-03 main measured 791, and
// the resolve of build requirements, an action of its own whose record
// the fetch reads, 849–852: the owner raised the budget to 855 for it.
func TestBudgetOfUvAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 855}, BenchmarkUvAnalyze)
}
