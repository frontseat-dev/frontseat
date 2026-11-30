package reapi

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/recordapi/buildbarn/inputrootaccess"
)

// What an observing worker writes, and the daemon reads (Action.observed
// in the plugin contract), is Buildbarn's input root access recording
// (doc/input_root_access_recording.md, bb-remote-execution at
// frontseat/observe; its messages, buildbarn.inputrootaccess, are copied
// into api/third-party-proto):
//
//   - Under an observed action's exact key, in the grid's action cache,
//     its result, as any worker writes one, whose execution metadata
//     holds, among its auxiliary metadata, a RecordReference: the digest
//     of the Record of what the worker saw the action touch, which the
//     grid's storage holds, and the action's weak key.
//   - Under the action's weak key (exec.WeakDigest, for the instance it
//     ran under and the recorder's version), a result that holds, among
//     its auxiliary metadata, a WeakIndex: the exact keys of actions of
//     that weak key, the most recent first. The daemon tries the first
//     exec.ObservedAtMost of every instance it reads together.
//
// A Record holds each name the action looked up, as what it found: a
// file, by its digest and whether it may be run; a directory; a symbolic
// link (a link), by its target; or nothing. And each directory it listed,
// by each thing in it, its name and its kind; an empty one lists none.
// Paths are relative to the action's root, "" the root itself. A record
// that names what an input root cannot hold (a thing of another kind), a
// path that leaves the root, or a file by no digest, is not believed;
// nor is one whose reference names another weak key than the one it was
// found by, nor one the grid's storage no longer holds: the action is
// run. What the action ran and where are its command's, which its key
// holds.

// The type of each message as auxiliary metadata names it.
var (
	referenceType = "type.googleapis.com/" + string((&inputrootaccess.RecordReference{}).ProtoReflect().Descriptor().FullName())
	indexType     = "type.googleapis.com/" + string((&inputrootaccess.WeakIndex{}).ProtoReflect().Descriptor().FullName())
)

// recordAtMost is the most a record is read of: an observation larger is
// not believed.
const recordAtMost = 64 << 20

// remembered is how many of each thing the grid keeps in memory of what
// observed actions it was asked of (Grid.memo): when one is full, it is
// let go of whole.
const remembered = 1 << 14

// memo is what a grid keeps of observed actions for as long as the
// daemon runs, each by digest, so none changes: each record as a tree
// (exec.Seen), which keeps what it found of each directory staged, or
// why it is not believed; and each directory of a root read from the
// grid's storage.
type memo struct {
	sync.Mutex
	records     map[digest.Digest]record
	directories map[digest.Digest]*repb.Directory
}

// keep keeps a thing in one of a memo's maps, its lock held: one that is
// full is let go of whole first.
func keep[K comparable, V any](kept *map[K]V, key K, value V) {
	if *kept == nil || len(*kept) >= remembered {
		*kept = make(map[K]V)
	}
	(*kept)[key] = value
}

// record is a record as it is held to a root: what was seen, or why it
// is not believed.
type record struct {
	seen    *exec.Seen
	refused error
}

// observed is a result kept of an action of the observed action's weak
// key, in its own instance and then each it reads, among the first
// exec.ObservedAtMost of them, whose record holds of what is staged for
// it now (root, of which blobs are the directories made for it) and
// whose files the grid holds under the daemon's own instance; nil where
// none does. Running the action is always right: what an instance
// answers other than a result, and a record that cannot be read or is
// not believed, is taken for nothing kept.
func (g *Grid) observed(ctx context.Context, action exec.Action, root digest.Digest, blobs []*uploadinfo.Entry) (*repb.ActionResult, error) {
	// What it runs and where, as its command says.
	ran := exec.Observation{WorkingDirectory: action.WorkingDirectory, Recorder: exec.ObserveVersion}
	if len(action.Arguments) > 0 {
		ran.Program = action.Arguments[0]
	}
	if ran.WorkingDirectory == "" {
		ran.WorkingDirectory = "."
	}
	if ran.Usable() != nil {
		return nil, nil
	}
	staged := &stagedRoot{grid: g, ctx: ctx, made: map[digest.Digest]*uploadinfo.Entry{}}
	for _, blob := range blobs {
		if blob.IsBlob() {
			staged.made[blob.Digest] = blob
		}
	}
	tried := 0
	instances := append([]string{g.client.InstanceName}, g.reads...)
	for i, instance := range instances {
		if tried >= exec.ObservedAtMost {
			break
		}
		weak, err := exec.WeakDigest(action, instance, exec.ObserveVersion)
		if err != nil {
			return nil, nil
		}
		found, err := once(ctx, g.client, instance, &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size})
		if err != nil {
			if i > 0 {
				g.missed(ctx, i, err)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		index := &inputrootaccess.WeakIndex{}
		if !auxiliary(found, indexType, index) {
			continue
		}
		for _, candidate := range index.GetActionDigests() {
			if tried >= exec.ObservedAtMost {
				break
			}
			tried++
			key, sound := digestOf(candidate)
			if !sound {
				continue
			}
			done, err := once(ctx, g.client, instance, key.ToProto())
			if err == nil {
				var holds bool
				if holds, err = g.holdsOf(ctx, done, weak, root, staged); err == nil && holds {
					var whole bool
					if whole, err = g.held(ctx, done); err == nil && whole {
						trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
						return done, nil
					}
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}
	trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
	return nil, nil
}

// auxiliary reads the message of a type a result holds among its
// auxiliary metadata, and says whether it holds one.
func auxiliary(done *repb.ActionResult, kind string, into proto.Message) bool {
	for _, each := range done.GetExecutionMetadata().GetAuxiliaryMetadata() {
		if each.GetTypeUrl() == kind {
			return proto.Unmarshal(each.GetValue(), into) == nil
		}
	}
	return false
}

// holdsOf is whether the record a result kept of an observed action, of
// the weak key it was found by, holds of the root staged for it now.
func (g *Grid) holdsOf(ctx context.Context, done *repb.ActionResult, weak exec.Digest, root digest.Digest, staged *stagedRoot) (bool, error) {
	reference := &inputrootaccess.RecordReference{}
	if !auxiliary(done, referenceType, reference) {
		return false, nil
	}
	// Found by another weak key than its own, it is not this action's.
	if said := reference.GetWeakKeyDigest(); said.GetHash() != weak.Hash || said.GetSizeBytes() != weak.Size {
		return false, nil
	}
	at, sound := digestOf(reference.GetRecordDigest())
	if !sound || at.Size > recordAtMost {
		return false, nil
	}
	g.memo.Lock()
	kept, read := g.memo.records[at]
	g.memo.Unlock()
	if !read {
		// One the grid's storage let go of is a miss.
		read := &inputrootaccess.Record{}
		if _, err := g.client.ReadProto(ctx, at, read); err != nil {
			return false, err
		}
		kept = parsed(read)
		g.memo.Lock()
		keep(&g.memo.records, at, kept)
		g.memo.Unlock()
	}
	if kept.refused != nil {
		return false, nil
	}
	top, err := staged.directory(root)
	if err != nil {
		return false, err
	}
	return kept.seen.Holds(top)
}

// observation is what the record an answer of an observed action holds
// says the action touched, read from the grid's storage: nil where the
// answer holds no reference, the grid's storage no longer holds the
// record, or it is not believed. What was run and where are the
// command's, and are not the record's to say.
func (g *Grid) observation(ctx context.Context, done *repb.ActionResult) *exec.Observation {
	reference := &inputrootaccess.RecordReference{}
	if !auxiliary(done, referenceType, reference) {
		return nil
	}
	at, sound := digestOf(reference.GetRecordDigest())
	if !sound || at.Size > recordAtMost {
		return nil
	}
	read := &inputrootaccess.Record{}
	if _, err := g.client.ReadProto(ctx, at, read); err != nil {
		return nil
	}
	observation, err := Observed(read)
	if err != nil {
		return nil
	}
	return &observation
}

// parsed is a record read as what was seen, or why it is not believed.
func parsed(read *inputrootaccess.Record) record {
	observation, err := Observed(read)
	if err != nil {
		return record{refused: err}
	}
	return record{seen: observation.Seen()}
}

// Observed is what a record says an observed action touched, strictly:
// what an input root cannot hold, a path that leaves the root and a file
// of no digest are errors. What it ran, where, and what recorded it are
// not the record's to say, and are left out.
func Observed(read *inputrootaccess.Record) (exec.Observation, error) {
	out := exec.Observation{Files: map[string]exec.Entry{}, Links: map[string]string{}, Listings: map[string][]exec.Member{}}
	for n, lookup := range read.GetLookups() {
		at := lookup.GetPath()
		if !plainPath(at) {
			return exec.Observation{}, fmt.Errorf("the record's lookup %d names no plain path of the root", n+1)
		}
		switch result := lookup.GetResult().(type) {
		case *inputrootaccess.Lookup_File_:
			file, sound := digestOf(result.File.GetDigest())
			if !sound {
				return exec.Observation{}, fmt.Errorf("the record's lookup %d is of a file of no digest", n+1)
			}
			out.Files[at] = exec.Entry{Digest: exec.Digest{Hash: file.Hash, Size: file.Size}, Executable: result.File.GetIsExecutable()}
		case *inputrootaccess.Lookup_Directory:
			out.Directories = append(out.Directories, at)
		case *inputrootaccess.Lookup_Symlink_:
			out.Links[at] = result.Symlink.GetTarget()
		case *inputrootaccess.Lookup_Absent:
			out.Absent = append(out.Absent, at)
		default:
			return exec.Observation{}, fmt.Errorf("the record's lookup %d found what an input root cannot hold", n+1)
		}
	}
	for n, listing := range read.GetListings() {
		if !plainPath(listing.GetPath()) {
			return exec.Observation{}, fmt.Errorf("the record's listing %d names no plain path of the root", n+1)
		}
		members := make([]exec.Member, 0, len(listing.GetEntries()))
		for _, entry := range listing.GetEntries() {
			kind, known := kinds[entry.GetType()]
			if name := entry.GetName(); !known || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				return exec.Observation{}, fmt.Errorf("the record's listing %d holds what an input root cannot", n+1)
			}
			members = append(members, exec.Member{Name: entry.GetName(), Kind: kind})
		}
		out.Listings[listing.GetPath()] = members
	}
	return out, nil
}

// kinds are the kinds of thing a listing names that an input root holds.
var kinds = map[inputrootaccess.Listing_Type]exec.Kind{
	inputrootaccess.Listing_FILE:      exec.File,
	inputrootaccess.Listing_DIRECTORY: exec.Directory,
	inputrootaccess.Listing_SYMLINK:   exec.Link,
}

// plainPath is whether a record's path is one of the root: "" or clean,
// relative and within it.
func plainPath(at string) bool {
	return at == "" || path.Clean(at) == at && at != "." && !path.IsAbs(at) && at != ".." && !strings.HasPrefix(at, "../")
}

// stagedRoot is the root staged for an action, as an observation is held
// to it: its directories, those made for it (made) and, beneath what is
// held, those the grid's storage holds, read once for the daemon's life.
type stagedRoot struct {
	grid *Grid
	ctx  context.Context
	made map[digest.Digest]*uploadinfo.Entry
}

// directory is the directory of a digest, as exec.Staged.
func (s *stagedRoot) directory(at digest.Digest) (exec.Staged, error) {
	if blob, made := s.made[at]; made {
		read := &repb.Directory{}
		if err := proto.Unmarshal(blob.Contents, read); err != nil {
			return nil, err
		}
		return &stagedDirectory{root: s, at: at, read: read}, nil
	}
	s.grid.memo.Lock()
	read, there := s.grid.memo.directories[at]
	s.grid.memo.Unlock()
	if !there {
		read = &repb.Directory{}
		if at != digest.Empty {
			if _, err := s.grid.client.ReadProto(s.ctx, at, read); err != nil {
				return nil, err
			}
		}
		if err := named(read); err != nil {
			return nil, err
		}
		s.grid.memo.Lock()
		keep(&s.grid.memo.directories, at, read)
		s.grid.memo.Unlock()
	}
	return &stagedDirectory{root: s, at: at, read: read}, nil
}

// stagedDirectory is a directory of a root staged for an action.
type stagedDirectory struct {
	root *stagedRoot
	at   digest.Digest
	read *repb.Directory
}

// Digest implements exec.Staged.
func (d *stagedDirectory) Digest() (exec.Digest, bool) {
	return exec.Digest{Hash: d.at.Hash, Size: d.at.Size}, true
}

// Lookup implements exec.Staged: a directory lists each kind of thing
// sorted by name.
func (d *stagedDirectory) Lookup(name string) (exec.Thing, exec.Staged, bool, error) {
	if i, found := slices.BinarySearchFunc(d.read.GetFiles(), name, func(f *repb.FileNode, n string) int { return strings.Compare(f.GetName(), n) }); found {
		file := d.read.GetFiles()[i]
		return exec.Thing{Kind: exec.File, Entry: exec.Entry{Digest: exec.Digest{Hash: file.GetDigest().GetHash(), Size: file.GetDigest().GetSizeBytes()}, Executable: file.GetIsExecutable()}}, nil, true, nil
	}
	if i, found := slices.BinarySearchFunc(d.read.GetSymlinks(), name, func(l *repb.SymlinkNode, n string) int { return strings.Compare(l.GetName(), n) }); found {
		return exec.Thing{Kind: exec.Link, Target: d.read.GetSymlinks()[i].GetTarget()}, nil, true, nil
	}
	if i, found := slices.BinarySearchFunc(d.read.GetDirectories(), name, func(c *repb.DirectoryNode, n string) int { return strings.Compare(c.GetName(), n) }); found {
		at, err := digest.NewFromProto(d.read.GetDirectories()[i].GetDigest())
		if err != nil {
			return exec.Thing{}, nil, false, err
		}
		below, err := d.root.directory(at)
		if err != nil {
			return exec.Thing{}, nil, false, err
		}
		return exec.Thing{Kind: exec.Directory}, below, true, nil
	}
	return exec.Thing{}, nil, false, nil
}

// Members implements exec.Staged.
func (d *stagedDirectory) Members() ([]exec.Member, error) {
	out := make([]exec.Member, 0, len(d.read.GetFiles())+len(d.read.GetDirectories())+len(d.read.GetSymlinks()))
	for _, file := range d.read.GetFiles() {
		out = append(out, exec.Member{Name: file.GetName(), Kind: exec.File})
	}
	for _, child := range d.read.GetDirectories() {
		out = append(out, exec.Member{Name: child.GetName(), Kind: exec.Directory})
	}
	for _, link := range d.read.GetSymlinks() {
		out = append(out, exec.Member{Name: link.GetName(), Kind: exec.Link})
	}
	slices.SortFunc(out, func(a, b exec.Member) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
