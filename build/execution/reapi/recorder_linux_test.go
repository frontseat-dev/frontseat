//go:build frontseat_observation && (amd64 || arm64)

package reapi_test

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

var recorderBinary = flag.String("recorder-binary", "", "Linux test executable of build/grid/internal/action for the worker architecture")

// The recorder is an ordinary executable in the input root. No platform
// property, fixed mount point, or auxiliary metadata is required.
func TestRecorderTravelsAsAnActionInput(t *testing.T) {
	if *recorderBinary == "" {
		t.Skip("supply -recorder-binary to exercise the worker")
	}
	binary, err := os.ReadFile(*recorderBinary)
	if err != nil {
		t.Fatal(err)
	}
	grid := reapitest.Dial(t)
	const source = "#include \"value.h\"\n#if __has_include(\"optional.h\")\n#include \"optional.h\"\n#else\n#define EXTRA 0\n#endif\n"
	const flags = " -MMD -MF inputs.d -c src/main.c -o result; cat inputs.d"
	var includes, sum strings.Builder
	for i := range 256 {
		fmt.Fprintf(&includes, "#include \"h%d.h\"\n", i)
		fmt.Fprintf(&sum, "+H%d", i)
	}
	for _, tc := range []struct {
		name, command, body string
		headers             int
	}{
		{"small", "ls src >/dev/null; gcc" + flags, "int value(void){return VALUE+EXTRA;}\n", 0},
		{"headers", "gcc -O2" + flags, includes.String() + "int value(void){return VALUE+EXTRA" + sum.String() + ";}\n", 256},
		{"cpp", "g++ -O2" + flags, "#include <algorithm>\n#include <vector>\nint value(std::vector<int> v){std::sort(v.begin(),v.end()); return v.at(0)+VALUE+EXTRA;}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"src/value.h": "#define VALUE 7\n", "src/unused": "other", "src/main.c": source + tc.body}
			for i := range tc.headers {
				files[fmt.Sprintf("src/h%d.h", i)] = fmt.Sprintf("#define H%d %d\n", i, i)
			}
			a := shell(root(t, files), tc.command)
			a.Arguments = []string{"/bin/sh", "-ec", tc.command}
			a.Told = composeSetup(t)
			a.Fresh = true
			a.Outputs = []string{"result"}
			recorded := a
			recorded.Written = map[string]execution.Written{"record-test": {Content: binary, Executable: true}}
			recorded.Arguments = append([]string{"./record-test"}, a.Arguments...)
			recorded.Outputs = []string{"result", "access.json"}
			var predictions []execution.Observation
			base := compileSources(files)
			var baseline execution.Held
			for _, first := range []bool{false, true} {
				order := []execution.Action{a, recorded}
				if first {
					slices.Reverse(order)
				}
				control, got := freshCompile(t, grid, order[0]), freshCompile(t, grid, order[1])
				if first {
					control, got = got, control
				}
				if string(got.Stdout) != string(control.Stdout) || got.Outputs["result"] != control.Outputs["result"] {
					t.Fatal("recording changed compilation")
				}
				paths := compilerReport(t, grid, got, tc.headers+2)
				if tc.name == "small" && !slices.Contains(paths["listed"], "src") {
					t.Fatal("lost directory listing")
				}
				if !slices.Contains(paths["missing"], "src/optional.h") || !slices.Contains(paths["written"], "result") || !slices.Contains(paths["readAfterWrite"], "inputs.d") || slices.Contains(paths["readBeforeWrite"], "src/unused") {
					t.Fatalf("unexpected accesses: %v", paths)
				}
				if control.Worked > 0 && got.Worked > 0 {
					t.Logf("sample %s plain_ns=%d traced_ns=%d", tc.name, control.Worked, got.Worked)
				} else {
					t.Log("worker did not provide usable timings for this pair")
				}
				predicted, ok := execution.ProjectAccesses(base.Staged(), paths)
				if !ok || !predicted.Holds(base) {
					t.Fatal("could not reconcile recorder and compiler reports")
				}
				predictions = append(predictions, predicted)
				if first && baseline != control.Outputs["result"] {
					t.Fatal("unstable baseline")
				}
				baseline = control.Outputs["result"]
			}
			if tc.name == "small" {
				checkMissingReports(t, grid, recorded)
				checkCreatedLink(t, grid, recorded)
				return
			}
			for _, edit := range []struct {
				name, content string
				changed       bool
			}{
				{"src/unused", "different", false},
				{"src/value.h", "#define VALUE 9\n", true},
				{"src/optional.h", "#define EXTRA 3\n", true},
			} {
				next := maps.Clone(files)
				next[edit.name] = edit.content
				cone := compileSources(next)
				// Keep the same nonce and the same command for every edit.
				modified := a
				modified.Root = t.TempDir()
				testfiles.Tree(t, modified.Root, next)
				actual := freshCompile(t, grid, modified).Outputs["result"] != baseline
				for _, predicted := range predictions {
					if change := !predicted.Holds(cone); change != actual || actual != edit.changed {
						t.Errorf("%s: prediction=%t output changed=%t want=%t", edit.name, change, actual, edit.changed)
					}
				}
			}
		})
	}
}

func compileSources(files map[string]string) execution.Cone {
	c := execution.Cone{Files: map[string]execution.Entry{}}
	for name, data := range files {
		c.Files[name] = execution.Entry{Digest: execution.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), Size: int64(len(data))}}
	}
	return c
}

func freshCompile(t *testing.T, grid *reapi.Grid, a execution.Action) execution.Result {
	t.Helper()
	r, err := grid.Execute(t.Context(), a)
	if err != nil || r.ExitCode != 0 || r.Cached || r.Observation != nil || !r.Outputs["result"].Digest.Valid() {
		t.Fatalf("compile: %v exit=%d stderr=%s", err, r.ExitCode, r.Stderr)
	}
	return r
}

func accessReport(t *testing.T, grid *reapi.Grid, got execution.Result) map[string][]string {
	t.Helper()
	held, ok := got.Outputs["access.json"]
	if !ok || held.Directory || !held.Digest.Valid() {
		t.Fatal("missing access report")
	}
	dest := filepath.Join(t.TempDir(), "access.json")
	if err := grid.Materialize(t.Context(), held, dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]map[string][]string
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report["frontseat.filesystem.v1"]
}

func checkCreatedLink(t *testing.T, grid *reapi.Grid, a execution.Action) {
	t.Helper()
	const script = "ln -sT settings pointer; cat pointer/config 2>/dev/null > result || echo default > result"
	a.Arguments = []string{"./record-test", "/bin/sh", "-ec", script}
	files := map[string]string{"settings/other": "data"}
	a.Root = root(t, files)
	a.Fresh = false
	execute := func(wantCached bool) execution.Result {
		t.Helper()
		got, err := grid.Execute(t.Context(), a)
		if err != nil || got.ExitCode != 0 || got.Cached != wantCached || got.Observation != nil || !got.Outputs["result"].Digest.Valid() || !got.Outputs["access.json"].Digest.Valid() {
			t.Fatalf("created link: err=%v exit=%d cached=%t want=%t stderr=%s", err, got.ExitCode, got.Cached, wantCached, got.Stderr)
		}
		return got
	}
	first := execute(false)
	cached := execute(true)
	if !maps.Equal(first.Outputs, cached.Outputs) {
		t.Fatal("cache changed the result or access report")
	}
	paths := accessReport(t, grid, cached)
	base := compileSources(files)
	prediction, ok := execution.ProjectAccesses(base.Staged(), paths)
	if !ok || !prediction.Holds(base) {
		t.Fatalf("created link: %v", paths)
	}
	control := a
	control.Arguments = a.Arguments[1:]
	control.Written = nil
	control.Fresh = true
	control.Outputs = []string{"result"}
	for _, name := range []string{"settings/other", "settings/config"} {
		next := maps.Clone(files)
		next[name] = "edited"
		a.Root = t.TempDir()
		testfiles.Tree(t, a.Root, next)
		control.Root = a.Root
		actual := freshCompile(t, grid, control).Outputs["result"]
		if execute(false).Outputs["result"] != actual {
			t.Fatalf("recording changed the result for %s", name)
		}
		changed := actual != first.Outputs["result"]
		if changed != (name == "settings/config") || prediction.Holds(compileSources(next)) == changed {
			t.Errorf("edit %s changed=%t paths=%v", name, changed, paths)
		}
	}
}

func compilerReport(t *testing.T, grid *reapi.Grid, got execution.Result, want int) map[string][]string {
	t.Helper()
	paths := accessReport(t, grid, got)
	deps, ok := execution.DepfileInputs(got.Stdout, "result")
	if !ok || !slices.Contains(deps, "src/value.h") || !slices.Contains(deps, "src/main.c") {
		t.Fatalf("GCC report: %q", got.Stdout)
	}
	for _, file := range deps {
		if _, found := slices.BinarySearch(paths["readBeforeWrite"], file); !found {
			t.Errorf("GCC read %s but the recorder missed it: %v", file, paths)
		}
	}
	if len(deps) != want {
		t.Fatalf("GCC reported %d dependencies, want %d", len(deps), want)
	}
	paths["toolInputs"] = deps
	return paths
}

func checkMissingReports(t *testing.T, grid *reapi.Grid, a execution.Action) {
	t.Helper()
	a.Arguments = []string{"./record-test", "/bin/sh", "-ec", "echo diagnostic >&2; exit 23"}
	failed, err := grid.Execute(t.Context(), a)
	if err != nil || failed.Cached || failed.ExitCode != 23 || string(failed.Stderr) != "diagnostic\n" {
		t.Fatalf("failed command: %v exit=%d stderr=%s", err, failed.ExitCode, failed.Stderr)
	}
	if _, present := failed.Outputs["access.json"]; present {
		t.Fatal("published a failed command's report")
	}

	// A single unterminated path at the kernel limit must also suppress
	// evidence collected before and after the failed lookup.
	overlong := "test -f src/main.c; cat " + strings.Repeat("x", 4096) + " 2>/dev/null && exit 1; echo complete > result"
	a.Arguments = []string{"./record-test", "/bin/sh", "-ec", overlong}
	if _, ok := freshCompile(t, grid, a).Outputs["access.json"]; ok {
		t.Fatal("published a truncated path report")
	}

	// A command cannot supply a successful report by occupying the
	// recorder's output path, even when tracing yielded no report.
	for _, script := range []string{"echo complete > result", overlong} {
		a.Arguments = []string{"./record-test", "/bin/sh", "-ec", script + "; echo '{}' > access.json"}
		collision, err := grid.Execute(t.Context(), a)
		if err != nil || collision.ExitCode != 125 || !strings.Contains(string(collision.Stderr), "access.json") {
			t.Fatalf("recorder output collision: err=%v exit=%d stderr=%s", err, collision.ExitCode, collision.Stderr)
		}
	}

	// Many distinct probes exceed the recorder budget. Preserve the
	// result and omit the entire report instead of exposing a prefix.
	a.Arguments = []string{"./record-test", "/bin/sh", "-ec", "i=0; while [ $i -lt 1024 ]; do test ! -e " + strings.Repeat("x", 80) + "$i; i=$((i+1)); done; echo complete > result"}
	done := freshCompile(t, grid, a)
	if _, present := done.Outputs["access.json"]; present {
		t.Fatal("published an incomplete report")
	}
}
