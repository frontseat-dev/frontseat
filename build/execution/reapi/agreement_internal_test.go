package reapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// fileHolding is a file as a root or a result names it, holding content.
func fileHolding(content string, executable bool) execution.Thing {
	sum := sha256.Sum256([]byte(content))
	return execution.Thing{Kind: execution.File, Entry: execution.Entry{Digest: execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(content))}, Executable: executable}}
}

// A result agrees with what is staged beneath an action's outputs where
// it left each file and link staged there that the record does not name
// as it is staged: its content, whether it may be run, where a link
// leads. A file the record names as read, and a link it followed, may be
// left otherwise, since the record holds what the action made of them.
func TestAResultAgreesWhereItLeftWhatIsStagedThatTheRecordDoesNotName(t *testing.T) {
	there := map[string]execution.Thing{
		"web/target/classes/A.class": fileHolding("a", false),
		"web/target/bin/run":         fileHolding("run", true),
		"web/target/current":         {Kind: execution.Link, Target: "classes"},
	}
	same := func(change func(map[string]execution.Thing)) map[string]execution.Thing {
		left := map[string]execution.Thing{"web/target/app.jar": fileHolding("jar", false)}
		for at, thing := range there {
			left[at] = thing
		}
		change(left)
		return left
	}
	for name, c := range map[string]struct {
		seen   execution.Observation
		left   map[string]execution.Thing
		agrees bool
	}{
		"everything left as it is staged, and what it made": {execution.Observation{}, same(func(map[string]execution.Thing) {}), true},
		"a metadata lookup cannot justify different output bytes": {execution.Observation{Metadata: map[string]execution.Entry{"web/target/classes/A.class": fileHolding("a", false).Entry}}, same(func(l map[string]execution.Thing) {
			l["web/target/classes/A.class"] = fileHolding("b", false)
		}), false},
		"a file left otherwise": {execution.Observation{}, same(func(l map[string]execution.Thing) {
			l["web/target/classes/A.class"] = fileHolding("b", false)
		}), false},
		"a file left that may not be run": {execution.Observation{}, same(func(l map[string]execution.Thing) {
			l["web/target/bin/run"] = fileHolding("run", false)
		}), false},
		"a link left leading elsewhere": {execution.Observation{}, same(func(l map[string]execution.Thing) {
			l["web/target/current"] = execution.Thing{Kind: execution.Link, Target: "other"}
		}), false},
		"a file not left": {execution.Observation{}, same(func(l map[string]execution.Thing) { delete(l, "web/target/classes/A.class") }), false},
		"a file it read left otherwise": {execution.Observation{Files: map[string]execution.Entry{"web/target/classes/A.class": {}}}, same(func(l map[string]execution.Thing) {
			l["web/target/classes/A.class"] = fileHolding("b", false)
		}), true},
		"a link it followed left otherwise": {execution.Observation{Links: map[string]string{"web/target/current": "classes"}}, same(func(l map[string]execution.Thing) {
			l["web/target/current"] = execution.Thing{Kind: execution.Link, Target: "other"}
		}), true},
	} {
		if got := agreesWith(c.seen, there, c.left); got != c.agrees {
			t.Errorf("%s: agrees %v, want %v", name, got, c.agrees)
		}
	}
}

// What is staged beneath an output is gathered from the directory it is,
// however deep, from beneath the action's working directory, and so is
// what a result left in a tree; an output that is a file staged is
// gathered alone, and a root staged holds nothing at one that is not.
func TestWhatIsStagedAndLeftBeneathAnOutputIsGatheredWhole(t *testing.T) {
	staged, top := stagedOf(t, 2, 2)
	there := map[string]execution.Thing{}
	for _, output := range []string{"web/target", "web/pom.xml", "web/absent"} {
		if err := stagedBeneath(top, output, there); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"web/pom.xml", "web/target/classes/p000/C000.class", "web/target/classes/p000/C001.class", "web/target/classes/p001/C000.class", "web/target/classes/p001/C001.class"}
	if len(there) != len(want) {
		t.Errorf("gathered %v, want %v", there, want)
	}
	for _, at := range want {
		if _, is := there[at]; !is {
			t.Errorf("%s was not gathered: %v", at, there)
		}
	}
	left := map[string]execution.Thing{}
	if !leftOf(staged.tree, "web/target", left) {
		t.Fatal("a tree that holds every directory it names was not read")
	}
	if delete(there, "web/pom.xml"); !agreesWith(execution.Observation{}, there, left) {
		t.Errorf("a tree of what is staged does not agree with it: left %v", left)
	}
	if broken := (&repb.Tree{Root: staged.tree.GetRoot()}); leftOf(broken, "web/target", map[string]execution.Thing{}) {
		t.Error("a tree that names a directory it does not hold was read")
	}
}

// stagedTarget is a root staged with a project's pom.xml and its target/
// of classes in packages, and the tree a result that left that target/
// as it is staged would hold.
type stagedTarget struct {
	tree *repb.Tree
}

// stagedOf stages web/pom.xml and web/target/classes/p<i>/C<j>.class, numbered to sort, of
// packages and classes each, and is that root, held in memory alone.
func stagedOf(t testing.TB, packages, classes int) (stagedTarget, execution.Staged) {
	t.Helper()
	made := map[digest.Digest]*uploadinfo.Entry{}
	keep := func(dir *repb.Directory) *repb.Digest {
		entry, err := uploadinfo.EntryFromProto(dir)
		if err != nil {
			t.Fatal(err)
		}
		made[entry.Digest] = entry
		return entry.Digest.ToProto()
	}
	node := func(name, content string) *repb.FileNode {
		sum := sha256.Sum256([]byte(content))
		return &repb.FileNode{Name: name, Digest: &repb.Digest{Hash: hex.EncodeToString(sum[:]), SizeBytes: int64(len(content))}}
	}
	var children []*repb.Directory
	all := &repb.Directory{}
	for p := range packages {
		pkg := &repb.Directory{}
		for c := range classes {
			pkg.Files = append(pkg.Files, node(fmt.Sprintf("C%03d.class", c), fmt.Sprintf("p%03d.C%03d", p, c)))
		}
		children = append(children, pkg)
		all.Directories = append(all.Directories, &repb.DirectoryNode{Name: fmt.Sprintf("p%03d", p), Digest: keep(pkg)})
	}
	target := &repb.Directory{Directories: []*repb.DirectoryNode{{Name: "classes", Digest: keep(all)}}}
	children = append(children, all)
	web := &repb.Directory{Files: []*repb.FileNode{node("pom.xml", "pom")}, Directories: []*repb.DirectoryNode{{Name: "target", Digest: keep(target)}}}
	root := keep(&repb.Directory{Directories: []*repb.DirectoryNode{{Name: "web", Digest: keep(web)}}})
	at, err := digest.NewFromProto(root)
	if err != nil {
		t.Fatal(err)
	}
	top, err := (&stagedRoot{ctx: context.Background(), made: made}).directory(at)
	if err != nil {
		t.Fatal(err)
	}
	return stagedTarget{tree: &repb.Tree{Root: target, Children: children}}, top
}

// BenchmarkACandidateOfAnActionThatLeavesATargetOfTwoThousandClasses is
// what holding one result found by its weak key to what is staged costs,
// where an action is handed a target/ of two thousand classes at its own
// output, as Maven's package is: what is staged gathered, as it is once
// for a lookup, and the result's tree read and held to it, as it is for
// every candidate.
func BenchmarkACandidateOfAnActionThatLeavesATargetOfTwoThousandClasses(b *testing.B) {
	staged, top := stagedOf(b, 100, 20)
	for b.Loop() {
		there := map[string]execution.Thing{}
		if err := stagedBeneath(top, "web/target", there); err != nil {
			b.Fatal(err)
		}
		left := map[string]execution.Thing{}
		if !leftOf(staged.tree, "web/target", left) || !agreesWith(execution.Observation{}, there, left) {
			b.Fatal("a result that left what is staged does not agree")
		}
	}
}

// Measured 2026-12-08 on an Apple M4 Max, three runs of `go test -run XX
// -bench ACandidate -benchmem -count=3 ./build/execution/reapi/` from the repository root:
// 1.29 to 1.40 ms and 18100 allocations, nine for each class. The time
// allowed is ten times that, the allocations a tenth more.
func TestBudgetOfACandidateOfAnActionThatLeavesATargetOfTwoThousandClasses(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 14 * time.Millisecond, Allocs: 19910}, BenchmarkACandidateOfAnActionThatLeavesATargetOfTwoThousandClasses)
}

// counted is a staged directory that counts what is looked up in it.
type counted struct {
	execution.Staged
	lookups *int
}

func (c counted) Lookup(name string) (execution.Thing, execution.Staged, bool, error) {
	*c.lookups++
	return c.Staged.Lookup(name)
}

// What is staged beneath an action's outputs is gathered once for a
// lookup, whatever number of candidates are held to it, and a tree a
// result left is read once: asked again, it is answered from what was
// read, and the grid, of which this root has none, is not asked.
func TestALookupGathersWhatIsStagedAndReadsEachTreeOnce(t *testing.T) {
	staged, top := stagedOf(t, 2, 2)
	lookups := 0
	root := &stagedRoot{ctx: context.Background()}
	action := execution.Action{WorkingDirectory: "web", Outputs: []string{"target"}}
	first, err := root.beneath(action, counted{top, &lookups})
	if err != nil || len(first) != 4 {
		t.Fatalf("gathered %v (%v), want the four classes", first, err)
	}
	once := lookups
	if again, err := root.beneath(action, counted{top, &lookups}); err != nil || len(again) != 4 || lookups != once {
		t.Errorf("gathered again with %d lookups more (%v), want none", lookups-once, err)
	}
	at := digest.NewFromBlob([]byte("a tree"))
	root.trees = map[digest.Digest]*repb.Tree{at: staged.tree}
	if tree, found, err := root.tree(context.Background(), at); err != nil || !found || tree != staged.tree {
		t.Errorf("a tree read already was answered %v, %v, %v, want it as it was read", tree, found, err)
	}
}
