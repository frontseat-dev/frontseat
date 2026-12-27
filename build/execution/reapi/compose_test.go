package reapi_test

import (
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
// action cache. Run on the single-worker Compose grid while otherwise idle.
func BenchmarkComposeInputReuse(b *testing.B) {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		b.Skip("requires the Compose grid")
	}
	// Exercise a small working set and one above the original 10,000-file limit.
	for _, count := range []int{1000, 12000} {
		b.Run(fmt.Sprintf("%d-files", count), func(b *testing.B) {
			benchmarkInputReuse(b, count)
		})
	}
}

func benchmarkInputReuse(b *testing.B, count int) {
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
