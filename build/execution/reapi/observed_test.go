package reapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-remote-execution/pkg/proto/inputrootaccess"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// compiling is an observed action given two files, of which it reads
// one: read.txt.
func compiling(t *testing.T, files map[string]string) execution.Action {
	t.Helper()
	root := t.TempDir()
	var inputs []string
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, name)
	}
	return execution.Action{
		Label: "//app:compile", Root: root, Inputs: inputs, Arguments: []string{"/bin/compile"},
		Platform: map[string]string{execution.ObserveProperty: execution.ObserveVersion}, Observed: true,
	}
}

// hashOf is the hash of a file's content, as the grid names it.
func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// candidate is a result an observing worker kept of an action of the
// observed action's weak key: its record, and how it is kept.
type candidate struct {
	record *inputrootaccess.Record
	// result is the result kept, what the record's reference is added to.
	result *repb.ActionResult
	// otherWeak is whether its reference names another weak key, of the
	// same size, than the one it is indexed under.
	otherWeak bool
	// letGo is whether the grid's storage let go of its record.
	letGo bool
	// listed is the record the index names beside it, where it is not
	// its own: nil names its own.
	listed *inputrootaccess.Record
}

// seeing has the grid keep, under an instance, results of actions of the
// observed action's weak key as observing workers write them, and the
// index of the weak key, which lists them in the order they were kept.
type seeing struct {
	grid  *reapitest.Keeping
	index map[string][]*repb.Digest
	// records is whether the index names each result's record beside
	// it, as a worker that says records writes it; records, by
	// instance, are what it names.
	records  bool
	recorded map[string][]*repb.Digest
}

func (s *seeing) kept(t *testing.T, instance string, action execution.Action, c candidate) {
	t.Helper()
	weak, err := execution.WeakDigest(action, instance, execution.ObserveVersion)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := proto.Marshal(c.record)
	if err != nil {
		t.Fatal(err)
	}
	record := digest.NewFromBlob(encoded).ToProto()
	if !c.letGo {
		record = s.grid.Holds(encoded)
	}
	said := &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size}
	if c.otherWeak {
		said = &repb.Digest{Hash: hashOf("another"), SizeBytes: weak.Size}
	}
	result := c.result
	if result == nil {
		result = &repb.ActionResult{}
	}
	result.ExecutionMetadata = &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{anyOf(t, &inputrootaccess.RecordReference{RecordDigest: record, WeakKeyDigest: said})}}
	key := s.grid.Holds(fmt.Appendf(nil, "an action of the weak key, %d", len(s.index[instance])))
	s.grid.Keep(instance, key.GetHash(), result)
	if s.index == nil {
		s.index = map[string][]*repb.Digest{}
	}
	s.index[instance] = append(s.index[instance], key)
	written := &inputrootaccess.WeakIndex{ActionDigests: s.index[instance]}
	if s.records {
		listed := record
		if c.listed != nil {
			encoded, err := proto.Marshal(c.listed)
			if err != nil {
				t.Fatal(err)
			}
			listed = s.grid.Holds(encoded)
		}
		if s.recorded == nil {
			s.recorded = map[string][]*repb.Digest{}
		}
		s.recorded[instance] = append(s.recorded[instance], listed)
		written.RecordDigests = s.recorded[instance]
	}
	index := &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{anyOf(t, written)}}}
	s.grid.Keep(instance, weak.Hash, index)
}

// anyOf is a message as auxiliary metadata holds it.
func anyOf(t *testing.T, message proto.Message) *anypb.Any {
	t.Helper()
	held, err := anypb.New(message)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// fileOf is a lookup that found a file holding content.
func fileOf(at, content string) *inputrootaccess.Lookup {
	return &inputrootaccess.Lookup{Path: at, Result: &inputrootaccess.Lookup_File_{File: &inputrootaccess.Lookup_File{
		Digest: &repb.Digest{Hash: hashOf(content), SizeBytes: int64(len(content))}}}}
}

// readAs is a record of an action that read read.txt as it held content.
func readAs(content string) *inputrootaccess.Record {
	return &inputrootaccess.Record{Lookups: []*inputrootaccess.Lookup{fileOf("read.txt", content)}}
}

// unbelieved is a record that holds what an input root cannot: a thing
// of another kind.
func unbelieved() *inputrootaccess.Record {
	return &inputrootaccess.Record{Lookups: []*inputrootaccess.Lookup{fileOf("read.txt", "read"),
		{Path: "fifo", Result: &inputrootaccess.Lookup_Other{Other: &emptypb.Empty{}}}}}
}

// recording has a grid, served, record what an observed action touches
// as an observing worker does: every result of an action it runs holds
// the reference of a record of reading read.txt as it holds "read",
// which its storage holds.
func recording(t *testing.T, grid *reapitest.Keeping) {
	t.Helper()
	ran := readAs("read")
	ran.Lookups = append(ran.Lookups, &inputrootaccess.Lookup{Path: "maybe.txt", Result: &inputrootaccess.Lookup_Absent{Absent: &emptypb.Empty{}}})
	encoded, err := proto.Marshal(ran)
	if err != nil {
		t.Fatal(err)
	}
	grid.Attached = []*anypb.Any{anyOf(t, &inputrootaccess.RecordReference{RecordDigest: grid.Holds(encoded), WeakKeyDigest: &repb.Digest{Hash: hashOf("any"), SizeBytes: 1}})}
}

// keptOfItsWeakKey is a grid that kept a candidate of the observed
// action's weak key under frontseat/b, a daemon of it, and the action:
// given read.txt, which it reads, and other.txt, which it does not.
func keptOfItsWeakKey(t *testing.T, c candidate) (*reapitest.Keeping, *reapi.Grid, execution.Action) {
	t.Helper()
	grid := &reapitest.Keeping{}
	daemon := served(t, grid)("frontseat/b")
	recording(t, grid)
	action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "changed"})
	(&seeing{grid: grid}).kept(t, "frontseat/b", action, c)
	return grid, daemon, action
}

// An observed action whose exact key the grid kept nothing of is found
// among what was seen of actions of its weak key: a file it did not
// read changed, and nothing is run. It is run where a file it read
// changed; where the reference of the result it is found by names
// another weak key; where the grid's storage let go of the record; where
// the record holds what an input root cannot; and where the result names
// a file the grid does not hold. The control is the same action not
// observed, which is run.
func TestAnObservedActionIsFoundByWhatItWasSeenToRead(t *testing.T) {
	other := unbelieved()
	conflict := readAs("was")
	conflict.Lookups = append(conflict.Lookups, fileOf("other.txt", "changed"), fileOf("read.txt", "read"))
	rootFile := &inputrootaccess.Record{Lookups: []*inputrootaccess.Lookup{fileOf("", "data")}}
	for name, c := range map[string]struct {
		candidate
		observed, found bool
	}{
		"a file it did not read changed":             {candidate{record: readAs("read")}, true, true},
		"a failed command":                           {candidate{record: readAs("read"), result: &repb.ActionResult{ExitCode: 23}}, true, false},
		"a file it read changed":                     {candidate{record: readAs("was")}, true, false},
		"a later lookup contradicts the first":       {candidate{record: conflict}, true, false},
		"the input root is a file":                   {candidate{record: rootFile}, true, false},
		"its reference names another weak key":       {candidate{record: readAs("read"), otherWeak: true}, true, false},
		"the grid let go of its record":              {candidate{record: readAs("read"), letGo: true}, true, false},
		"its record holds what an input root cannot": {candidate{record: other}, true, false},
		"its result names a file the grid lacks":     {candidate{record: readAs("read"), result: &repb.ActionResult{OutputFiles: []*repb.OutputFile{{Path: "out", Digest: &repb.Digest{Hash: hashOf("not held"), SizeBytes: 8}}}}}, true, false},
		"the control: the action is not observed":    {candidate{record: readAs("read")}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			grid, daemon, action := keptOfItsWeakKey(t, c.candidate)
			action.Observed = c.observed
			got := executed(t, daemon, action)
			_, ran, _ := grid.Asked()
			if found := got.Cached && len(ran) == 0; found != c.found {
				t.Errorf("found among what was seen: %v (ran %v), want %v", found, ran, c.found)
			}
		})
	}
}

// An observed action found among what was seen of actions of its weak
// key is answered with that action's result, and says it is kept under
// that action's instance and digest, not its own: what it left is read
// there. The control is the action run where a file it read changed,
// which is kept under its own.
func TestAnObservedActionFoundByItsWeakKeySaysWhereItsResultIsKept(t *testing.T) {
	_, daemon, action := keptOfItsWeakKey(t, candidate{record: readAs("read")})
	action.Observed = true
	got := executed(t, daemon, action)
	kept := digest.NewFromBlob([]byte("an action of the weak key, 0"))
	want := execution.Kept{Instance: "frontseat/b", Action: execution.Digest{Hash: kept.Hash, Size: kept.Size}}
	if !got.Cached || got.Kept == nil || *got.Kept != want || got.Action == want.Action {
		t.Errorf("found by its weak key, of digest %v: cached %v, kept %v; want it kept as %v", got.Action, got.Cached, got.Kept, want)
	}

	_, control, ran := keptOfItsWeakKey(t, candidate{record: readAs("was")})
	ran.Observed = true
	again := executed(t, control, ran)
	if again.Cached || again.Kept == nil || *again.Kept != (execution.Kept{Instance: "frontseat/b", Action: again.Action}) {
		t.Errorf("the control, run: cached %v, kept %v; want it kept under its own digest %v", again.Cached, again.Kept, again.Action)
	}
}

// An observed action that leaves at an output a file staged for it,
// which it did not read, is found among what was seen of actions of its
// weak key only where what the result left there is what is staged now:
// the worker brings that file back unread, so a record of what was read
// holds nothing of it. A result that left another file there, or none,
// is not taken, and the action is run; one that left the file as it is
// staged is, as a file and within a directory. The control is the same
// action leaving an output nothing was staged at, which is found.
func TestAnObservedActionThatLeavesAFileStagedForItIsFoundOnlyWhereItLeftWhatIsStagedNow(t *testing.T) {
	file := func(at, content string) *repb.OutputFile {
		return &repb.OutputFile{Path: at, Digest: &repb.Digest{Hash: hashOf(content), SizeBytes: int64(len(content))}}
	}
	for name, c := range map[string]struct {
		output string
		left   func(*testing.T, *reapitest.Keeping) *repb.ActionResult
		found  bool
	}{
		"nothing left at it": {"other.txt", func(*testing.T, *reapitest.Keeping) *repb.ActionResult { return &repb.ActionResult{} }, false},
		"another file left at it": {"other.txt", func(_ *testing.T, grid *reapitest.Keeping) *repb.ActionResult {
			return &repb.ActionResult{OutputFiles: []*repb.OutputFile{file("other.txt", "was")}}
		}, false},
		"the file staged now left at it": {"other.txt", func(*testing.T, *reapitest.Keeping) *repb.ActionResult {
			return &repb.ActionResult{OutputFiles: []*repb.OutputFile{file("other.txt", "changed")}}
		}, true},
		"another file left within a directory": {".", func(t *testing.T, grid *reapitest.Keeping) *repb.ActionResult {
			return leftAsTree(t, grid, "read", "was")
		}, false},
		"the file staged now left within a directory": {".", func(t *testing.T, grid *reapitest.Keeping) *repb.ActionResult {
			return leftAsTree(t, grid, "read", "changed")
		}, true},
		"the file it read left otherwise within a directory": {".", func(t *testing.T, grid *reapitest.Keeping) *repb.ActionResult {
			return leftAsTree(t, grid, "was", "changed")
		}, true},
		"the control: nothing staged at it": {"out.txt", func(*testing.T, *reapitest.Keeping) *repb.ActionResult { return &repb.ActionResult{} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/b")
			grid.Holds([]byte("was"))
			recording(t, grid)
			action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "changed"})
			action.Outputs = []string{c.output}
			(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: readAs("read"), result: c.left(t, grid)})
			got := executed(t, daemon, action)
			if _, ran, _ := grid.Asked(); (got.Cached && len(ran) == 0) != c.found {
				t.Errorf("found among what was seen: %v (ran %v), want %v", got.Cached && len(ran) == 0, ran, c.found)
			}
		})
	}
}

// An observed action that runs in its project's directory and leaves
// there, at an output, a directory staged for it of directories of
// files, as Maven's package leaves the target/ it is handed, is found
// among what was seen of actions of its weak key where the result left
// every file staged beneath it as it is staged, and run where it left
// one deep within it otherwise.
func TestAnObservedActionThatLeavesADirectoryStagedForItIsFoundOnlyWhereItLeftItAsItIsStaged(t *testing.T) {
	for name, deep := range map[string]string{"left as it is staged": "a", "left otherwise deep within it": "b"} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/b")
			recording(t, grid)
			action := compiling(t, map[string]string{"read.txt": "read", "web/target/classes/p/A.class": "a", "web/target/status": "s"})
			action.WorkingDirectory, action.Outputs = "web", []string{"target/"}
			ran := readAs("read")
			ran.Lookups = append(ran.Lookups, &inputrootaccess.Lookup{Path: "web", Result: &inputrootaccess.Lookup_Directory{Directory: &emptypb.Empty{}}})
			node := func(name, content string) *repb.FileNode {
				return &repb.FileNode{Name: name, Digest: grid.Holds([]byte(content))}
			}
			named := func(dir *repb.Directory) *repb.Digest {
				at, err := digest.NewFromMessage(dir)
				if err != nil {
					t.Fatal(err)
				}
				return at.ToProto()
			}
			p := &repb.Directory{Files: []*repb.FileNode{node("A.class", deep)}}
			classes := &repb.Directory{Directories: []*repb.DirectoryNode{{Name: "p", Digest: named(p)}}}
			target := &repb.Directory{Files: []*repb.FileNode{node("app.jar", "jar"), node("status", "s")}, Directories: []*repb.DirectoryNode{{Name: "classes", Digest: named(classes)}}}
			encoded, err := proto.Marshal(&repb.Tree{Root: target, Children: []*repb.Directory{classes, p}})
			if err != nil {
				t.Fatal(err)
			}
			left := &repb.ActionResult{OutputDirectories: []*repb.OutputDirectory{{Path: "target", TreeDigest: grid.Holds(encoded)}}}
			(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: ran, result: left})
			got := executed(t, daemon, action)
			_, asked, _ := grid.Asked()
			if found, want := got.Cached && len(asked) == 0, deep == "a"; found != want {
				t.Errorf("found among what was seen: %v (ran %v), want %v", found, asked, want)
			}
		})
	}
}

// leftAsTree is a result that left the root as a directory: read.txt
// and other.txt holding what they are given, and a directory of its own,
// in a tree the grid holds.
func leftAsTree(t *testing.T, grid *reapitest.Keeping, read, content string) *repb.ActionResult {
	t.Helper()
	node := func(name, content string) *repb.FileNode {
		return &repb.FileNode{Name: name, Digest: &repb.Digest{Hash: hashOf(content), SizeBytes: int64(len(content))}}
	}
	nested := &repb.Directory{Files: []*repb.FileNode{node("kept.txt", "read")}}
	below, err := digest.NewFromMessage(nested)
	if err != nil {
		t.Fatal(err)
	}
	root := &repb.Directory{
		Files:       []*repb.FileNode{node("other.txt", content), node("read.txt", read)},
		Directories: []*repb.DirectoryNode{{Name: "nested", Digest: below.ToProto()}},
	}
	encoded, err := proto.Marshal(&repb.Tree{Root: root, Children: []*repb.Directory{nested}})
	if err != nil {
		t.Fatal(err)
	}
	return &repb.ActionResult{OutputDirectories: []*repb.OutputDirectory{{Path: ".", TreeDigest: grid.Holds(encoded)}}}
}

// Among what was seen of actions of its weak key, a build takes the
// first that holds of what would be staged now among the first dozen of
// each instance it reads, its own first: a dozen that do not hold in its
// own instance leave the first of the instance it reads tried, and the
// twelfth of either is found. The thirteenth of an instance is not
// reached, and the action is run.
func TestAKeptObservationIsChosenAmongTheFirstDozen(t *testing.T) {
	for name, c := range map[string]struct {
		own, read []string
		found     bool
	}{
		"a dozen stale in its own, the first it reads holds": {stale(execution.ObservedAtMost), []string{"read"}, true},
		"the twelfth of its own":                             {append(stale(execution.ObservedAtMost-1), "read"), nil, true},
		"the twelfth of the instance it reads":               {stale(execution.ObservedAtMost), append(stale(execution.ObservedAtMost-1), "read"), true},
		"the thirteenth of its own":                          {append(stale(execution.ObservedAtMost), "read"), nil, false},
		"the thirteenth of the instance it reads":            {nil, append(stale(execution.ObservedAtMost), "read"), false},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/p", "frontseat/b")
			recording(t, grid)
			action := compiling(t, map[string]string{"read.txt": "read"})
			kept := &seeing{grid: grid}
			for instance, contents := range map[string][]string{"frontseat/p": c.own, "frontseat/b": c.read} {
				for _, content := range contents {
					kept.kept(t, instance, action, candidate{record: readAs(content)})
				}
			}
			foundAs(t, grid, daemon, action, c.found)
		})
	}
}

// foundAs holds an observed action, executed, to being found among what
// was seen, and nothing run, or not.
func foundAs(t *testing.T, grid *reapitest.Keeping, daemon *reapi.Grid, action execution.Action, want bool) {
	t.Helper()
	got := executed(t, daemon, action)
	_, ran, _ := grid.Asked()
	if found := got.Cached && len(ran) == 0; found != want {
		t.Errorf("found: %v (ran %v), want %v", found, ran, want)
	}
}

// stale is so many records of reading read.txt as it held otherwise.
func stale(many int) []string {
	out := make([]string, many)
	for i := range out {
		out[i] = fmt.Sprintf("other %d", i)
	}
	return out
}

// running is an observed action that runs in app, given app/read.txt,
// which it reads, and the program it runs, app/tools/compile; named as
// arguments name it.
func running(t *testing.T, arguments ...string) execution.Action {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "read.txt"), []byte("read"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "tools", "compile"), []byte("compile"), 0o755); err != nil {
		t.Fatal(err)
	}
	return execution.Action{
		Label: "//app:compile", Root: root, Inputs: []string{"app/read.txt", "app/tools/compile"}, Arguments: arguments, WorkingDirectory: "app",
		Platform: map[string]string{execution.ObserveProperty: execution.ObserveVersion}, Observed: true,
	}
}

// ranAs is a record of an action that read app/read.txt, and looked up
// what else is named: each a directory, but the program, which it ran.
func ranAs(looked ...string) *inputrootaccess.Record {
	record := &inputrootaccess.Record{Lookups: []*inputrootaccess.Lookup{fileOf("app/read.txt", "read")}}
	for _, at := range looked {
		if at == "app/tools/compile" {
			program := fileOf(at, "compile")
			program.GetFile().IsExecutable = true
			record.Lookups = append(record.Lookups, program)
			continue
		}
		record.Lookups = append(record.Lookups, &inputrootaccess.Lookup{Path: at, Result: &inputrootaccess.Lookup_Directory{Directory: &emptypb.Empty{}}})
	}
	return record
}

// A record that did not look up the directory the command ran in, or
// the program it ran where the command names it by a path beneath the
// root, saw less than the action did, and is not believed: the action is
// run. The controls are the same record of both, found; and records of
// neither, found where the command runs a program its PATH finds or one
// of the system's, which the root does not hold.
func TestAnObservationOfNoProgramOrDirectoryIsNotBelieved(t *testing.T) {
	confined := func(program string) []string { return []string{program, "--out", "bin"} }
	for name, c := range map[string]struct {
		arguments []string
		record    *inputrootaccess.Record
		found     bool
	}{
		"the control: it looked up both":             {confined("tools/compile"), ranAs("app", "app/tools", "app/tools/compile"), true},
		"the control: both, named from the root":     {confined(execution.HeldRoot + "/app/tools/compile"), ranAs("app", "app/tools", "app/tools/compile"), true},
		"the control: a program its PATH finds":      {confined("compile"), ranAs("app"), true},
		"the control: a program of the system's":     {[]string{"/bin/compile"}, ranAs("app"), true},
		"no directory it ran in":                     {confined("tools/compile"), ranAs("app/tools", "app/tools/compile"), false},
		"no program it ran":                          {confined("tools/compile"), ranAs("app", "app/tools"), false},
		"no program it ran, named from the root":     {confined(execution.HeldRoot + "/app/tools/compile"), ranAs("app", "app/tools"), false},
		"no directory, for a program its PATH finds": {confined("compile"), ranAs(), false},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/b")
			recording(t, grid)
			action := running(t, c.arguments...)
			action.Platform[execution.FixedRootProperty] = execution.HeldRoot
			(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: c.record})
			foundAs(t, grid, daemon, action, c.found)
		})
	}
}

func TestMacWorkerChecksTheProgramAtItsFixedRoot(t *testing.T) {
	for _, found := range []bool{false, true} {
		grid := &reapitest.Keeping{}
		daemon := served(t, grid)("frontseat/b")
		recording(t, grid)
		action := running(t, "/private/tmp/frontseat-grid.noindex/build/action/root/app/tools/compile")
		action.Platform["OSFamily"] = "darwin"
		action.Platform[execution.FixedRootProperty] = execution.WorkerRoot(action.Platform)
		seen := ranAs("app", "app/tools")
		if found {
			seen = ranAs("app", "app/tools", "app/tools/compile")
		}
		(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: seen})
		foundAs(t, grid, daemon, action, found)
	}
}

// A link staged is held to one recorded as the worker records a link's
// target, which Buildbarn's path resolver writes plainly: a link staged
// as ./read.txt or tools//compile is found where the worker recorded
// read.txt and tools/compile. The control is a link that leads
// elsewhere, which is not.
func TestALinkIsHeldToItsTargetAsTheWorkerRecordsIt(t *testing.T) {
	for name, c := range map[string]struct {
		staged, recorded string
		found            bool
	}{
		"./read.txt":                      {"./read.txt", "read.txt", true},
		"tools//compile":                  {"tools//compile", "tools/compile", true},
		"../a/./b/":                       {"../a/./b/", "../a/b/", true},
		"the control: it leads elsewhere": {"./other.txt", "read.txt", false},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{}
			daemon := served(t, grid)("frontseat/b")
			recording(t, grid)
			linked, err := proto.Marshal(&repb.Directory{Symlinks: []*repb.SymlinkNode{{Name: "link", Target: c.staged}}})
			if err != nil {
				t.Fatal(err)
			}
			held := grid.Holds(linked)
			action := compiling(t, map[string]string{"read.txt": "read"})
			action.Held = map[string]execution.Held{"links": {Digest: execution.Digest{Hash: held.GetHash(), Size: held.GetSizeBytes()}, Directory: true}}
			record := readAs("read")
			record.Lookups = append(record.Lookups, &inputrootaccess.Lookup{Path: "links/link", Result: &inputrootaccess.Lookup_Symlink_{Symlink: &inputrootaccess.Lookup_Symlink{Target: c.recorded}}})
			(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: record})
			foundAs(t, grid, daemon, action, c.found)
		})
	}
}

// A record is read from the grid's storage once for the daemon's life:
// an observed action found again is answered by what was read of its
// record, though the grid's storage now fails to give it. The control
// is a daemon that never read it, for which the same failure is a miss,
// and the action is run.
func TestARecordIsReadOnceForTheDaemonsLife(t *testing.T) {
	grid, dial, daemon := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read"})
	record := readAs("read")
	(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: record})
	if got := executed(t, daemon, action); !got.Cached {
		t.Fatal("an observed action whose record holds was run")
	}
	encoded, err := proto.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	grid.FailReading(digest.NewFromBlob(encoded).ToProto(), codes.Unavailable)
	if got := executed(t, daemon, action); !got.Cached || got.Observation == nil {
		t.Errorf("found again, its record was read again: cached %v, saying %v", got.Cached, got.Observation)
	}
	if got := executed(t, dial("frontseat/b"), action); got.Cached {
		t.Error("the control: a daemon that never read the record found the action")
	}
}

// recordingDaemon is a grid that records what an observed action
// touches, how a daemon is dialled to it, and a daemon of frontseat/b.
func recordingDaemon(t *testing.T) (*reapitest.Keeping, func(string, ...string) *reapi.Grid, *reapi.Grid) {
	t.Helper()
	grid := &reapitest.Keeping{}
	dial := served(t, grid)
	daemon := dial("frontseat/b")
	recording(t, grid)
	return grid, dial, daemon
}

// An observed action found once is found again. The control is another
// root, whose directory the action listed holds more, which does not
// hold.
func TestAnObservedActionIsLookedUpAgainFromWhatWasRemembered(t *testing.T) {
	grid := &reapitest.Keeping{}
	daemon := served(t, grid)("frontseat/b")
	recording(t, grid)
	action := compiling(t, map[string]string{"read.txt": "read"})
	record := readAs("read")
	record.Listings = []*inputrootaccess.Listing{{Path: "", Entries: []*inputrootaccess.Listing_Entry{{Name: "read.txt", Type: inputrootaccess.Listing_FILE}}}}
	(&seeing{grid: grid}).kept(t, "frontseat/b", action, candidate{record: record})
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

// An observed action a daemon found is found again by it once the grid's
// index of its weak key no longer lists it among the first dozen, as
// where a dozen other builds of the same command were indexed since, or
// its entry was lost to another written at once: a file it did not read
// changed, and nothing is run. The control is another daemon, which
// knows only what the index lists, and runs it.
func TestAnObservedActionADaemonFoundIsFoundAgainByItWhateverTheIndexListsSince(t *testing.T) {
	grid, dial, daemon := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
	kept := &seeing{grid: grid}
	kept.kept(t, "frontseat/b", action, candidate{record: readAs("read")})
	foundAs(t, grid, daemon, action, true)
	crowdedOut(t, grid, kept, action)
	foundAs(t, grid, daemon, action, true)
	foundAs(t, grid, dial("frontseat/b"), action, false)
}

// An observed action a daemon found by its exact key is found again by
// it as one it found by its weak key is, once the grid's index lists a
// dozen others in front of it: a file it did not read changed, and
// nothing is run. The control is another daemon, which runs it where
// that file changed again.
func TestAnObservedActionADaemonFoundByItsExactKeyIsFoundAgainByIt(t *testing.T) {
	grid, dial, daemon := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
	exact := executed(t, daemon, action).Action
	weak, err := execution.WeakDigest(action, "frontseat/b", execution.ObserveVersion)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := proto.Marshal(readAs("read"))
	if err != nil {
		t.Fatal(err)
	}
	grid.Keep("frontseat/b", exact.Hash, &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{
		anyOf(t, &inputrootaccess.RecordReference{RecordDigest: grid.Holds(encoded), WeakKeyDigest: &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size}})}}})
	found := dial("frontseat/b")
	ranAs := func(daemon *reapi.Grid, want int) {
		t.Helper()
		_, before, _ := grid.Asked()
		executed(t, daemon, action)
		if _, after, _ := grid.Asked(); len(after)-len(before) != want {
			t.Errorf("ran %d times, want %d", len(after)-len(before), want)
		}
	}
	ranAs(found, 0)
	crowdedOut(t, grid, &seeing{grid: grid}, action)
	ranAs(found, 0)
	if err := os.WriteFile(filepath.Join(action.Root, "other.txt"), []byte("again"), 0o644); err != nil {
		t.Fatal(err)
	}
	ranAs(dial("frontseat/b"), 1)
}

// askedOnAMiss is how many times a daemon asked the grid for a result
// as it ran the action once read.txt said content.
func askedOnAMiss(t *testing.T, grid *reapitest.Keeping, daemon *reapi.Grid, action execution.Action, content string) int {
	t.Helper()
	if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _, _ := grid.Asked()
	executed(t, daemon, action)
	after, _, _ := grid.Asked()
	return len(after) - len(before)
}

// A daemon that knows a dozen results of an observed action's weak key,
// none of which holds of what is staged now, asks the grid nothing more
// of them on a miss than a daemon that knows none: what each touched is
// held to the root where the daemon keeps it, and only a result that
// holds is asked for. The control is a daemon that knows nothing, which
// asks the grid for its index and what that lists.
func TestAMissAsksTheGridNothingOfWhatTheDaemonKnows(t *testing.T) {
	grid, dial, daemon := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
	kept := &seeing{grid: grid}
	learnt := stale(execution.ObservedAtMost)
	for _, content := range learnt {
		kept.kept(t, "frontseat/b", action, candidate{record: readAs(content)})
	}
	for _, content := range learnt {
		if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		foundAs(t, grid, daemon, action, true)
	}
	// The index lists a dozen others in front of what the daemon knows.
	for i := range execution.ObservedAtMost {
		kept.kept(t, "frontseat/b", action, candidate{record: readAs(fmt.Sprintf("listed %d", i))})
	}
	reversed(t, grid, kept, action)
	looks := func(daemon *reapi.Grid, content string) int {
		t.Helper()
		return askedOnAMiss(t, grid, daemon, action, content)
	}
	knowing, control := looks(daemon, "a miss"), looks(dial("frontseat/b"), "another miss")
	if knowing != control {
		t.Errorf("a miss by a daemon that knows a dozen results asked the grid %d times, one that knows none %d", knowing, control)
	}
}

// A daemon asks the grid once for each result its index of an observed
// action's weak key lists: on a later miss it holds what each touched to
// the root from the reference it read, and asks only for its exact key
// and the index. A result that holds of the root is asked for again and
// found, nothing run. The control is a daemon that read none of them,
// which asks for each.
func TestAMissAsksTheGridOnceForEachResultItsIndexListed(t *testing.T) {
	grid, dial, daemon := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
	kept := &seeing{grid: grid}
	listed := stale(execution.ObservedAtMost)
	for _, content := range listed {
		kept.kept(t, "frontseat/b", action, candidate{record: readAs(content)})
	}
	looks := func(daemon *reapi.Grid, content string) int {
		t.Helper()
		return askedOnAMiss(t, grid, daemon, action, content)
	}
	if first := looks(daemon, "a miss"); first != execution.ObservedAtMost+2 {
		t.Fatalf("a first miss asked the grid %d times, want its exact key, the index and each of the %d listed", first, execution.ObservedAtMost)
	}
	if again := looks(daemon, "another miss"); again != 2 {
		t.Errorf("a miss of a daemon that read every result listed asked the grid %d times, want its exact key and the index", again)
	}
	if control := looks(dial("frontseat/b"), "a third miss"); control != execution.ObservedAtMost+2 {
		t.Errorf("the control: a daemon that read none asked the grid %d times, want %d", control, execution.ObservedAtMost+2)
	}
	if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte(listed[3]), 0o644); err != nil {
		t.Fatal(err)
	}
	_, before, _ := grid.Asked()
	if got := executed(t, daemon, action); !got.Cached {
		t.Error("a listed result that holds of the root was not found")
	}
	if _, after, _ := grid.Asked(); len(after) != len(before) {
		t.Errorf("a listed result that holds of the root ran the action %d times", len(after)-len(before))
	}
}

// A daemon asks the grid for no result whose record, named beside it in
// the index of an observed action's weak key, does not hold of what is
// staged now: a first miss asks only for its exact key and the index,
// as a daemon that read every result listed does. A listed record that
// holds has its result asked for, and found, nothing run; one that holds
// beside a result whose own record does not is run. The controls are an
// index that names no record, and one that names fewer records than
// results, each of whose results is asked for.
func TestAMissAsksTheGridForNoResultWhoseListedRecordDoesNotHold(t *testing.T) {
	looks := func(t *testing.T, kept *seeing, action execution.Action, daemon *reapi.Grid, content string) int {
		t.Helper()
		return askedOnAMiss(t, kept.grid, daemon, action, content)
	}
	listing := func(t *testing.T, records bool) (*seeing, func(string, ...string) *reapi.Grid, execution.Action, []string) {
		t.Helper()
		grid, dial, _ := recordingDaemon(t)
		action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
		kept := &seeing{grid: grid, records: records}
		listed := stale(execution.ObservedAtMost)
		for _, content := range listed {
			kept.kept(t, "frontseat/b", action, candidate{record: readAs(content)})
		}
		return kept, dial, action, listed
	}
	t.Run("an index that names each record", func(t *testing.T) {
		kept, dial, action, listed := listing(t, true)
		if first := looks(t, kept, action, dial("frontseat/b"), "a miss"); first != 2 {
			t.Errorf("a first miss asked the grid %d times, want its exact key and the index", first)
		}
		daemon := dial("frontseat/b")
		if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte(listed[3]), 0o644); err != nil {
			t.Fatal(err)
		}
		before, ran, _ := kept.grid.Asked()
		if got := executed(t, daemon, action); !got.Cached {
			t.Error("a listed result whose record holds of the root was not found")
		}
		after, again, _ := kept.grid.Asked()
		if len(again) != len(ran) || len(after)-len(before) != 3 {
			t.Errorf("a listed result whose record holds asked the grid %d times and ran %d, want its exact key, the index and that result, and nothing run", len(after)-len(before), len(again)-len(ran))
		}
	})
	t.Run("a listed record that holds beside a result whose own does not", func(t *testing.T) {
		grid, dial, _ := recordingDaemon(t)
		action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
		(&seeing{grid: grid, records: true}).kept(t, "frontseat/b", action, candidate{record: readAs("other"), listed: readAs("read")})
		foundAs(t, grid, dial("frontseat/b"), action, false)
	})
	t.Run("the control: an index that names no record", func(t *testing.T) {
		kept, dial, action, _ := listing(t, false)
		if first := looks(t, kept, action, dial("frontseat/b"), "a miss"); first != execution.ObservedAtMost+2 {
			t.Errorf("a first miss asked the grid %d times, want its exact key, the index and each of the %d listed", first, execution.ObservedAtMost)
		}
	})
	t.Run("the control: an index that names fewer records than results", func(t *testing.T) {
		kept, dial, action, _ := listing(t, true)
		kept.kept(t, "frontseat/b", action, candidate{record: readAs("other")})
		weak, err := execution.WeakDigest(action, "frontseat/b", execution.ObserveVersion)
		if err != nil {
			t.Fatal(err)
		}
		short := &inputrootaccess.WeakIndex{ActionDigests: kept.index["frontseat/b"], RecordDigests: kept.recorded["frontseat/b"][:3]}
		kept.grid.Keep("frontseat/b", weak.Hash, &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{anyOf(t, short)}}})
		if first := looks(t, kept, action, dial("frontseat/b"), "a miss"); first != execution.ObservedAtMost+2 {
			t.Errorf("a first miss asked the grid %d times, want its exact key, the index and each of the first %d listed", first, execution.ObservedAtMost)
		}
	})
}

// The records an index of an observed action's weak key names beside
// its results are read in batches, none in a request of its own: a miss
// pays a round trip for several stale records rather than one for each.
// A grid that says what a batch carries is asked for batches within it.
// The controls are an index that names no record, and a grid whose
// batches carry less than any record, each of whose records is read in
// a request of its own.
func TestTheRecordsAnIndexNamesAreReadInBatches(t *testing.T) {
	var largest int64
	for _, content := range stale(execution.ObservedAtMost) {
		encoded, err := proto.Marshal(readAs(content))
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, int64(len(encoded)))
	}
	for name, c := range map[string]struct {
		records bool
		limit   int64
		alone   int
	}{
		"an index that names each record":                 {true, 0, 0},
		"a grid whose batch carries three records":        {true, 3 * largest, 0},
		"the control: an index that names no record":      {false, 0, execution.ObservedAtMost},
		"the control: a batch that carries less than one": {true, largest - 1, execution.ObservedAtMost},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &reapitest.Keeping{BatchLimit: c.limit}
			dial := served(t, grid)
			recording(t, grid)
			action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
			kept := &seeing{grid: grid, records: c.records}
			var staleRecords []*repb.Digest
			for _, content := range stale(execution.ObservedAtMost) {
				kept.kept(t, "frontseat/b", action, candidate{record: readAs(content)})
				encoded, err := proto.Marshal(readAs(content))
				if err != nil {
					t.Fatal(err)
				}
				staleRecords = append(staleRecords, digest.NewFromBlob(encoded).ToProto())
			}
			askedOnAMiss(t, grid, dial("frontseat/b"), action, "a miss")
			alone := 0
			for _, record := range staleRecords {
				if grid.Reads(record) == 0 {
					t.Errorf("record %s was not read", record.GetHash()[:8])
				}
				alone += grid.Streamed(record)
			}
			if alone != c.alone {
				t.Errorf("%d of the %d records were read in a request of their own, want %d", alone, execution.ObservedAtMost, c.alone)
			}
		})
	}
}

// A result the grid keeps anew at a place whose result the daemon read
// is held to the root by its own record, not the one read: where the
// one read holds and its own does not, the action is run. The control
// is the same place kept as it was read, whose result is found.
func TestAResultKeptAnewWhereADaemonReadOneIsHeldToTheRootByItsOwnRecord(t *testing.T) {
	for _, anew := range []bool{true, false} {
		grid, _, daemon := recordingDaemon(t)
		action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
		kept := &seeing{grid: grid}
		kept.kept(t, "frontseat/b", action, candidate{record: readAs("as read")})
		if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte("a miss"), 0o644); err != nil {
			t.Fatal(err)
		}
		executed(t, daemon, action)
		if anew {
			weak, err := execution.WeakDigest(action, "frontseat/b", execution.ObserveVersion)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := proto.Marshal(readAs("kept anew"))
			if err != nil {
				t.Fatal(err)
			}
			grid.Keep("frontseat/b", kept.index["frontseat/b"][0].GetHash(), &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{
				anyOf(t, &inputrootaccess.RecordReference{RecordDigest: grid.Holds(encoded), WeakKeyDigest: &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size}})}}})
		}
		if err := os.WriteFile(filepath.Join(action.Root, "read.txt"), []byte("as read"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, before, _ := grid.Asked()
		got := executed(t, daemon, action)
		_, after, _ := grid.Asked()
		if ran := len(after) > len(before); ran != anew {
			t.Errorf("kept anew %v: ran %v (cached %v)", anew, ran, got.Cached)
		}
	}
}

// crowdedOut has a dozen other builds of the same command, each of what
// it read otherwise, indexed in front of what was kept of the action, and
// changes a file the action did not read.
func crowdedOut(t *testing.T, grid *reapitest.Keeping, kept *seeing, action execution.Action) {
	t.Helper()
	for _, content := range stale(execution.ObservedAtMost) {
		kept.kept(t, "frontseat/b", action, candidate{record: readAs(content)})
	}
	reversed(t, grid, kept, action)
	if err := os.WriteFile(filepath.Join(action.Root, "other.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// reversed writes the index of the action's weak key most recent first,
// as workers write it: the last kept first.
func reversed(t *testing.T, grid *reapitest.Keeping, kept *seeing, action execution.Action) {
	t.Helper()
	weak, err := execution.WeakDigest(action, "frontseat/b", execution.ObserveVersion)
	if err != nil {
		t.Fatal(err)
	}
	listed := kept.index["frontseat/b"]
	recent := make([]*repb.Digest, 0, len(listed))
	for i := len(listed) - 1; i >= 0; i-- {
		recent = append(recent, listed[i])
	}
	grid.Keep("frontseat/b", weak.Hash, &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{anyOf(t, &inputrootaccess.WeakIndex{ActionDigests: recent})}}})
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
	if !errors.Is(err, execution.ErrNoWorkers) || !strings.Contains(err.Error(), action.Label) || !strings.Contains(err.Error(), execution.ObserveProperty+"="+execution.ObserveVersion) {
		t.Errorf("an observed action no worker serves: %v, want it refused by name", err)
	}
	action.Observed = false
	_, err = daemon.Execute(t.Context(), action)
	if !errors.Is(err, execution.ErrNoWorkers) || strings.Contains(err.Error(), "it is not run unobserved") {
		t.Errorf("the control: an action that is not observed: %v, want the grid's refusal as it was", err)
	}
}

// A record is read strictly: a lookup or a listing of what an input root
// cannot hold, a path that leaves the root, a file of no digest, or an
// entry that is a path is an error. The control is a record of each
// thing a worker writes, read as Buildbarn's document says: a symbolic
// link as a link, a directory looked up as one, a listing by each
// entry's kind, an empty directory listing none.
func TestARecordIsReadStrictly(t *testing.T) {
	entry := func(name string, kind inputrootaccess.Listing_Type) *inputrootaccess.Listing_Entry {
		return &inputrootaccess.Listing_Entry{Name: name, Type: kind}
	}
	control := &inputrootaccess.Record{
		Lookups: []*inputrootaccess.Lookup{
			fileOf("read.txt", "read"),
			{Path: "missing", Result: &inputrootaccess.Lookup_Absent{Absent: &emptypb.Empty{}}},
			{Path: "link", Result: &inputrootaccess.Lookup_Symlink_{Symlink: &inputrootaccess.Lookup_Symlink{Target: "read.txt"}}},
			{Path: "tools", Result: &inputrootaccess.Lookup_Directory{Directory: &emptypb.Empty{}}},
			{Path: "", Result: &inputrootaccess.Lookup_Directory{Directory: &emptypb.Empty{}}},
		},
		Listings: []*inputrootaccess.Listing{
			{Path: "", Entries: []*inputrootaccess.Listing_Entry{entry("link", inputrootaccess.Listing_SYMLINK), entry("read.txt", inputrootaccess.Listing_FILE), entry("tools", inputrootaccess.Listing_DIRECTORY)}},
			{Path: "tools"},
		},
	}
	read, err := reapi.Observed(control)
	if err != nil {
		t.Fatalf("the control: %v", err)
	}
	want := execution.Observation{
		Files:       map[string]execution.Entry{"read.txt": {Digest: execution.Digest{Hash: hashOf("read"), Size: 4}}},
		Absent:      []string{"missing"},
		Links:       map[string]string{"link": "read.txt"},
		Directories: []string{"tools", ""},
		Listings:    map[string][]execution.Member{"": {{Name: "link", Kind: execution.Link}, {Name: "read.txt", Kind: execution.File}, {Name: "tools", Kind: execution.Directory}}, "tools": {}},
	}
	if !reflect.DeepEqual(read, want) {
		t.Errorf("the control was read as %+v, want %+v", read, want)
	}
	for name, record := range map[string]*inputrootaccess.Record{
		"a lookup of another kind":   {Lookups: []*inputrootaccess.Lookup{{Path: "x", Result: &inputrootaccess.Lookup_Other{Other: &emptypb.Empty{}}}}},
		"a lookup of nothing said":   {Lookups: []*inputrootaccess.Lookup{{Path: "x"}}},
		"a path that leaves":         {Lookups: []*inputrootaccess.Lookup{fileOf("../x", "x")}},
		"a path from the top":        {Lookups: []*inputrootaccess.Lookup{fileOf("/x", "x")}},
		"a file of no digest":        {Lookups: []*inputrootaccess.Lookup{{Path: "x", Result: &inputrootaccess.Lookup_File_{File: &inputrootaccess.Lookup_File{}}}}},
		"a listing of another kind":  {Listings: []*inputrootaccess.Listing{{Path: "", Entries: []*inputrootaccess.Listing_Entry{entry("x", inputrootaccess.Listing_OTHER)}}}},
		"an entry that is a path":    {Listings: []*inputrootaccess.Listing{{Path: "", Entries: []*inputrootaccess.Listing_Entry{entry("x/y", inputrootaccess.Listing_FILE)}}}},
		"a listing that leaves root": {Listings: []*inputrootaccess.Listing{{Path: ".."}}},
		"two digests for one file":   {Lookups: []*inputrootaccess.Lookup{fileOf("x", "first"), fileOf("x", "last")}},
		"one file repeated":          {Lookups: []*inputrootaccess.Lookup{fileOf("x", "data"), fileOf("x", "data")}},
		"two kinds for one path":     {Lookups: []*inputrootaccess.Lookup{fileOf("x", "data"), {Path: "x", Result: &inputrootaccess.Lookup_Absent{Absent: &emptypb.Empty{}}}}},
		"a missing root":             {Lookups: []*inputrootaccess.Lookup{{Result: &inputrootaccess.Lookup_Absent{Absent: &emptypb.Empty{}}}}},
		"a link at the root":         {Lookups: []*inputrootaccess.Lookup{{Result: &inputrootaccess.Lookup_Symlink_{Symlink: &inputrootaccess.Lookup_Symlink{Target: "x"}}}}},
		"two listings of the root":   {Listings: []*inputrootaccess.Listing{{Path: ""}, control.Listings[0]}},
		"two entries of one name":    {Listings: []*inputrootaccess.Listing{{Entries: []*inputrootaccess.Listing_Entry{entry("x", inputrootaccess.Listing_FILE), entry("x", inputrootaccess.Listing_DIRECTORY)}}}},
	} {
		if _, err := reapi.Observed(record); err == nil {
			t.Errorf("a record with %s was read", name)
		}
	}
}

// An observed action's answer says what the worker saw it touch, as the
// record kept with the answer says: what a Plan's guard holds a project's
// requirements to (Evaluated.Touched). One kept whose record the grid's
// storage let go of, or that is not believed, is a miss: the action is
// run again, and its answer says what that run touched, never nothing.
// The control is the same answer of an action that is not observed,
// which says nothing of what it touched.
func TestAnObservedActionsAnswerSaysWhatItTouched(t *testing.T) {
	other := unbelieved()
	for name, c := range map[string]struct {
		candidate
		observed bool
		touched  []string
		run      bool
	}{
		"it read read.txt":                           {candidate{record: readAs("read")}, true, []string{"read.txt"}, false},
		"the grid let go of its record":              {candidate{record: readAs("read"), letGo: true}, true, []string{"read.txt"}, true},
		"its record holds what an input root cannot": {candidate{record: other}, true, []string{"read.txt"}, true},
		"the control: the action is not observed":    {candidate{record: readAs("read")}, false, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			kept := &repb.ActionResult{}
			c.result = kept
			grid, daemon, action := keptOfItsWeakKey(t, c.candidate)
			// Kept under its exact key too, as the worker that ran it
			// keeps it: the answer is what a run of it would say.
			key, err := keyOf(daemon, action)
			if err != nil {
				t.Fatal(err)
			}
			hash, _, _ := strings.Cut(key, "-")
			grid.Keep("frontseat/b", hash, kept)
			action.Observed = c.observed
			got := executed(t, daemon, action)
			var touched []string
			if got.Observation != nil {
				for file := range got.Observation.Files {
					touched = append(touched, file)
				}
			}
			if !reflect.DeepEqual(touched, c.touched) {
				t.Errorf("the answer says it touched %v, want %v", touched, c.touched)
			}
			if _, ran, _ := grid.Asked(); (len(ran) > 0) != c.run {
				t.Errorf("the grid ran %v; want it run again: %v", ran, c.run)
			}
		})
	}
}

// An observed action whose result the daemon's own instance kept, by its
// exact key, with a record the grid's storage let go of, is answered
// from an instance the daemon reads that kept it with a record it holds,
// and nothing is run: what main kept long ago is no reason to run what a
// branch built just now. A grid lets go of the record and not of the
// result, its action cache holding a result whole where it holds the
// files the action left (Buildbarn's completeness checking), which the
// record is none of. The controls: the same daemon told to read nothing
// else runs the action, as nothing it can use is kept; and where its own
// instance's record is held, it is answered from its own instance.
func TestAnObservedActionWhoseOwnRecordWasLetGoOfIsAnsweredFromAnInstanceItReads(t *testing.T) {
	// answered is how a daemon of frontseat/p that reads the instances
	// given answers the action, on a grid where frontseat/b ran it and
	// frontseat/p kept it with its record held or let go of, and how many
	// times the grid ran it for that daemon.
	answered := func(held bool, reads ...string) (execution.Result, int) {
		t.Helper()
		grid, dial, branch := recordingDaemon(t)
		action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
		exact := executed(t, branch, action).Action
		encoded, err := proto.Marshal(readAs("read"))
		if err != nil {
			t.Fatal(err)
		}
		record := digest.NewFromBlob(encoded).ToProto()
		if held {
			record = grid.Holds(encoded)
		}
		weak, err := execution.WeakDigest(action, "frontseat/p", execution.ObserveVersion)
		if err != nil {
			t.Fatal(err)
		}
		grid.Keep("frontseat/p", exact.Hash, &repb.ActionResult{ExecutionMetadata: &repb.ExecutedActionMetadata{AuxiliaryMetadata: []*anypb.Any{
			anyOf(t, &inputrootaccess.RecordReference{RecordDigest: record, WeakKeyDigest: &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size}})}}})
		daemon := dial("frontseat/p", reads...)
		_, before, _ := grid.Asked()
		got := executed(t, daemon, action)
		_, after, _ := grid.Asked()
		return got, len(after) - len(before)
	}

	if got, ran := answered(false, "frontseat/b"); ran != 0 || !got.Cached || got.Kept == nil || got.Kept.Instance != "frontseat/b" {
		t.Errorf("a daemon of frontseat/p that reads frontseat/b, its own record let go of: ran %d times, cached %v, kept %v; want it answered from frontseat/b with nothing run", ran, got.Cached, got.Kept)
	}

	// The controls.
	if _, ran := answered(false); ran != 1 {
		t.Errorf("a daemon of frontseat/p that reads nothing else, its own record let go of: ran %d times, want once", ran)
	}
	if got, ran := answered(true, "frontseat/b"); ran != 0 || got.Kept == nil || got.Kept.Instance != "frontseat/p" {
		t.Errorf("a daemon of frontseat/p whose own record is held: ran %d times, kept %v; want it answered from frontseat/p", ran, got.Kept)
	}
}

// An action that says what its runner gives it (given), which the grid
// has no worker for, is refused by that property's name, and never by
// its value. The control is an action that says nothing of it, whose
// refusal is the grid's as it was.
func TestAGridWithNoWorkerOfWhatTheActionIsGivenIsRefusedByName(t *testing.T) {
	grid := &reapitest.Keeping{Unworked: true}
	daemon := served(t, grid)("frontseat/b")
	action := compiling(t, map[string]string{"read.txt": "read"})
	action.Observed = false
	value := strings.Repeat("c", 64)
	action.Platform = map[string]string{"given": value}
	_, err := daemon.Execute(t.Context(), action)
	if !errors.Is(err, execution.ErrNoWorkers) || !strings.Contains(err.Error(), "platform property given") || strings.Contains(err.Error(), value) {
		t.Errorf("an action given what no worker gives: %v, want it refused by the property's name and not its value", err)
	}
	action.Platform = nil
	_, err = daemon.Execute(t.Context(), action)
	if !errors.Is(err, execution.ErrNoWorkers) || strings.Contains(err.Error(), "platform property given") {
		t.Errorf("the control: an action that says nothing of what it is given: %v, want the grid's refusal as it was", err)
	}
}

func TestObservedFailurePreservesCommandDiagnostics(t *testing.T) {
	for _, code := range []int32{0, 23} {
		grid := &reapitest.Keeping{ExitCode: code, Stderr: "compiler diagnostic"}
		daemon := served(t, grid)("frontseat/b")
		action := compiling(t, map[string]string{"read.txt": "read"})
		action.Observed = true
		got, err := daemon.Execute(t.Context(), action)
		if code == 0 {
			if !errors.Is(err, execution.ErrUnobserved) {
				t.Fatalf("successful action without a record: %v", err)
			}
		} else if err != nil || got.ExitCode != 23 || string(got.Stderr) != grid.Stderr || got.Observation != nil || got.Kept != nil {
			t.Fatalf("failed action: exit=%d stderr=%q observation=%v kept=%v err=%v", got.ExitCode, got.Stderr, got.Observation, got.Kept, err)
		}
	}
}

func TestObservedExactHitRequiresSuccess(t *testing.T) {
	for _, code := range []int32{0, 23} {
		grid, dial, daemon := recordingDaemon(t)
		action := compiling(t, map[string]string{"read.txt": "read", "other.txt": "was"})
		key := executed(t, daemon, action).Action
		const instance = "frontseat/b"
		result, err := grid.GetActionResult(t.Context(), &repb.GetActionResultRequest{InstanceName: instance, ActionDigest: &repb.Digest{Hash: key.Hash, SizeBytes: key.Size}})
		if err != nil {
			t.Fatal(err)
		}
		kept := proto.Clone(result).(*repb.ActionResult)
		kept.ExitCode = code
		grid.Keep(instance, key.Hash, kept)
		got := executed(t, dial(instance), action)
		if got.Cached != (code == 0) || got.ExitCode != 0 {
			t.Errorf("cached exit %d returned cached=%v exit=%d", code, got.Cached, got.ExitCode)
		}
	}
}

func TestNativeSetupRequiresContentRead(t *testing.T) {
	for _, read := range []string{"missing", "metadata", "changed", "matching"} {
		t.Run(read, func(t *testing.T) {
			grid, _, client := recordingDaemon(t)
			action := compiling(t, map[string]string{"read.txt": "read"})
			action.Platform["given"] = "worker-digest"
			action.Told = composeSetup(t)
			record := readAs("read")
			if read != "missing" {
				content := string(action.Told)
				if read == "changed" {
					content += " "
				}
				setup := fileOf(confine.ActionFile, content)
				setup.GetFile().MetadataOnly = read == "metadata"
				record.Lookups = append(record.Lookups, setup)
			}
			(&seeing{grid: grid, records: true}).kept(t, "frontseat/b", action, candidate{record: record})
			if got := executed(t, client, action).Cached; got != (read == "matching") {
				t.Fatalf("cached = %v for %s setup", got, read)
			}
			if asked, _, _ := grid.Asked(); read != "matching" && len(asked) != 2 {
				t.Fatalf("asked for %d results, want only the exact key and index", len(asked))
			}
		})
	}
}

func TestRemoteSetupRequiresScriptRead(t *testing.T) {
	grid, _, client := recordingDaemon(t)
	action := compiling(t, map[string]string{"read.txt": "read"})
	action.Told = composeSetup(t)
	wire := action
	wire.Arguments = append([]string{"/bin/sh", ".frontseat/action.sh"}, action.Arguments...)
	(&seeing{grid: grid}).kept(t, "frontseat/b", wire, candidate{record: readAs("read")})
	if executed(t, client, action).Cached {
		t.Fatal("reused a result whose record omits the setup script")
	}
}

func TestMetadataRemainsDistinctFromFileReads(t *testing.T) {
	lookup := fileOf("input", "old")
	lookup.GetFile().MetadataOnly = true
	record := &inputrootaccess.Record{Lookups: []*inputrootaccess.Lookup{lookup}}
	seen, err := reapi.Observed(record)
	if err != nil || len(seen.Files) != 0 || len(seen.Metadata) != 1 {
		t.Fatal(seen, err)
	}
	cone := execution.Cone{Files: map[string]execution.Entry{"input": {Digest: execution.Digest{Hash: hashOf("new"), Size: 3}}}}
	if !seen.Holds(cone) {
		t.Fatal("same metadata must hold")
	}
	record.ExactOnly = true
	seen, err = reapi.Observed(record)
	if err != nil || seen.Holds(cone) {
		t.Fatal("directory transfer allowed weak reuse", err)
	}
}

func TestOutputConfinementComesFromTheSelectedResult(t *testing.T) {
	for _, confined := range []bool{false, true} {
		rejected := readAs("other")
		rejected.BuildDirectoryOutputsConfined = !confined
		match := readAs("read")
		match.BuildDirectoryOutputsConfined = confined
		grid := &reapitest.Keeping{}
		daemon := served(t, grid)("frontseat/b")
		recording(t, grid)
		action := compiling(t, map[string]string{"read.txt": "read"})
		kept := &seeing{grid: grid}
		kept.kept(t, "frontseat/b", action, candidate{record: rejected})
		kept.kept(t, "frontseat/b", action, candidate{record: match})
		action.Observed = true
		got := executed(t, daemon, action)
		if !got.Cached || got.Observation == nil || got.Observation.BuildDirectoryOutputsConfined != confined {
			t.Fatalf("expected confinement %v from matching record: %+v", confined, got.Observation)
		}
	}
}
