package exec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// told is files as a run found them, by the path of each, every one
// holding one content.
type told struct{ hash string }

func (f told) File(string) (string, int64, bool, error) { return f.hash, 42, false, nil }
func (told) Content(string) ([]byte, error)             { return nil, nil }

// preparedOnce is an executor that knows every action by one key and
// answers each as having passed.
type preparedOnce struct{ made int }

func (p *preparedOnce) Prepare(_ context.Context, action Action) (Prepared, error) {
	p.made++
	return Prepared{Key: "one", Execute: func(ctx context.Context) (Result, error) { return p.Execute(ctx, action) }}, nil
}

func (*preparedOnce) Execute(context.Context, Action) (Result, error) {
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
// build/engine: see the commit. The time allowed is ten times that, the
// allocations what they are.
func TestBudgetOfAnsweringAnActionByItsDefinition(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: time.Second, Allocs: 1000}, BenchmarkAnsweringAnActionByItsDefinition)
}
