//go:build darwin && frontseat_observation

package reapi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
)

func TestComposeMacWorkerBudget(t *testing.T) {
	exerciseWorkerBudget(t, map[string]string{"OSFamily": "darwin", "ISA": "aarch64"})
}

func TestComposeMacWorkersAndCache(t *testing.T) {
	grid := reapitest.Dial(t)
	for _, slot := range []string{"plain", "egress", "observe"} {
		t.Run(slot, func(t *testing.T) {
			dir := root(t, map[string]string{"read": "one", "unused": "a"})
			a := shell(dir, `set -e
test -d "$HOME" && test -d "$TMPDIR" || exit 1
# Observe this test run’s nonce so only actions within the run match.
cat "$INPUT" >/dev/null
uname -sm
pwd -P
cat read`)
			a.Told = composeSetup(t)
			a.Platform = map[string]string{"OSFamily": "darwin", "ISA": "aarch64"}
			switch slot {
			case "egress":
				a.Platform[execution.NetworkProperty] = execution.Egress
			case "observe":
				a.Platform = execution.Recorded(a.Platform, execution.WorkerRoot(a.Platform))
				a.Observed = true
			}
			for _, step := range []struct {
				file, content, want string
				cached              bool
			}{
				{"", "", "one", false},
				{"", "", "one", true},
				{"unused", "b", "one", a.Observed},
				{"read", "two", "two", false},
				{"read", "six", "six", false},
			} {
				if step.file != "" {
					if err := os.WriteFile(filepath.Join(dir, step.file), []byte(step.content), 0600); err != nil {
						t.Fatal(err)
					}
				}
				got, err := grid.Execute(t.Context(), a)
				if err != nil {
					t.Fatal(err)
				}
				lines := strings.Split(string(got.Stdout), "\n")
				if got.ExitCode != 0 || len(lines) != 3 || lines[0] != "Darwin arm64" || lines[2] != step.want || got.Cached != step.cached {
					t.Fatalf("after %+v: stdout %q, stderr %q, cached %t", step, got.Stdout, got.Stderr, got.Cached)
				}
				if a.Observed && lines[1] != execution.WorkerRoot(a.Platform) {
					t.Fatalf("recorded action ran at %q", lines[1])
				}
			}
		})
	}
}
