package exec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// told is files as a run found them, by the path of each, every one
// holding one content.
type told struct{ hash string }

func (f told) File(string) (string, int64, bool, error) { return f.hash, 42, false, nil }
func (told) Content(string) ([]byte, error)             { return nil, nil }

// FileIn is File, as a run's source says it (FilesIn).
func (f told) FileIn(string, string) (string, int64, bool, error) { return f.hash, 42, false, nil }

// preparedOnce is an executor that knows every action by one key and
// answers each as having passed.
type preparedOnce struct{ made, ran int }

func (p *preparedOnce) Prepare(_ context.Context, action Action) (Prepared, error) {
	p.made++
	return Prepared{Key: "one", Execute: func(ctx context.Context) (Result, error) { return p.Execute(ctx, action) }}, nil
}

func (p *preparedOnce) Execute(context.Context, Action) (Result, error) {
	p.ran++
	return Result{Outputs: map[string]Held{"out": {}}}, nil
}

// BenchmarkAnsweringAnActionByItsDefinition is what answering an action
// the daemon remembers costs, by its definition: an action of two
// thousand files it reads, twenty tools it holds, a copy, a file written
// for it, its command, its environment and its platform.
func BenchmarkAnsweringAnActionByItsDefinition(b *testing.B) {
	sum := sha256.Sum256([]byte("a file"))
	action := Action{
		Root:             "/workspace/repository",
		Files:            told{hash: hex.EncodeToString(sum[:])},
		WorkingDirectory: "services/web",
		Arguments:        []string{"go", "test", "-race", "./..."},
		Environment:      map[string]string{"GOFLAGS": "-mod=mod", "HOME": ".frontseat/home", "PATH": "/usr/bin:/bin"},
		Outputs:          []string{"bazel-out/web.tar", "bazel-out/report"},
		Platform:         map[string]string{"OSFamily": "linux", "container-image": "docker://frontseat-box"},
		Written:          map[string]Written{".frontseat/mise.toml": {Content: []byte("[tools]\ngo = \"1.27\"\n")}},
		Copies:           map[string]Copy{"services/web/assets": {From: "/workspace/assets", Files: []string{"logo.svg", "styles.css"}}},
		Held:             map[string]Held{},
	}
	for i := range 2000 {
		action.Inputs = append(action.Inputs, fmt.Sprintf("services/web/src/package%d/file%d.go", i/20, i))
	}
	for i := range 20 {
		action.Held[fmt.Sprintf(".frontseat/mise/installs/tool%d", i)] = Held{Digest: Digest{Hash: action.Files.(told).hash, Size: 1}, Directory: true}
	}
	grid := &preparedOnce{}
	kept := &Remembering{Executor: grid}
	if _, err := kept.Execute(context.Background(), action); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := kept.Execute(context.Background(), action); err != nil {
			b.Fatal(err)
		}
	}
	if grid.made != 1 {
		b.Fatalf("the action was made ready %d times; want once", grid.made)
	}
}

// Measured 2026-12-11 on an Apple M4 Max, three runs of `go test -run XX
// -bench AnsweringAnActionByItsDefinition -benchmem -count=3 ./exec/` in
// build/engine, the machine busy beside it: 377 to 380 µs and no
// allocation. The time allowed is ten times that, the allocations what
// they are.
func TestBudgetOfAnsweringAnActionByItsDefinition(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 3800 * time.Microsecond, Allocs: 0}, BenchmarkAnsweringAnActionByItsDefinition)
}

// madeAnew is a grid that is made anew between two runs and is slow to
// say so: the second asking whether it is the one it was waits until it
// is let go (said), then says it is not; every asking after says it is,
// a grid made anew holding the mark it was given.
type madeAnew struct {
	preparedOnce
	asked  atomic.Int64
	asking chan struct{}
	said   chan struct{}
}

func (m *madeAnew) Vouch(context.Context) (bool, error) {
	switch m.asked.Add(1) {
	case 1:
		return false, nil
	case 2:
		close(m.asking)
		<-m.said
		return false, nil
	}
	return true, nil
}

// A run that begins while another run is still finding the grid made
// anew is not answered from what was learnt of the grid before, though
// the grid vouches for itself to it: the grid is asked one at a time,
// and what it says is acted on before it is asked again. The control is
// the first run on the grid, which is answered as soon as it is asked.
func TestARunIsNotAnsweredFromWhatAnotherIsFindingGone(t *testing.T) {
	grid := &madeAnew{asking: make(chan struct{}), said: make(chan struct{})}
	kept := &Remembering{Executor: grid}
	action := Action{Files: told{hash: "a"}, Inputs: []string{"a.txt"}, Root: "/workspace", Arguments: []string{"tool"}}
	kept.Begin(t.Context())
	if _, err := kept.Execute(t.Context(), action); err != nil {
		t.Fatal(err)
	}
	if again, err := kept.Execute(t.Context(), action); err != nil || !again.Cached {
		t.Fatalf("the control was not answered from what was kept: cached %v, err %v", again.Cached, err)
	}

	kept.Begin(t.Context())
	<-grid.asking
	kept.Begin(t.Context())
	answered := make(chan Result, 1)
	go func() {
		done, err := kept.Execute(context.Background(), action)
		if err != nil {
			t.Error(err)
		}
		answered <- done
	}()
	select {
	case done := <-answered:
		t.Fatalf("the action was answered (cached %v) before the grid had said it was made anew", done.Cached)
	case <-time.After(100 * time.Millisecond):
	}
	close(grid.said)
	if done := <-answered; done.Cached || grid.made != 2 {
		t.Errorf("once the grid had said it was made anew, the action was answered cached %v, made ready %d times in all; want it asked again", done.Cached, grid.made)
	}
	kept.Settle()
}

// What is asked of an action that shapes its answer and is not sent,
// whether it is observed and how much of what it prints is brought, is
// asked again where it differs, though the grid is sent the same: an
// observed action's answer says what it touched, and one brought whole
// is not one of which some was not brought. The control: the same asked
// alike is answered from what was kept.
func TestWhatShapesAnAnswerAndIsNotSentIsAskedAgainWhereItDiffers(t *testing.T) {
	for name, change := range map[string]func(*Action){
		"the control, asked alike": func(*Action) {},
		"observed":                 func(a *Action) { a.Observed = true },
		"brought up to a limit":    func(a *Action) { a.StdoutAtMost = 5 },
	} {
		t.Run(name, func(t *testing.T) {
			grid := &preparedOnce{}
			kept := &Remembering{Executor: grid}
			action := Action{Files: told{hash: "a"}, Inputs: []string{"a.txt"}, Root: "/workspace", Arguments: []string{"tool"}}
			if _, err := kept.Execute(t.Context(), action); err != nil {
				t.Fatal(err)
			}
			change(&action)
			done, err := kept.Execute(t.Context(), action)
			if err != nil {
				t.Fatal(err)
			}
			alike := name == "the control, asked alike"
			if alike != done.Cached || alike != (grid.ran == 1) {
				t.Errorf("asked again, the action was answered cached %v, the grid asked %d times in all; want it answered from what was kept only where asked alike", done.Cached, grid.ran)
			}
		})
	}
}
