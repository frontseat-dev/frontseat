//go:build frontseat_observation && (arm64 || amd64)

package lifecycle

import (
	"context"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func recordedPaths(t *testing.T, ctx context.Context, storage *Storage, hash string, size int64) map[string][]string {
	t.Helper()
	report := embeddedReport(t, ctx, storage, hash, size)
	paths := map[string][]string{}
	for kind, list := range report.Fields {
		for _, v := range list.GetListValue().Values {
			paths[kind] = append(paths[kind], v.GetStringValue())
		}
	}
	return paths
}

// Always execute both sides. The prediction is made before the second
// execution and never reaches the cache or the scheduler.
func TestFilesystemPredictions(t *testing.T) {
	ctx, grid, storage := embeddedExecutor(t)
	type edit struct{ name, value, want string }
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	tool := func(t *testing.T, name string, args ...string) string {
		t.Helper()
		b, err := exec.CommandContext(ctx, name, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return quote(strings.TrimSpace(string(b)))
	}
	totals := map[string]int{}
	run := func(label, command string, base comparisonInputs, edits ...edit) {
		t.Run(label, func(t *testing.T) {
			switch label {
			case "rust":
				command = tool(t, "rustc", "--print", "sysroot") + "/bin/rustc " + command
			case "node":
				command = tool(t, "node", "-p", "process.execPath") + " " + command
			}
			base["README.md"] = "docs"
			first := base.run(t, ctx, grid, command)
			paths := recordedPaths(t, ctx, storage, first.Action.Hash, first.Action.Size)
			if label == "cpp" || label == "rust" {
				deps := compilerInputs(t, first)
				want := "links/inc/value.h"
				if label == "rust" {
					want = "asset file"
				}
				if !slices.Contains(deps, want) {
					t.Fatalf("missing %q in %q", want, deps)
				}
				paths["toolInputs"] = deps
			}
			holds, uncertain := base.prediction(t, paths)
			control := "hit"
			for _, change := range append([]edit{{"repeat", "", control}, {"README.md", "updated", control}}, edits...) {
				t.Run(change.name, func(t *testing.T) {
					next := maps.Clone(base)
					if change.value == "DELETE" {
						delete(next, change.name)
					} else if change.name != "repeat" {
						next[change.name] = change.value
					}
					matches := holds(next)
					actual := next.run(t, ctx, grid, command)
					changed := first.Outputs["tmp/out"].Digest != actual.Outputs["tmp/out"].Digest
					var got string
					switch {
					case !matches && changed:
						got = "miss"
					case !matches:
						got = "extra"
					case uncertain && changed:
						got = "uncertain-change"
					case uncertain:
						got = "uncertain"
					case changed:
						t.Fatal("unsafe hit: output changed despite matching inputs")
					default:
						got = "hit"
					}
					totals[got]++
					if got != change.want || changed != (change.want == "miss" || change.want == "uncertain-change") {
						t.Errorf("got %s (output changed=%t), want %s; accesses %v", got, changed, change.want, paths)
					}
				})
			}
		})
	}
	run("go", quote(runtime.GOROOT())+"/bin/go tool compile -p sample -trimpath \"$PWD=>.\" -o tmp/out plain.go",
		comparisonInputs{"plain.go": "package sample; func Value() int {return 1}"},
		edit{"plain.go", "package sample; func Value() int {return 2}", "miss"},
		edit{"other.go", "package sample", "hit"})
	run("cpp", "g++ @flags.rsp -MMD -MF tmp/dep -c main.cc -o tmp/out; cat tmp/dep",
		comparisonInputs{
			"main.cc":   "#include <value.h>\n#if __has_include(\"optional.h\")\n#include \"optional.h\"\n#else\n#define EXTRA 0\n#endif\nint sum(){return VALUE+EXTRA+FLAG;}\n",
			"flags.rsp": "-Ilinks/inc -DFLAG=0", "links/inc": "->mid", "links/mid": "->../versions/v1", "versions/v1/value.h": "#define VALUE 1\n", "versions/v2/value.h": "#define VALUE 3\n"},

		edit{"links/mid", "->../versions/v2", "miss"},
		edit{"versions/v1/value.h", "#define VALUE 2\n", "miss"},
		edit{"versions/v1/value.h", "#define VALUE 1 // comment\n", "extra"},
		edit{"versions/v2/value.h", "#define VALUE 9\n", "hit"},
		edit{"flags.rsp", "-Ilinks/inc -DFLAG=42", "miss"},
		edit{"optional.h", "#define EXTRA 8\n", "miss"})
	run("rust", "--edition=2021 --crate-type lib --emit=obj=tmp/out,dep-info=tmp/dep lib.rs; cat tmp/dep",
		comparisonInputs{"lib.rs": "mod helper; #[no_mangle] pub fn sum()->u8 { helper::N + include_bytes!(\"asset file\")[0] }", "helper.rs": "pub const N:u8=1;", "asset file": "a"},
		edit{"helper.rs", "pub const N:u8=3;", "miss"},
		edit{"asset file", "b", "miss"},
		edit{"ignored.rs", "// ignored", "hit"})
	run("node", "build.cjs",
		comparisonInputs{"build.cjs": "const fs=require('node:fs');fs.writeFileSync('tmp/out',require('./cfg.json').key + (fs.existsSync('local') ? fs.readFileSync('local','utf8') : ''))", "cfg.json": "{\"key\":\"first\"}"},
		edit{"cfg.json", "{\"key\":\"second\"}", "miss"},
		edit{"local", "suffix", "miss"},
		edit{"ignored.json", "{}", "hit"})
	run("listing", "LC_ALL=C ls -1 data > tmp/out",
		comparisonInputs{"data/a": "a", "data/b": "b"},
		edit{"data/a", "changed", "hit"},
		edit{"data/a", "DELETE", "miss"},
		edit{"data/c", "added", "miss"})
	run("generator", "cat source > tmp/new; mv -f tmp/new generated; cat generated > tmp/out",
		comparisonInputs{"source": "a", "generated": "old"},
		edit{"generated", "other", "extra"},
		edit{"source", "b", "miss"})
	run("mkdir", "if mkdir lock 2>/dev/null; then echo new; else echo exists; fi > tmp/out",
		comparisonInputs{},
		edit{"lock/owner", "me", "miss"})
	run("link", "if ln -T src claim 2>/dev/null; then echo new; else echo exists; fi > tmp/out",
		comparisonInputs{"src": "data"},
		edit{"claim", "present", "miss"})
	run("mkdir-reverse", "if mkdir lock 2>/dev/null; then echo new; else echo exists; fi > tmp/out",
		comparisonInputs{"lock/owner": "me"},
		edit{"lock/owner", "DELETE", "miss"})
	run("link-reverse", "if ln -T src claim 2>/dev/null; then echo new; else echo exists; fi > tmp/out",
		comparisonInputs{"src": "data", "claim": "present"},
		edit{"claim", "DELETE", "miss"})
	run("link-source", "if ln -T src claim 2>/dev/null; then echo new; else echo failed; fi > tmp/out",
		comparisonInputs{},
		edit{"src", "data", "miss"},
		edit{"claim", "present", "extra"})
	run("symlink", "if ln -sT src pointer 2>/dev/null; then echo new; else echo exists; fi > tmp/out",
		comparisonInputs{},
		edit{"pointer", "file", "miss"}, edit{"src", "unused", "hit"})
	run("created-link", "ln -sT config pointer; if test -f pointer; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{}, edit{"config", "present", "miss"})
	run("created-directory-link", "ln -sT settings pointer; cat pointer/config 2>/dev/null > tmp/out || echo default > tmp/out",
		comparisonInputs{"settings/other": "x"}, edit{"settings/config", "present", "miss"}, edit{"settings/other", "changed", "hit"})
	run("created-link-present", "ln -sT config pointer; if test -f pointer; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{"config": "x"}, edit{"config", "DELETE", "miss"})
	run("created-link-chain", "ln -sT config pointer; ln -sT pointer second; if test -f second; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{}, edit{"config", "present", "miss"})
	run("copied-link", "ln -sT config pointer; ln -P pointer second; if test -f second; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{}, edit{"config", "present", "miss"})
	run("unlink", "if rm target 2>/dev/null; then echo removed; else echo absent; fi > tmp/out",
		comparisonInputs{"target": "data"},
		edit{"target", "DELETE", "miss"})
	run("rename-directory", "mv src moved; cat moved/data > tmp/out",
		comparisonInputs{"src/data": "a", "src/unread": "x"},
		edit{"src/data", "b", "miss"},
		edit{"src/unread", "y", "hit"})
	run("remove-empty-directory", "if rmdir tmp 2>/dev/null; then mkdir tmp; echo empty > tmp/out; else echo full > tmp/out; fi",
		comparisonInputs{}, edit{"tmp/child", "x", "miss"})
	run("remove-directory", "if rmdir data 2>/dev/null; then echo empty; elif test -d data; then echo full; else echo absent; fi > tmp/out",
		comparisonInputs{"data/child": "a"},
		edit{"data/child", "b", "hit"},
		edit{"data/child", "DELETE", "miss"})
	run("scratch-directory", "mkdir scratch; echo x > scratch/file; if rmdir scratch 2>/dev/null; then exit 1; fi; rm -r scratch; echo ok > tmp/out",
		comparisonInputs{})
	run("absolute-lookup", `if test -f "$PWD//enabled"; then echo yes; else echo no; fi > tmp/out`,
		comparisonInputs{}, edit{"enabled", "enable", "miss"})
	run("parent-lookup", "if test -f links/alias/../enabled; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{"links/alias": "->../versions/v1", "versions/v1/marker": "x"},
		edit{"versions/enabled", "enabled", "miss"},
		edit{"links/enabled", "->../versions/v1/marker", "hit"})
	run("rename-parent", "mv links/alias/../src moved; cat moved/data > tmp/out",
		comparisonInputs{"links/alias": "->../versions/v1", "versions/v1/marker": "x", "versions/src/data": "a", "other/v1/marker": "x", "other/src/data": "c"},
		edit{"versions/src/data", "b", "miss"},
		edit{"links/alias", "->../other/v1", "miss"},
		edit{"other/src/data", "unused", "hit"})
	run("rename-parent-outside", "mv links/alias/../../../src links/alias/../../../moved; cat moved/data > tmp/out",
		comparisonInputs{"links/alias": "->../versions/v1/deep", "versions/v1/deep/marker": "x", "src/data": "a"},
		edit{"src/data", "b", "miss"})
	run("rename-chain", "mv src middle; mv middle moved; cat moved/sub/data > tmp/out; if test -f moved/optional; then cat moved/optional >> tmp/out; fi",
		comparisonInputs{"src/sub/data": "a"},
		edit{"src/sub/data", "b", "miss"},
		edit{"src/optional", "more", "miss"},
		edit{"src/ignored", "extra", "hit"})
	run("rename-listing", "mv src moved; LC_ALL=C ls -1 moved > tmp/out",
		comparisonInputs{"src/data": "a"},
		edit{"src/data", "b", "hit"},
		edit{"src/new", "x", "miss"})
	run("rename", "if mv -nT src dest 2>/dev/null; then test ! -e src && echo moved || echo skipped; else echo error; fi > tmp/out",
		comparisonInputs{"src": "data"},
		edit{"dest", "data", "miss"})
	run("chmod", "if chmod 600 opt 2>/dev/null; then echo set; else echo absent; fi > tmp/out",
		comparisonInputs{},
		edit{"opt", "data", "miss"})
	run("touch", "if touch -c stamp 2>/dev/null; then echo ok; else echo failed; fi > tmp/out",
		comparisonInputs{},
		edit{"stamp", "x", "extra"})
	run("owner", "stat -c %s data > tmp/out",
		comparisonInputs{"data": "short"},
		edit{"data", "longer", "miss"})
	run("listing-glob", "printf '%s\\n' group/*.json > tmp/out",
		comparisonInputs{"group/a.json": "hello"},
		edit{"group/b.json", "new", "miss"})
	run("stat-branch", "if test -f enabled; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{},
		edit{"enabled", "true", "miss"})
	run("exclusive", "if (set -C; echo x > held) 2>/dev/null; then echo yes; else echo no; fi > tmp/out",
		comparisonInputs{"held": "x"},
		edit{"held", "DELETE", "miss"})
	run("script", `./program 2>/dev/null || echo "$?" > tmp/out`,
		comparisonInputs{},
		edit{"program", "not executable", "miss"})
	run("readlink", "readlink links/ptr > tmp/out",
		comparisonInputs{"links/ptr": "->../first", "first": "a", "second": "a"},
		edit{"links/ptr", "->../second", "miss"})
	// These commands branch on path resolution alone, without reading
	// the file that caused the lookup to fail.
	const cd = "if env -C config /bin/true 2>/dev/null; then echo present; else echo absent; fi > tmp/out"
	run("chdir-missing", cd, comparisonInputs{}, edit{"config/child", "x", "miss"})
	run("chdir-present", cd, comparisonInputs{"config/child": "x"},
		edit{"config/child", "new contents", "hit"}, edit{"config/child", "DELETE", "miss"})
	run("not-directory", "cat links/config/value 2>/dev/null > tmp/out || echo default > tmp/out",
		comparisonInputs{"links/config": "->../blocked", "blocked": "file", "settings/value": "configured"},
		edit{"links/config", "->../settings", "miss"})
	run("not-link", "readlink links/ptr > tmp/out 2>/dev/null || echo regular > tmp/out",
		comparisonInputs{"links/ptr": "file", "data": "target"},
		edit{"links/ptr", "->../data", "miss"})
	t.Logf("predictions: %v", totals)
}

func TestFilesystemPredictionRequiresEvidence(t *testing.T) {
	base := comparisonInputs{"old": "contents", "links/alias": "->../absent"}
	for _, tc := range []struct {
		label     string
		paths     map[string][]string
		uncertain bool
	}{
		{"missing pair", map[string][]string{"missingMutation": {"absent", "other"}}, false},
		{"one present", map[string][]string{"missingMutation": {"old", "other"}}, true},
		{"different failure", map[string][]string{"uncertainMutation": {"absent", "other"}}, true},
		{"mapped scratch", map[string][]string{"mappedWritable": {"scratch"}}, false},
		{"mapped input", map[string][]string{"mappedWritable": {"old"}}, true},
		{"mapped alias", map[string][]string{"mappedWritable": {"links/alias"}}, true},
		{"renamed link", map[string][]string{"attemptedMutation": {"links/alias", "moved"}, "renamed": {"links/alias", "moved"}}, true},
		{"invalid", map[string][]string{"renamed": {"../escape", "dst"}}, true},
		{"nested", map[string][]string{"renamed": {"a", "dst", "b", "dst/sub"}}, true},
		{"incomplete", map[string][]string{"renamed": {"dst"}}, true},
		{"ambiguous", map[string][]string{"renamed": {"a", "dst", "b", "dst"}}, true},
		{"cycle", map[string][]string{"renamed": {"a", "b", "b", "a"}}, true},
		{"probe before replacement", map[string][]string{"notDirectory": {"old"}, "renamed": {"new", "old"}}, false},
		{"rename", map[string][]string{"readOrderUnknown": {"old"}, "renamed": {"new", "old"}}, false},
		{"attempt alone", map[string][]string{"readOrderUnknown": {"old"}, "attemptedMutation": {"old"}}, true},
		{"overlap", map[string][]string{"readOrderUnknown": {"old"}, "renamed": {"new", "old"}, "written": {"old"}}, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			holds, uncertain := base.prediction(t, tc.paths)
			if uncertain != tc.uncertain {
				t.Fatalf("uncertain = %t, want %t", uncertain, tc.uncertain)
			}
			if !uncertain {
				for _, names := range tc.paths {
					for _, name := range names {
						next := maps.Clone(base)
						next[name] = "changed"
						if holds(next) {
							t.Fatalf("did not retain %q", name)
						}
					}
				}
			}
		})
	}
}

// Change the dependency itself, then edit the old and new dependencies
// separately. Simulate an incomplete recorder by omitting both asset reads.
func TestCompilerReportsFollowChangedDependencies(t *testing.T) {
	ctx, grid, storage := embeddedExecutor(t)
	command := "g++ -MMD -MF tmp/dep -c main.cc -o tmp/out; cat tmp/dep"
	base := comparisonInputs{"main.cc": "#include \"a.h\"\nint value(){return N;}", "a.h": "#define N 1", "b.h": "#define N 2"}
	first := base.run(t, ctx, grid, command)
	for _, step := range []struct {
		name, value string
		changed     bool
	}{
		{"main.cc", "#include \"b.h\"\nint value(){return N;}", true},
		{"a.h", "#define N 3", false},
		{"b.h", "#define N 4", true},
	} {
		paths := recordedPaths(t, ctx, storage, first.Action.Hash, first.Action.Size)
		for kind, names := range paths {
			paths[kind] = slices.DeleteFunc(names, func(name string) bool { return name == "a.h" || name == "b.h" })
		}
		next := maps.Clone(base)
		next[step.name] = step.value
		alone, _ := base.prediction(t, paths)
		if step.name == "b.h" && !alone(next) {
			t.Fatal("control retained the missing read")
		}
		deps := compilerInputs(t, first)
		paths["toolInputs"] = deps
		holds, uncertain := base.prediction(t, paths)
		predicted := !holds(next)
		actual := next.run(t, ctx, grid, command)
		changed := first.Outputs["tmp/out"].Digest != actual.Outputs["tmp/out"].Digest
		if uncertain || predicted != step.changed || changed != step.changed {
			t.Fatalf("%s: inputs=%v uncertain=%t predicted change=%t actual=%t", step.name, deps, uncertain, predicted, changed)
		}
		base, first = next, actual
	}
}
