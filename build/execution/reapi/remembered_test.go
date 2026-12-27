package reapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
)

// rewriting is a run's files, one of which the run writes as soon as it
// has said what the file held, once: a fix's change landing while
// another action that reads the file is being described.
type rewriting struct {
	*source.Snapshot
	at      string
	rewrite func()
	once    sync.Once
}

// FileIn is File of the two joined, so that every file asked about is
// asked as File.
func (r *rewriting) FileIn(directory, name string) (string, int64, bool, error) {
	return r.File(filepath.Join(directory, name))
}

// Known knows nothing, so that every file is asked about, as File.
func (*rewriting) Known(string, string) (string, int64, bool, bool) { return "", 0, false, false }

func (r *rewriting) File(at string) (string, int64, bool, error) {
	hash, size, executable, err := r.Snapshot.File(at)
	if at == r.at {
		r.once.Do(r.rewrite)
	}
	return hash, size, executable, err
}

// What the daemon remembers of an action is kept under what the grid
// was sent: an action one of whose files the run wrote as it was being
// described (a fix's change, Snapshot.Apply) is not remembered as the
// action it was before the write, to be answered so to a build after it
// whose file holds that again. The control is the same action with
// nothing written, which is remembered and not asked of the grid again.
func TestWhatIsRememberedOfAnActionIsKeptUnderWhatTheGridWasSent(t *testing.T) {
	for name, written := range map[string]bool{"the control, a file nothing writes": false, "a file the run writes as its action is described": true} {
		t.Run(name, func(t *testing.T) {
			const before, after = "package checked\n", "package checked // fixed\n"
			root := t.TempDir()
			file := filepath.Join(root, "checked.go")
			// read is a run that begins now, having read the file.
			read := func() *source.Snapshot {
				t.Helper()
				run, err := (&source.Keeper{}).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := run.Read(t.Context(), "", "checked.go"); err != nil {
					t.Fatal(err)
				}
				return run
			}
			if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
				t.Fatal(err)
			}
			action := execution.Action{Label: "//test:compile", Root: root, Inputs: []string{"checked.go"}, Arguments: []string{"tool"}}
			known := func(d execution.Digest) string { return fmt.Sprintf("%s-%d", d.Hash, d.Size) }

			grid := &reapitest.Keeping{}
			kept := &cache.Remembering{Executor: served(t, grid)("frontseat/b")}

			// The first build: a run that fixes.
			run := read()
			first := action
			first.Files = run
			key := reapitest.Key(t, first)
			if written {
				sum := sha256.Sum256([]byte(before))
				first.Files = &rewriting{Snapshot: run, at: file, rewrite: func() {
					if err := run.Apply("", source.Change{Path: "checked.go", Kind: source.Replace, From: hex.EncodeToString(sum[:]), Content: []byte(after)}); err != nil {
						t.Error(err)
					}
				}}
			}
			// An action whose file the run wrote under it is made ready
			// again and sent as what its file holds now.
			ran, err := kept.Execute(t.Context(), first)
			if err != nil {
				t.Fatal(err)
			}
			now := action
			now.Files = run
			if want := reapitest.Key(t, now); known(ran.Action) != want || written == (want == key) {
				t.Fatalf("the grid was sent %s; want %s, the action as its file holds now, which was %s before", known(ran.Action), want, key)
			}

			// The build after it: the file holds again what it held.
			if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
				t.Fatal(err)
			}
			second := action
			second.Files = read()
			if again := reapitest.Key(t, second); again != key {
				t.Fatalf("the action is known by %s once its file holds what it held; want %s", again, key)
			}
			_, sent, _ := grid.Asked()
			answer, err := kept.Execute(t.Context(), second)
			if err != nil {
				t.Fatal(err)
			}
			_, sentAfter, _ := grid.Asked()
			if known(answer.Action) != key {
				t.Errorf("the action %s was answered with the result of %s, which the daemon remembered as it", key, known(answer.Action))
			}
			if !written && (!answer.Cached || len(sentAfter) != len(sent)) {
				t.Errorf("the control was asked of the grid again (%d actions sent, then %d; cached %v); want it remembered", len(sent), len(sentAfter), answer.Cached)
			}
		})
	}
}
