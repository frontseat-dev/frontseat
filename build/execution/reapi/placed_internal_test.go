package reapi

import (
	"fmt"
	"math/rand/v2"
	"path"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// inputsOf is an action's inputs as ComputeMerkleTree sends them: every
// directory of the tree as a blob, with its top's digest. Each path is
// a file, a link (its value after "->") or, ending in "/", an empty
// directory.
func inputsOf(t testing.TB, paths ...string) (digest.Digest, []*uploadinfo.Entry) {
	t.Helper()
	type dir struct {
		files    []*repb.FileNode
		links    []*repb.SymlinkNode
		children map[string]*dir
	}
	top := &dir{children: map[string]*dir{}}
	for _, p := range paths {
		at := top
		segments := strings.Split(strings.TrimSuffix(strings.SplitN(p, "->", 2)[0], "/"), "/")
		for i, name := range segments {
			last := i == len(segments)-1
			if !last || strings.HasSuffix(p, "/") {
				if at.children[name] == nil {
					at.children[name] = &dir{children: map[string]*dir{}}
				}
				at = at.children[name]
				continue
			}
			if target, link := strings.CutPrefix(strings.TrimPrefix(p, strings.SplitN(p, "->", 2)[0]), "->"); link {
				at.links = append(at.links, &repb.SymlinkNode{Name: name, Target: target})
				continue
			}
			at.files = append(at.files, &repb.FileNode{Name: name, Digest: digest.NewFromBlob([]byte(p)).ToProto()})
		}
	}
	var blobs []*uploadinfo.Entry
	var made func(d *dir) digest.Digest
	made = func(d *dir) digest.Digest {
		out := &repb.Directory{Files: d.files, Symlinks: d.links}
		for name, child := range d.children {
			out.Directories = append(out.Directories, &repb.DirectoryNode{Name: name, Digest: made(child).ToProto()})
		}
		sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Name < out.Files[j].Name })
		sort.Slice(out.Symlinks, func(i, j int) bool { return out.Symlinks[i].Name < out.Symlinks[j].Name })
		sort.Slice(out.Directories, func(i, j int) bool { return out.Directories[i].Name < out.Directories[j].Name })
		entry, err := uploadinfo.EntryFromProto(out)
		if err != nil {
			t.Fatal(err)
		}
		blobs = append(blobs, entry)
		return entry.Digest
	}
	return made(top), blobs
}

// placedOneAtATime is how a root was made before placed: each thing held
// placed on its own, every directory on the way to it made again. It is
// kept to hold placed to the very roots it made.
func placedOneAtATime(label string, root digest.Digest, blobs []*uploadinfo.Entry, held map[string]execution.Held) (digest.Digest, error) {
	made := &oneAtATime{label: label, byDigest: map[digest.Digest]*repb.Directory{}}
	for _, blob := range blobs {
		if !blob.IsBlob() {
			continue
		}
		directory := &repb.Directory{}
		if proto.Unmarshal(blob.Contents, directory) == nil {
			made.byDigest[blob.Digest] = directory
		}
	}
	top := made.byDigest[root]
	if top == nil {
		top = &repb.Directory{}
	}
	var err error
	for _, at := range keys(held) {
		if top, err = made.place(top, at, strings.Split(path.Clean(at), "/"), held[at]); err != nil {
			return digest.Digest{}, err
		}
	}
	entry, err := uploadinfo.EntryFromProto(top)
	if err != nil {
		return digest.Digest{}, err
	}
	return entry.Digest, nil
}

type oneAtATime struct {
	label    string
	byDigest map[digest.Digest]*repb.Directory
}

func (d *oneAtATime) place(in *repb.Directory, at string, segments []string, held execution.Held) (*repb.Directory, error) {
	out := proto.Clone(in).(*repb.Directory)
	name := segments[0]
	for _, file := range out.Files {
		if file.Name == name {
			return nil, fmt.Errorf("reapi: %s: what is held at %s sits where an input does", d.label, at)
		}
	}
	child := -1
	for i, directory := range out.Directories {
		if directory.Name == name {
			child = i
		}
	}
	switch {
	case len(segments) > 1:
		below := &repb.Directory{}
		if child >= 0 {
			there, err := digest.NewFromProto(out.Directories[child].Digest)
			if err != nil {
				return nil, err
			}
			if below = d.byDigest[there]; below == nil {
				return nil, fmt.Errorf("reapi: %s: what is held at %s sits inside something else that is held", d.label, at)
			}
			out.Directories = append(out.Directories[:child], out.Directories[child+1:]...)
		}
		placed, err := d.place(below, at, segments[1:], held)
		if err != nil {
			return nil, err
		}
		entry, err := uploadinfo.EntryFromProto(placed)
		if err != nil {
			return nil, err
		}
		d.byDigest[entry.Digest] = placed
		out.Directories = append(out.Directories, &repb.DirectoryNode{Name: name, Digest: entry.Digest.ToProto()})
	case child >= 0:
		return nil, fmt.Errorf("reapi: %s: what is held at %s sits where an input does", d.label, at)
	case held.Directory:
		out.Directories = append(out.Directories, &repb.DirectoryNode{Name: name, Digest: &repb.Digest{Hash: held.Digest.Hash, SizeBytes: held.Digest.Size}})
	default:
		out.Files = append(out.Files, &repb.FileNode{Name: name, Digest: &repb.Digest{Hash: held.Digest.Hash, SizeBytes: held.Digest.Size}, IsExecutable: held.Executable})
	}
	sort.Slice(out.Directories, func(i, j int) bool { return out.Directories[i].Name < out.Directories[j].Name })
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Name < out.Files[j].Name })
	return out, nil
}

// heldOf is something the grid holds, by a digest of name.
func heldBy(name string, directory, executable bool) execution.Held {
	sum := digest.NewFromBlob([]byte(name))
	return execution.Held{Digest: execution.Digest{Hash: sum.Hash, Size: sum.Size}, Directory: directory, Executable: executable}
}

// sameAsOneAtATime holds placed to what placing one thing at a time
// made: the same root, or the same refusal; and the blobs it answers
// hold every directory of that root but what is held whole.
func sameAsOneAtATime(t *testing.T, name string, root digest.Digest, blobs []*uploadinfo.Entry, held map[string]execution.Held) {
	t.Helper()
	want, wantErr := placedOneAtATime("//t:t", root, blobs, held)
	got, sent, err := placed("//t:t", root, blobs, held)
	if fmt.Sprint(err) != fmt.Sprint(wantErr) {
		t.Fatalf("%s: placed refuses %v; one at a time %v", name, err, wantErr)
	}
	if err != nil {
		return
	}
	if got != want {
		t.Fatalf("%s: placed made %v; one at a time %v", name, got, want)
	}
	whole := map[digest.Digest]bool{}
	for _, each := range held {
		if each.Directory {
			whole[digest.Digest{Hash: each.Digest.Hash, Size: each.Digest.Size}] = true
		}
	}
	directories := map[digest.Digest]*repb.Directory{}
	for _, blob := range sent {
		directory := &repb.Directory{}
		if blob.IsBlob() && proto.Unmarshal(blob.Contents, directory) == nil {
			directories[blob.Digest] = directory
		}
	}
	var walk func(at digest.Digest, where string)
	walk = func(at digest.Digest, where string) {
		directory, ok := directories[at]
		if !ok {
			if !whole[at] {
				t.Fatalf("%s: the directory at %q of the root is sent with no blob", name, where)
			}
			return
		}
		for _, below := range directory.Directories {
			walk(digest.Digest{Hash: below.Digest.Hash, Size: below.Digest.SizeBytes}, path.Join(where, below.Name))
		}
	}
	walk(got, ".")
}

// What is placed in a root is placed as it was one thing at a time: the
// same root, digest for digest, whatever it is placed among, and the
// same refusal where one was refused.
func TestARootIsMadeAsWhenEachThingHeldWasPlacedOnItsOwn(t *testing.T) {
	tool, dir := heldBy("tool", true, false), heldBy("word", false, false)
	emptyRoot, emptyBlobs := inputsOf(t, "empty/")
	var emptyDirectory digest.Digest
	for _, blob := range emptyBlobs {
		if blob.Digest != emptyRoot {
			emptyDirectory = blob.Digest
		}
	}
	// Nothing held: the root is what it was, sorted or not.
	unsorted, err := uploadinfo.EntryFromProto(&repb.Directory{Files: []*repb.FileNode{{Name: "z", Digest: &repb.Digest{Hash: tool.Digest.Hash, SizeBytes: tool.Digest.Size}}, {Name: "a", Digest: &repb.Digest{Hash: tool.Digest.Hash, SizeBytes: tool.Digest.Size}}}})
	if err != nil {
		t.Fatal(err)
	}
	sameAsOneAtATime(t, "nothing held", unsorted.Digest, []*uploadinfo.Entry{unsorted}, nil)
	// A root that is no blob of the inputs is placed in as an empty one.
	sameAsOneAtATime(t, "a root of no blob", digest.NewFromBlob([]byte("none")), nil, map[string]execution.Held{"a/b": dir})
	// A directory node that says more than its name and digest is made
	// anew where something is placed beneath it.
	below, err := uploadinfo.EntryFromProto(&repb.Directory{})
	if err != nil {
		t.Fatal(err)
	}
	node := &repb.DirectoryNode{Name: "a", Digest: below.Digest.ToProto()}
	node.ProtoReflect().SetUnknown([]byte{0x18, 0x01})
	more, err := uploadinfo.EntryFromProto(&repb.Directory{Directories: []*repb.DirectoryNode{node}})
	if err != nil {
		t.Fatal(err)
	}
	sameAsOneAtATime(t, "a node that says more", more.Digest, []*uploadinfo.Entry{below, more}, map[string]execution.Held{"a/x": dir})
	for name, tc := range map[string]struct {
		inputs []string
		held   map[string]execution.Held
	}{
		"beside the inputs (TestWhatAnActionLeftSitsBesideTheInputsOfTheNext)": {
			[]string{"src/main.txt", "src/deep/other.txt"},
			map[string]execution.Held{"src/made": tool, "src/deep/word.txt": dir},
		},
		"a tool, a copy and a prepared root (defined_test)": {
			[]string{"a.txt", "b/b.txt"},
			map[string]execution.Held{"tools/go": tool, "copied": heldBy("copy", true, false), "prepared": heldBy("prepared", true, false)},
		},
		"where nothing is an input":     {nil, map[string]execution.Held{".tools/kept": tool}},
		"held where an input is":        {[]string{"src/main.txt"}, map[string]execution.Held{"src": tool}},
		"held where an input file is":   {[]string{"src/main.txt"}, map[string]execution.Held{"src/main.txt": tool}},
		"held beneath an input file":    {[]string{"src/main.txt"}, map[string]execution.Held{"src/main.txt/below": tool}},
		"held beneath a file held":      {nil, map[string]execution.Held{"a": dir, "a/b": dir}},
		"held beneath a directory held": {nil, map[string]execution.Held{"a": tool, "a/b": dir}},
		"held beneath a held directory that is an input's": {
			[]string{"empty/"},
			map[string]execution.Held{"x": {Digest: execution.Digest{Hash: emptyDirectory.Hash, Size: emptyDirectory.Size}, Directory: true}, "x/y": dir},
		},
		"beside links": {
			[]string{"lib/link->../src", "lib/a.txt", "top->lib"},
			map[string]execution.Held{"lib/made/bin": tool, "lib/zz": dir, "aa/b": heldBy("x", false, true)},
		},
		"nested held trees": {
			[]string{"m/go.mod", "m/a/a.go"},
			map[string]execution.Held{"m/.frontseat/go/a": tool, "m/.frontseat/go/b": heldBy("b", true, false), "m/.frontseat/go/b2/c": dir, "m/a/z/y/x": dir},
		},
		"a module cache": {
			[]string{"m/go.mod", ".frontseat/home/go/pkg/mod/cache/download/example.com/kept/@v/list"},
			map[string]execution.Held{
				".frontseat/home/go/pkg/mod/cache/download/example.com/a/@v/v1.0.0.mod": dir,
				".frontseat/home/go/pkg/mod/cache/download/example.com/a/@v/v1.0.0.zip": dir,
				".frontseat/home/go/pkg/mod/cache/download/example.com/b/@v/v1.0.0.mod": dir,
				".frontseat/home/go/pkg/mod/example.com/a@v1.0.0":                       tool,
				".frontseat/home/go/pkg/mod/cache/download/example.com/kept/@v/v1.mod":  dir,
			},
		},
	} {
		root, blobs := inputsOf(t, tc.inputs...)
		sameAsOneAtATime(t, name, root, blobs, tc.held)
	}
}

// The same, over roots and what is held in them chosen at random, of few
// names so that they meet: where something is held at an input, beneath
// one, beside one, at and beneath one another.
func TestARootIsMadeAsOneAtATimeWhateverIsPlacedWhere(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	names := []string{"a", "b", "c"}
	pathOf := func(most int) string {
		segments := make([]string, 1+random.IntN(most))
		for i := range segments {
			segments[i] = names[random.IntN(len(names))]
		}
		return strings.Join(segments, "/")
	}
	for round := range 3000 {
		var inputs []string
		for range random.IntN(6) {
			switch p := pathOf(3); random.IntN(4) {
			case 0:
				inputs = append(inputs, p+"/")
			case 1:
				inputs = append(inputs, p+"->"+pathOf(2))
			default:
				inputs = append(inputs, p)
			}
		}
		root, blobs := inputsOf(t, inputs...)
		var directories []digest.Digest
		for _, blob := range blobs {
			directories = append(directories, blob.Digest)
		}
		held := map[string]execution.Held{}
		for range 1 + random.IntN(6) {
			each := heldBy(fmt.Sprint(random.IntN(3)), random.IntN(2) == 0, random.IntN(2) == 0)
			if each.Directory && random.IntN(3) == 0 {
				d := directories[random.IntN(len(directories))]
				each.Digest = execution.Digest{Hash: d.Hash, Size: d.Size}
			}
			held[pathOf(4)] = each
		}
		sameAsOneAtATime(t, fmt.Sprintf("round %d: %q %v", round, inputs, held), root, blobs, held)
	}
}

// moduleCache is a root of a few inputs with n files held beneath one
// directory, each in a directory of its own, as a Go module cache's
// go.mods are held where an action is given every one a workspace locks.
func moduleCache(b testing.TB, n int) (digest.Digest, []*uploadinfo.Entry, map[string]execution.Held) {
	root, blobs := inputsOf(b, "m/go.mod", "m/a/a.go", "m/b/b.go")
	held := make(map[string]execution.Held, n)
	for i := range n {
		at := fmt.Sprintf(".frontseat/home/go/pkg/mod/cache/download/example.com/m%04d/@v/v1.0.0.mod", i)
		held[at] = heldBy(at, false, false)
	}
	return root, blobs, held
}

// BenchmarkARootOfTwoThousandFilesHeldBeneathOneDirectory is what making
// the root of an action given two thousand go.mods of a module cache
// costs: each placed beneath one directory.
func BenchmarkARootOfTwoThousandFilesHeldBeneathOneDirectory(b *testing.B) {
	root, blobs, held := moduleCache(b, 2000)
	for b.Loop() {
		if _, _, err := placed("//t:t", root, blobs, held); err != nil {
			b.Fatal(err)
		}
	}
}

// Measured 2026-12-15 on an Apple M4 Max, five runs of `go test -run XX
// -bench ARootOfTwoThousand -benchmem -count=5 ./build/execution/reapi/` from
// the repository root: 3.3 to 3.4 ms, 6.6 MB and 74254 allocations. Placing one
// thing at a time, as the root was made before, took 300 ms, 495 MB and
// 4332470 allocations. The time allowed is ten times that, the
// allocations a tenth more.
func TestBudgetOfARootOfTwoThousandFilesHeldBeneathOneDirectory(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 35 * time.Millisecond, Allocs: 81680}, BenchmarkARootOfTwoThousandFilesHeldBeneathOneDirectory)
}
