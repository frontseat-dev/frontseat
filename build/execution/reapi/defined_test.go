package reapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

// readying is the grid, counting the actions it makes ready.
type readying struct {
	*reapi.Grid
	made atomic.Int64
}

func (r *readying) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	r.made.Add(1)
	return r.Grid.Prepare(ctx, action)
}

// onDisk is files as they are on the disk each time they are asked about.
type onDisk struct{}

func (onDisk) File(at string) (string, int64, bool, error) {
	content, err := os.ReadFile(at)
	if err != nil {
		return "", 0, false, err
	}
	info, err := os.Stat(at)
	if err != nil {
		return "", 0, false, err
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]), int64(len(content)), info.Mode()&0o100 != 0, nil
}

func (onDisk) Content(at string) ([]byte, error) { return os.ReadFile(at) }

// everything is an action made of one of each thing an action is sent
// as, in a directory of its own: files it reads, a directory it is given
// empty, a file written for it, a tool the grid holds, files copied from
// elsewhere and a root prepared beneath its own.
func everything(t *testing.T) (execution.Action, string) {
	t.Helper()
	dir := t.TempDir()
	testfiles.Tree(t, dir, map[string]string{
		"own/a.txt":     "a\n",
		"own/b.txt":     "b\n",
		"other/c.txt":   "c\n",
		"other/e.txt":   "c\n",
		"beneath/d.txt": "d\n",
	})
	tool := sha256.Sum256([]byte("a tool"))
	return execution.Action{
		Label:            "//test:everything",
		Root:             filepath.Join(dir, "own"),
		Inputs:           []string{"a.txt"},
		Files:            onDisk{},
		Directories:      []string{"empty"},
		Written:          map[string]execution.Written{"written.txt": {Content: []byte("written\n")}},
		Held:             map[string]execution.Held{"tools/go": {Digest: execution.Digest{Hash: hex.EncodeToString(tool[:]), Size: 6}, Directory: true}},
		Copies:           map[string]execution.Copy{"copied": {From: filepath.Join(dir, "other"), Files: []string{"c.txt"}}},
		Prepared:         map[string]execution.Action{"prepared": {Label: "//test:beneath", Root: filepath.Join(dir, "beneath"), Inputs: []string{"d.txt"}, Files: onDisk{}}},
		WorkingDirectory: "work",
		Arguments:        []string{"tool", "build"},
		Environment:      map[string]string{"A": "1"},
		Outputs:          []string{"out"},
		Platform:         map[string]string{"OSFamily": "linux"},
	}, dir
}

// write writes a file of a test's directory.
func write(t *testing.T, at, content string) {
	t.Helper()
	if err := os.WriteFile(at, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An action the daemon answered is answered again without being made
// ready, which builds its root, only where nothing it is sent as has
// changed: each thing it is sent as, changed alone, has it made ready
// again and sent as what it is now. The control: the action as it was is
// answered from what the daemon kept, and not made ready.
func TestAnActionIsMadeReadyAgainWhereAnythingItIsSentAsChanges(t *testing.T) {
	keeping := &reapitest.Keeping{}
	dial := served(t, keeping)
	for name, change := range map[string]func(a *execution.Action, dir string){
		"an argument":        func(a *execution.Action, _ string) { a.Arguments = append(slices.Clone(a.Arguments), "-v") },
		"a variable's value": func(a *execution.Action, _ string) { a.Environment = map[string]string{"A": "2"} },
		"a variable more":    func(a *execution.Action, _ string) { a.Environment = map[string]string{"A": "1", "B": "1"} },
		"where it runs":      func(a *execution.Action, _ string) { a.WorkingDirectory = "elsewhere" },
		"what it leaves":     func(a *execution.Action, _ string) { a.Outputs = []string{"out", "more"} },
		"what it needs of a worker": func(a *execution.Action, _ string) {
			a.Platform = map[string]string{"OSFamily": "linux", "network": "egress"}
		},
		"what a file it reads holds":      func(_ *execution.Action, dir string) { write(t, filepath.Join(dir, "own/a.txt"), "A\n") },
		"whether a file it reads may run": func(_ *execution.Action, dir string) { chmod(t, filepath.Join(dir, "own/a.txt")) },
		"a file more":                     func(a *execution.Action, _ string) { a.Inputs = []string{"a.txt", "b.txt"} },
		"a file of the same content at another path": func(a *execution.Action, dir string) {
			write(t, filepath.Join(dir, "own/b.txt"), "a\n")
			a.Inputs = []string{"b.txt"}
		},
		"a directory given empty": func(a *execution.Action, _ string) { a.Directories = []string{"empty", "more"} },
		"what is written for it": func(a *execution.Action, _ string) {
			a.Written = map[string]execution.Written{"written.txt": {Content: []byte("WRITTEN\n")}}
		},
		"whether what is written runs": func(a *execution.Action, _ string) {
			a.Written = map[string]execution.Written{"written.txt": {Content: []byte("written\n"), Executable: true}}
		},
		"a tool": func(a *execution.Action, _ string) {
			a.Held = held(a.Held, "tools/go", func(h *execution.Held) { h.Digest.Hash = h.Digest.Hash[1:] + "0" })
		},
		"a tool held as a file": func(a *execution.Action, _ string) {
			a.Held = held(a.Held, "tools/go", func(h *execution.Held) { h.Directory = false })
		},
		"where a tool is": func(a *execution.Action, _ string) {
			a.Held = map[string]execution.Held{"tools/go2": a.Held["tools/go"]}
		},
		"what a file it is handed holds": func(_ *execution.Action, dir string) {
			write(t, filepath.Join(dir, "other/c.txt"), "C\n")
		},
		"another file of the same content handed": func(a *execution.Action, _ string) {
			a.Copies = map[string]execution.Copy{"copied": {From: a.Copies["copied"].From, Files: []string{"e.txt"}}}
		},
		"a tool of another size": func(a *execution.Action, _ string) {
			a.Held = held(a.Held, "tools/go", func(h *execution.Held) { h.Digest.Size++ })
		},
		"where what it is handed sits": func(a *execution.Action, _ string) {
			a.Copies = map[string]execution.Copy{"handed": a.Copies["copied"]}
		},
		"what a file of a root prepared beneath it holds": func(_ *execution.Action, dir string) {
			write(t, filepath.Join(dir, "beneath/d.txt"), "D\n")
		},
		"where a root prepared beneath it sits": func(a *execution.Action, _ string) {
			a.Prepared = map[string]execution.Action{"beneath": a.Prepared["prepared"]}
		},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &readying{Grid: dial("")}
			kept := &cache.Remembering{Executor: grid}
			action, dir := everything(t)
			first, err := kept.Execute(t.Context(), action)
			if err != nil {
				t.Fatal(err)
			}
			// The control: nothing changed, nothing is made ready.
			again, err := kept.Execute(t.Context(), action)
			if err != nil {
				t.Fatal(err)
			}
			if made := grid.made.Load(); made != 1 || !again.Cached || again.Action != first.Action {
				t.Fatalf("the same action was made ready %d times in all, answered cached %v as %v; want once, then answered from what was kept as %v", made, again.Cached, again.Action, first.Action)
			}

			change(&action, dir)
			want := reapitest.Key(t, action)
			if want == known(first.Action) {
				t.Fatalf("the change leaves the action the grid is sent as it was: the test proves nothing")
			}
			changed, err := kept.Execute(t.Context(), action)
			if err != nil {
				t.Fatal(err)
			}
			if made := grid.made.Load(); made != 2 || changed.Cached || known(changed.Action) != want {
				t.Errorf("once changed, the action was made ready %d times in all and answered cached %v as %s; want it made ready again and sent as %s", made, changed.Cached, known(changed.Action), want)
			}
		})
	}
}

// known is a digest as a key.
func known(d execution.Digest) string { return fmt.Sprintf("%s-%d", d.Hash, d.Size) }

// held is what is held, one of it changed.
func held(all map[string]execution.Held, at string, change func(*execution.Held)) map[string]execution.Held {
	out := maps.Clone(all)
	each := out[at]
	change(&each)
	out[at] = each
	return out
}

func chmod(t *testing.T, at string) {
	t.Helper()
	if err := os.Chmod(at, 0o755); err != nil {
		t.Fatal(err)
	}
}

// A grid made anew, or emptied, holds none of what the daemon learnt of
// the grid before: no action it kept is answered from what was learnt,
// and nothing kept beside the actions, such as where a tool is, is
// recalled; each is asked of the grid again. The control: the same grid,
// holding what it held, is asked nothing again.
func TestAGridMadeAnewIsNotAnsweredFromWhatWasLearntOfTheOldOne(t *testing.T) {
	for name, anew := range map[string]bool{"the control, the same grid": false, "a grid made anew": true} {
		t.Run(name, func(t *testing.T) {
			keeping := &reapitest.Keeping{}
			grid := &readying{Grid: served(t, keeping)("")}
			kept := &cache.Remembering{Executor: grid}
			action, _ := everything(t)
			build := func() execution.Result {
				t.Helper()
				kept.Begin(t.Context())
				done, err := kept.Execute(t.Context(), action)
				if err != nil {
					t.Fatal(err)
				}
				return done
			}
			build()
			kept.Keep(t.Context(), "where the tool is", "tools/go", kept.Since())
			if again := build(); !again.Cached {
				t.Fatal("a second build on the same grid was not answered from what was kept")
			}
			_, sent, _ := keeping.Asked()

			if anew {
				keeping.Empty()
			}
			done := build()
			_, sentAfter, _ := keeping.Asked()
			_, recalled := kept.Recall(t.Context(), "where the tool is")
			if anew && (done.Cached || len(sentAfter) != len(sent)+1 || recalled) {
				t.Errorf("after the grid was made anew the action was answered cached %v, with %d actions sent before and %d after, and the tool recalled %v; want it sent again and nothing recalled", done.Cached, len(sent), len(sentAfter), recalled)
			}
			if !anew && (!done.Cached || len(sentAfter) != len(sent) || !recalled) {
				t.Errorf("the same grid was sent the action again (%d before, %d after; cached %v) or the tool was not recalled (%v); want it answered from what was kept", len(sent), len(sentAfter), done.Cached, recalled)
			}
			kept.Settle()
		})
	}
}
