package reapi_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
)

// The local Compose grid serves Linux ARM64 with both network policies.
// A general REAPI service can support a different set of platforms.
func TestComposeLinuxWorkersAndCache(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("set FRONTSEAT_TEST_COMPOSE=1 for the Compose grid")
	}
	grid := reapitest.Dial(t)
	dir := root(t, map[string]string{})
	t.Run("fixed root", func(t *testing.T) {
		action := shell(dir, "true")
		setup, err := confine.Encode(confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp", Root: execution.HeldRoot})
		if err != nil {
			t.Fatal(err)
		}
		action.Told = setup
		_, err = grid.Execute(t.Context(), action)
		if err == nil || !strings.Contains(err.Error(), "fixed root") {
			t.Fatalf("unsupported fixed root: %v", err)
		}
	})
	setup := composeSetup(t)
	for _, mode := range []string{"offline", "egress"} {
		t.Run(mode, func(t *testing.T) {
			action := shell(dir, `set -e
test -f "$INPUT"
test -d "$HOME"
test -d "$TMPDIR"
mise --version >&2
# Required by the Node toolchain on the grid.
/sbin/ldconfig -p | grep -F libatomic.so.1 >&2
# Python comes from mise. The runner supplies make and the C++ compiler.
if command -v python3 || command -v python; then echo "unexpected system Python" >&2; exit 1; fi
printf 'check:\n\t@echo "int main() {}" | g++ -x c++ - -o "$$TMPDIR/check-cxx"\n' | make -f - >&2
"$TMPDIR/check-cxx"
# Link as Rust does and load the ICU runtime required by .NET.
icu=$(/sbin/ldconfig -p | awk '/libicui18n[.]so[.][0-9]/ {print $NF; exit}')
test -n "$icu" || { echo "missing ICU runtime" >&2; exit 1; }
printf '%s\n' 'int main(void) { return 0; }' | cc -x c - -x none -Wl,--no-as-needed "$icu" -o "$TMPDIR/check-link"
"$TMPDIR/check-link"
mode=offline
if awk '$2 == "00000000" {found=1} END {exit !found}' /proc/net/route; then mode=egress; fi
echo "$(uname -s) $(uname -m) $mode"`)
			action.Told = setup
			action.Arguments[0] = "sh"
			action.Platform = testgrid.Platform()
			if mode == "egress" {
				action.Platform["network"] = mode
			}
			for _, cached := range []bool{false, true} {
				result, err := grid.Execute(t.Context(), action)
				if err != nil {
					t.Fatal(err)
				}
				want := "Linux aarch64 " + mode
				if result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != want || result.Cached != cached {
					t.Fatalf("want %q cached=%t, got %q cached=%t exit=%d stderr=%s", want, cached, result.Stdout, result.Cached, result.ExitCode, result.Stderr)
				}
			}
		})
	}
}

func composeSetup(t testing.TB) []byte {
	t.Helper()
	setup, err := confine.Encode(confine.Action{
		Home: ".frontseat/home", Temporary: ".frontseat/tmp",
		Environment: []confine.Variable{
			{Name: "PATH", Parts: []string{"/usr/local/bin:/usr/bin:/bin"}},
			{Name: "INPUT", Parts: []string{"", "/nonce"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return setup
}

// BenchmarkComposeInputReuse changes only the command to force the worker
// to stage the same inputs again. A repeated command checks the separate
// action cache. Run on the Compose grid while otherwise idle.
func BenchmarkComposeInputReuse(b *testing.B) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		b.Skip("requires the Compose grid")
	}
	// Exercise a small working set and one above the original 10,000-file limit.
	for _, mode := range []string{"offline", "egress"} {
		for _, count := range []int{1000, 12000} {
			b.Run(fmt.Sprintf("%s/%d-files", mode, count), func(b *testing.B) {
				benchmarkInputReuse(b, mode, count)
			})
		}
	}
}

func benchmarkInputReuse(b *testing.B, mode string, count int) {
	grid := reapitest.Dial(b)
	nonce := time.Now().UnixNano()
	files := make(map[string]string, count)
	for i := range count {
		files[fmt.Sprintf("inputs/%05d", i)] = fmt.Sprintf("%d-%d", nonce, i)
	}
	dir := rootB(b, files)
	setup := composeSetup(b)
	stage := func(id int, cached bool) []string {
		// The glob expands in the same order on both runs. Include the
		// device so a match requires both halves of the file identity.
		action := shell(dir, fmt.Sprintf("echo %d >&2; stat -c '%%d:%%i:%%h' inputs/*", id))
		action.Arguments[0] = "sh"
		action.Told = setup
		if mode == "egress" {
			action.Platform["network"] = mode
		}
		result, err := grid.Execute(b.Context(), action)
		if err != nil {
			b.Fatal(err)
		}
		ids := strings.Fields(string(result.Stdout))
		if result.ExitCode != 0 || result.Cached != cached || len(ids) != count {
			b.Fatalf("stage %d: cached=%t, exit=%d, files=%d, stderr=%s", id, result.Cached, result.ExitCode, len(ids), result.Stderr)
		}
		// A file linked only in the action directory can be deleted and
		// its inode recycled. Count matches only for retained hardlinks.
		for i, info := range ids {
			split := strings.LastIndexByte(info, ':')
			if split < 0 {
				b.Fatalf("invalid stat output %q", info)
			}
			if info[split+1:] == "1" {
				ids[i] = ""
			} else {
				ids[i] = info[:split]
			}
		}
		return ids
	}
	previous := stage(0, false)
	var runs, same int
	for b.Loop() {
		runs++
		current := stage(runs, false)
		for i, id := range current {
			if id != "" && previous[i] == id {
				same++
			}
		}
		previous = current
	}
	stage(runs, true)
	b.ReportMetric(float64(same)/float64(runs), "matching-hardlinks/op")
}

func TestComposeActionIDReachesWorker(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("set FRONTSEAT_TEST_COMPOSE=1 for the Compose grid")
	}
	grid := reapitest.Dial(t)
	action := shell(root(t, map[string]string{}), `printf %s "$1"`)
	action.Told = composeSetup(t)
	action.Platform = testgrid.Platform()
	action.Arguments = append(action.Arguments, "link", "{frontseat.action_id}")
	action.ActionIDArguments = []int{len(action.Arguments) - 1}
	run := func(cached bool) string {
		t.Helper()
		result, err := grid.Execute(t.Context(), action)
		if err != nil {
			t.Fatal(err)
		}
		if result.ExitCode != 0 || len(result.Stdout) != 64 || result.Cached != cached {
			t.Fatalf("ID %q cached=%v exit=%d stderr=%s", result.Stdout, result.Cached, result.ExitCode, result.Stderr)
		}
		return string(result.Stdout)
	}
	first := run(false)
	if run(true) != first {
		t.Fatal("cache hit changed ID")
	}
	action.Environment = map[string]string{"MODE": "debug"}
	if run(false) == first {
		t.Fatal("changed command retained ID")
	}
}

func TestComposeRecordingSlots(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("Compose recording slots")
	}
	dir := root(t, map[string]string{"src/file": "one", "extra": "unused", "edit": "start"})
	t.Run("exact setup on recording platform", func(t *testing.T) {
		a := shell(dir, `test -d "$HOME" && test -d "$TMPDIR" && test "$TMPDIR" = "$PWD/.frontseat/tmp"`)
		a.Platform = execution.Recorded(a.Platform, execution.HeldRoot)
		var err error
		a.Told, err = confine.Encode(confine.Action{Root: execution.HeldRoot, Home: ".frontseat/home", Temporary: ".frontseat/tmp", SayRoot: true})
		if err != nil {
			t.Fatal(err)
		}
		succeedsSaying(t, reapitest.Dial(t), a, execution.HeldRoot+"\n")
	})
	for _, writable := range []bool{false, true} {
		t.Run(fmt.Sprintf("writable=%t", writable), func(t *testing.T) {
			script := `test "$PWD" = /slot/build/action/root && test "$HOME" = "$PWD/.frontseat/home" || exit 71
test "$TMPDIR" = "` + confine.RootTemporary + `" && test "$(stat -c %a "$TMPDIR")" = 700 || exit 72
test ! -e "$TMPDIR/previous" || exit 73
umask 077
echo private > "$TMPDIR/previous"
test "$(stat -c %a "$TMPDIR/previous")" = 600 || exit 74
`
			if writable {
				script += "mv src dst && printf X >> edit"
			} else {
				script += "cat src/file | tee product"
			}
			a := shell(dir, script)
			a.Arguments = append(a.Arguments, t.TempDir())
			a.Platform = execution.Recorded(a.Platform, execution.HeldRoot)
			a.Observed = true
			a.Changes = writable
			if writable {
				a.Platform = execution.Changing(a.Platform)
			} else {
				a.Outputs = []string{"product"}
			}
			var err error
			a.Told, err = confine.Encode(confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp", Root: execution.HeldRoot})
			if err != nil {
				t.Fatal(err)
			}
			for i, value := range []string{"one", "one", "one", "two"} {
				if err := os.WriteFile(dir+"/src/file", []byte(value), 0644); err != nil {
					t.Fatal(err)
				}
				if i == 2 {
					if err := os.WriteFile(dir+"/extra", []byte(t.Name()), 0644); err != nil {
						t.Fatal(err)
					}
				}
				g := reapitest.Dial(t)
				r, err := g.Execute(t.Context(), a)
				if err != nil || r.ExitCode != 0 || r.Cached != (i == 1 || i == 2 && !writable) || r.Observation == nil {
					t.Fatalf("run %d: %+v %v stderr %s", i, r, err, r.Stderr)
				}
				if writable {
					want := map[string]string{"dst/file": value, "edit": "startX"}
					removed := false
					for _, change := range r.Changes {
						if data, ok := want[change.Path]; ok && change.File.Digest.Hash == fmt.Sprintf("%x", sha256.Sum256([]byte(data))) {
							delete(want, change.Path)
						}
						if change.Path == "src" && change.Effect == execution.PathRemoved {
							removed = true
						}
					}
					if len(want) > 0 || !removed {
						t.Fatalf("missing changes: %v", r.Changes)
					}
				} else if string(r.Stdout) != value {
					t.Fatalf("got %q want %q", r.Stdout, value)
				}
			}
		})
	}
}

func TestComposeRecordedOutputChanges(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("Compose recording slots")
	}
	for _, tc := range []struct{ name, output, command string }{
		{"removed", "out", "mkdir -p out; echo created > out/new"},
		{"added", "d/out", "if test -f d/in; then cat d/in; else echo absent; fi > d/out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := shell(t.TempDir(), tc.command)
			a.Outputs = []string{tc.output}
			a.Inputs = nil
			a.Arguments = append(a.Arguments, t.TempDir())
			a.Observed = true
			a.Platform = execution.Recorded(a.Platform, execution.HeldRoot)
			a.Written = map[string]execution.Written{"unused": {}}
			if tc.name == "removed" {
				a.Written["out/old"] = execution.Written{}
				a.Written["out/keep"] = execution.Written{}
			}
			first, err := reapitest.Dial(t).Execute(t.Context(), a)
			if err != nil || first.ExitCode != 0 || !first.Outputs[tc.output].Digest.Valid() {
				t.Fatal(first, err)
			}
			if tc.name == "removed" {
				delete(a.Written, "out/old")
			} else {
				a.Written["d/in"] = execution.Written{Content: []byte("new")}
			}
			next, err := reapitest.Dial(t).Execute(t.Context(), a)
			if err != nil || next.Cached || next.ExitCode != 0 || !next.Outputs[tc.output].Digest.Valid() || next.Outputs[tc.output].Digest == first.Outputs[tc.output].Digest {
				t.Fatalf("stale %s: %+v %v", tc.output, next, err)
			}
		})
	}
}

// The native worker and the recorder are different processes on one host.
// A light pair must overlap, while either dimension alone can fill the host.
func TestComposeWorkerBudget(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("Compose worker budget")
	}
	exerciseWorkerBudget(t, testgrid.Platform())
}

func exerciseWorkerBudget(t *testing.T, platform map[string]string) {
	t.Helper()
	grid := reapitest.Dial(t)
	for _, tc := range []struct {
		name        string
		cpu, memory int64
		overlap     bool
	}{
		{"light", 1, 1 << 20, true},
		{"cpu", 1 << 20, 1 << 20, false},
		{"memory", 1, 1 << 60, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type reply struct {
				r   execution.Result
				err error
			}
			results := make(chan reply, 2)
			for _, observed := range []bool{false, true} {
				a := shell(t.TempDir(), "getconf _NPROCESSORS_ONLN && sleep 1")
				a.Arguments = append(a.Arguments, t.TempDir())
				a.Platform = platform
				a.CPU, a.MemoryBytes = tc.cpu, tc.memory
				if observed {
					a.Platform = execution.Recorded(a.Platform, execution.HeldRoot)
					a.CPU, a.MemoryBytes = 1, 1<<20
				}
				a.Observed = observed
				a.Fresh = true
				go func() { r, err := grid.Execute(t.Context(), a); results <- reply{r, err} }()
			}
			a, b := <-results, <-results
			for _, each := range []reply{a, b} {
				if each.err != nil || each.r.ExitCode != 0 || each.r.Cached || each.r.Started.IsZero() || each.r.Worked <= 0 {
					t.Fatalf("%+v %v", each.r, each.err)
				}
			}
			if b.r.Started.Before(a.r.Started) {
				a, b = b, a
			}
			overlap := a.r.Started.Add(a.r.Worked).Sub(b.r.Started)
			t.Logf("overlap %s", overlap)
			// The grid reserves one CPU for the host when possible.
			cpus := strings.TrimSpace(string(a.r.Stdout))
			wantOverlap := tc.overlap && cpus != "1" && cpus != "2"
			if (overlap > 0) != wantOverlap {
				t.Errorf("with %s CPUs expected overlap=%t", cpus, wantOverlap)
			}
		})
	}
}

// A fresh client on each request forces reuse through the worker's index.
// The two inputs start with identical bytes so sharing an inode would
// let opening one accidentally upgrade or hide the other's lookup.
func TestComposeMetadataReuse(t *testing.T) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("requires the Linux FUSE recording worker")
	}
	for _, tc := range []struct {
		name, command string
		output        bool
	}{
		{"lookup", "test -f dir/input && cat other", false},
		{"read", "cat dir/input", false},
		{"link", "ln dir/input out", true},
		{"move", "mv dir out", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := shell(t.TempDir(), tc.command)
			a.Arguments = append(a.Arguments, t.TempDir())
			a.Platform = execution.Recorded(a.Platform, execution.HeldRoot)
			a.Observed = true
			a.Inputs = nil
			a.Written = map[string]execution.Written{"other": {Content: []byte("one")}}
			if tc.output {
				a.Outputs = []string{"out"}
			}
			for i, value := range []string{"one", "two", "longer"} {
				a.Written["dir/input"] = execution.Written{Content: []byte(value)}
				grid := reapitest.Dial(t)
				r, err := grid.Execute(t.Context(), a)
				if err != nil || r.ExitCode != 0 || r.Observation == nil {
					t.Fatalf("%s: %v exit=%d stderr=%s", value, err, r.ExitCode, r.Stderr)
				}
				if want := tc.name == "lookup" && i == 1; r.Cached != want {
					t.Fatalf("%s: cached=%t, want %t", value, r.Cached, want)
				}
				switch tc.name {
				case "lookup":
					_, lookup := r.Observation.Metadata["dir/input"]
					_, read := r.Observation.Files["other"]
					if !lookup || !read || string(r.Stdout) != "one" {
						t.Fatalf("incorrect lookup or read: %+v, stdout %q", r.Observation, r.Stdout)
					}
				case "read":
					if string(r.Stdout) != value {
						t.Fatalf("read %q, want %q", r.Stdout, value)
					}
				case "link":
					if out := r.Outputs["out"]; out.Directory || out.Digest.Hash != hashOf(value) {
						t.Fatalf("linked output does not contain %q", value)
					}
				case "move":
					files, err := grid.List(t.Context(), r.Outputs["out"])
					if err != nil || !r.Observation.ExactOnly || files["input"].Digest.Hash != hashOf(value) {
						t.Fatalf("moved output for %q: files=%v exactOnly=%t err=%v", value, files, r.Observation.ExactOnly, err)
					}
				}
			}
		})
	}
}
