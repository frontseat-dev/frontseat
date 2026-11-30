package reapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
)

// compiling is an observed action given two files, of which it reads
// one: read.txt.
func compiling(t *testing.T, files map[string]string) exec.Action {
	t.Helper()
	root := t.TempDir()
	var inputs []string
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, name)
	}
	return exec.Action{
		Label: "//app:compile", Root: root, Inputs: inputs, Arguments: []string{"/bin/compile"},
		Platform: map[string]string{exec.ObserveProperty: exec.ObserveVersion}, Observed: true,
	}
}

// hashOf is the hash of a file's content, as the grid names it.
func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// seeing has the grid keep, under an instance, a result of an action of
// the observed action's weak key, as an observing worker writes it, whose
// record is the lines given after its first; it returns the result's
// key. The index of the weak key lists the keys kept so far.
type seeing struct {
	grid  *reapitest.Keeping
	index map[string][]*repb.Digest
}

func (s *seeing) kept(t *testing.T, instance string, action exec.Action, result *repb.ActionResult, header string, lines ...string) {
	t.Helper()
	record := s.grid.Holds([]byte(strings.Join(append([]string{header}, lines...), "\n") + "\n"))
	named, err := proto.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		result = &repb.ActionResult{}
	}
	result.ExecutionMetadata = &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{{TypeUrl: reapi.RecordType, Value: named}}}
	key := s.grid.Holds(fmt.Appendf(nil, "an action of the weak key, %d", len(s.index[instance])))
	s.grid.Keep(instance, key.GetHash(), result)
	if s.index == nil {
		s.index = map[string][]*repb.Digest{}
	}
	s.index[instance] = append(s.index[instance], key)
	index := &repb.ActionResult{}
	for i, each := range s.index[instance] {
		index.OutputFiles = append(index.OutputFiles, &repb.OutputFile{Path: fmt.Sprint(i), Digest: each})
	}
	weak, err := exec.WeakDigest(action, instance, exec.ObserveVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.grid.Keep(instance, weak.Hash, index)
}

const told = `{"recorder":"v1","program":"bin/compile","directory":"."}`

// readOf is the line of a record that says the action read read.txt as
// it held content.
func readOf(content string) string {
	return fmt.Sprintf(`{"path":"read.txt","kind":"file","digest":"%s/%d"}`, hashOf(content), len(content))
}

// An observed action whose exact key the grid kept nothing of is found
// among what was seen of actions of its weak key: a file it did not
// read changed, and nothing is run. A file it read changed, and it is
// run; so is one whose record does not say its program, and one whose
// result names a file the grid does not hold. The control is the same
// action not observed, which is run.
func TestAnObservedActionIsFoundByWhatItWasSeenToRead(t *testing.T) {
	for name, c := range map[string]struct {
		read     string
		header   string
		result   *repb.ActionResult
		observed bool
		found    bool
	}{
		"a file it did not read changed":           {"read", told, nil, true, true},
		"a file it read changed":                   {"was", told, nil, true, false},
		"its record says no program":               {"read", `{"recorder":"v1","program":"","directory":"."}`, nil, true, false},
		"its record is of another recorder":        {"read", `{"recorder":"v2","program":"bin/compile","directory":"."}`, nil, true, false},
		"its result names a file the grid lacks":   {"read", told, &repb.ActionResult{OutputFiles: []*repb.OutputFile{{Path: "out", Digest: &repb.Digest{Hash: hashOf("not held"), SizeBytes: 8}}}}, true, false},
		"the control: the action is not observed": {"read", told, nil, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/b")
			action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "changed"})
			(&seeing{grid: grid}).kept(t, "frontseat/b", action, c.result, c.header, readOf(c.read))
			action.Observed = c.observed
			got := executed(t, daemon, action)
			_, ran, _ := grid.Asked()
			if found := got.Cached && len(ran) == 0; found != c.found {
				t.Errorf("found among what was seen: %v (ran %v), want %v", found, ran, c.found)
			}
		})
	}
}

// What was seen is looked for in the daemon's own instance, then in each
// it reads, among the first dozen results of the weak key in all: the
// thirteenth that holds is not reached, and the action is run. The
// control is the twelfth, which is found, kept under an instance the
// daemon reads.
func TestWhatWasSeenIsLookedForAmongTheFirstDozen(t *testing.T) {
	for name, c := range map[string]struct {
		holding int
		found   bool
	}{"the twelfth": {exec.ObservedAtMost - 1, true}, "the thirteenth": {exec.ObservedAtMost, false}} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/p", "frontseat/b")
			action := compiling(t, map[string]string{"read.txt": "read"})
			kept := &seeing{grid: grid}
			for i := range c.holding + 1 {
				instance, content := "frontseat/p", "other"
				if i >= 6 {
					instance = "frontseat/b"
				}
				if i == c.holding {
					content = "read"
				}
				kept.kept(t, instance, action, nil, told, readOf(content))
			}
			got := executed(t, daemon, action)
			_, ran, _ := grid.Asked()
			if found := got.Cached && len(ran) == 0; found != c.found {
				t.Errorf("found: %v (ran %v), want %v", found, ran, c.found)
			}
		})
	}
}

// An observed action found once is found again, from what was
// remembered of its record and its root, each by its digest. The control
// is another root, whose directory the action listed holds more, which
// is decided anew and does not hold.
func TestAnObservedActionIsLookedUpAgainFromWhatWasRemembered(t *testing.T) {
	grid := &reapitest.Keeping{}
	daemon := served(t, grid)("frontseat/b")
	action := compiling(t, map[string]string{"read.txt": "read"})
	(&seeing{grid: grid}).kept(t, "frontseat/b", action, nil, told, readOf("read"), `{"path":"","kind":"directory","members":[{"name":"read.txt","kind":"file"}]}`)
	for range 2 {
		if got := executed(t, daemon, action); !got.Cached {
			t.Fatal("an observed action whose record holds was run")
		}
	}
	if err := os.WriteFile(filepath.Join(action.Root, "more.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	action.Inputs = append(action.Inputs, "more.txt")
	if got := executed(t, daemon, action); got.Cached {
		t.Error("the control: the root it listed holds more, and it was found all the same")
	}
}

// An observed action the grid refuses as of a platform no worker serves
// is refused by name, and run nowhere unobserved. The control is an
// action that is not observed, whose refusal is the grid's, read as one
// of no worker.
func TestAnObservedActionTheGridHasNoWorkerForIsRefusedByName(t *testing.T) {
	grid := &reapitest.Keeping{Unworked: true}
	daemon := served(t, grid)("frontseat/b")
	action := compiling(t, map[string]string{"read.txt": "read"})
	_, err := daemon.Execute(t.Context(), action)
	if !errors.Is(err, exec.ErrNoWorkers) || !strings.Contains(err.Error(), action.Label) || !strings.Contains(err.Error(), exec.ObserveProperty+"="+exec.ObserveVersion) {
		t.Errorf("an observed action no worker serves: %v, want it refused by name", err)
	}
	action.Observed = false
	_, err = daemon.Execute(t.Context(), action)
	if !errors.Is(err, exec.ErrNoWorkers) || strings.Contains(err.Error(), "it is not run unobserved") {
		t.Errorf("the control: an action that is not observed: %v, want the grid's refusal as it was", err)
	}
}

// A record is read strictly: a line it does not know, a path that leaves
// the root, a digest that is none, or a field it does not know is an
// error. The control is a record of each thing a worker writes.
func TestARecordIsReadStrictly(t *testing.T) {
	control := strings.Join([]string{told, readOf("read"),
		`{"path":"missing","kind":"absent"}`,
		`{"path":"link","kind":"link","target":"read.txt"}`,
		fmt.Sprintf(`{"path":"tools","kind":"directory","digest":"%s/12"}`, hashOf("tools")),
		`{"path":"","kind":"directory","members":[{"name":"read.txt","kind":"file"},{"name":"tools","kind":"directory"}]}`}, "\n")
	read, err := reapi.Parse([]byte(control))
	if err != nil {
		t.Fatalf("the control: %v", err)
	}
	if read.Files["read.txt"].Digest.Hash != hashOf("read") || len(read.Absent) != 1 || read.Links["link"] != "read.txt" || read.Directories["tools"].Size != 12 || len(read.Listings[""]) != 2 || read.Program != "bin/compile" {
		t.Errorf("the control was read as %+v", read)
	}
	for name, line := range map[string]string{
		"a kind it does not know":   `{"path":"x","kind":"socket"}`,
		"a path that leaves":        `{"path":"../x","kind":"absent"}`,
		"a path from the top":       `{"path":"/x","kind":"absent"}`,
		"a digest that is none":     `{"path":"x","kind":"file","digest":"abc/3"}`,
		"a field it does not know":  `{"path":"x","kind":"absent","more":1}`,
		"a member of no kind known": `{"path":"","kind":"directory","members":[{"name":"x","kind":"pipe"}]}`,
		"a member that is a path":   `{"path":"","kind":"directory","members":[{"name":"x/y","kind":"file"}]}`,
		"two objects on a line":     `{"path":"x","kind":"absent"}{"path":"y","kind":"absent"}`,
	} {
		if _, err := reapi.Parse([]byte(told + "\n" + line)); err == nil {
			t.Errorf("a record with %s was read", name)
		}
	}
}
