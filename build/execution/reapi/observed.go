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
	"github.com/buildbarn/bb-remote-execution/pkg/proto/inputrootaccess"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// What an observing worker writes, and the daemon reads, for every action
// that reaches no network at the grid's root (execution.Action.Observed), is Buildbarn's input root access recording
// (doc/input_root_access_recording.md in the fork pinned by go.work).
// The client and embedded worker share one set of protobuf messages.
//
//   - Under an observed action's exact key, in the grid's action cache,
//     its result, as any worker writes one, whose execution metadata
//     holds, among its auxiliary metadata, a RecordReference: the digest
//     of the Record of what the worker saw the action touch, which the
//     grid's storage holds, and the action's weak key.
//   - Under the action's weak key (execution.WeakDigest, for the instance it
//     ran under and the recorder's version), a result that holds, among
//     its auxiliary metadata, a WeakIndex: the exact keys of actions of
//     that weak key, the most recent first. The daemon tries the first
//     execution.ObservedAtMost of each instance it reads.
//
// A Record holds each name the action looked up, as what it found: a
// file, by its digest and whether it may be run; a directory; a symbolic
// link (a link), by its target; or nothing. And each directory it listed,
// by each thing in it, its name and its kind; an empty one lists none.
// Paths are relative to the action's root, "" the root itself. A record
// that names what an input root cannot hold (a thing of another kind), a
// path that leaves the root, or a file by no digest, is not believed;
// nor is one whose reference names another weak key than the one it was
// found by, nor one the grid's storage no longer holds; nor one that
// did not look up the directory the command runs in, and the program it
// runs where the command names it by a path beneath the root, where the
// root staged now holds them (saw): it saw less than the action did. The
// action is then run. A link's target is held as the worker records it,
// as Buildbarn's path resolver writes it (target).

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
// (execution.Seen), which keeps what it found of each directory staged, or
// why it is not believed; and each directory of a root read from the
// grid's storage.
type memo struct {
	sync.Mutex
	records     map[digest.Digest]record
	directories map[digest.Digest]*repb.Directory
	// known are, by the weak key of its own instance, the results of
	// observed actions the daemon ran or found, the most recent first:
	// tried before the grid's index, which keeps a dozen of every build
	// of the command and may lose an entry two workers write at once.
	known map[execution.Digest][]known
	// references are, by where each is kept, the references of the
	// results an index listed that the daemon asked the grid for: the
	// record each names is held to the root before the grid is asked for
	// the result again (Grid.observed). A grid that keeps another result
	// there since is asked for it only where the one read holds; one not
	// asked for is run, which is always right.
	references map[at]referenced
}

// referenced is a result's reference to its record, as the daemon keeps
// it: the record's digest and the weak key it names, each a digest.
type referenced struct {
	record digest.Digest
	weak   execution.Digest
}

// known is a result of an observed action the daemon ran or found: the
// instance it is kept under, that instance's weak key of the action, its
// exact key, and the record of what it touched, by which it is held to a
// root without asking the grid for it.
type known struct {
	instance string
	weak     execution.Digest
	key      digest.Digest
	record   digest.Digest
}

// at is where a result is kept: its instance and exact key.
type at struct {
	instance string
	key      digest.Digest
}

// knows has the daemon know a result of an observed action, of the weak
// key own of its own instance, in front of those it knew of it: no more
// than execution.ObservedAtMost of each.
func (g *Grid) knows(own execution.Digest, result known) {
	g.memo.Lock()
	defer g.memo.Unlock()
	listed := []known{result}
	for _, each := range g.memo.known[own] {
		if each != result && len(listed) < execution.ObservedAtMost {
			listed = append(listed, each)
		}
	}
	keep(&g.memo.known, own, listed)
}

// observationKey groups candidates in this daemon. The grid's weak key
// omits salt, so embedded runs use the prepared host action instead.
// Only the input root may differ, subject to the record checks below.
func (g *Grid) observationKey(action execution.Action, request *repb.Action, overlaps bool) (execution.Digest, error) {
	if action.Changes {
		return execution.Digest{}, nil
	}
	if g.local == nil {
		return execution.WeakDigest(g.wireAction(action), g.client.InstanceName, execution.ObserveVersion)
	}
	// An unread input under an output may be returned unchanged. Its
	// later removal would be invisible in the record.
	if overlaps || len(request.GetSalt()) == 0 || request.GetDoNotCache() {
		return execution.Digest{}, nil
	}
	group := proto.Clone(request).(*repb.Action)
	group.InputRootDigest = nil
	key, err := digest.NewFromMessage(group)
	return execution.Digest{Hash: key.Hash, Size: key.Size}, err
}

// The worker omits the weak key for salted actions.
func (k known) reference() *inputrootaccess.RecordReference {
	r := &inputrootaccess.RecordReference{RecordDigest: k.record.ToProto()}
	if k.weak.Hash != "" {
		r.WeakKeyDigest = &repb.Digest{Hash: k.weak.Hash, SizeBytes: k.weak.Size}
	}
	return r
}

func (g *Grid) found(action execution.Action, own execution.Digest, result known, done *repb.ActionResult, seen *execution.Observation) {
	if own.Hash == "" || seen == nil {
		return
	}
	if g.local == nil {
		result.weak = own
		if result.instance != g.client.InstanceName {
			var err error
			if result.weak, err = execution.WeakDigest(g.wireAction(action), result.instance, execution.ObserveVersion); err != nil {
				return
			}
		}
	}
	if setup := g.setupPath(action); setup != "" {
		if _, read := seen.Files[setup]; !read {
			return
		}
	}
	reference := &inputrootaccess.RecordReference{}
	if !successfulRecord(done, reference) {
		return
	}
	record, sound := digestOf(reference.GetRecordDigest())
	result.record = record
	if sound && proto.Equal(reference, result.reference()) {
		g.knows(own, result)
	}
}

// knownOf are the results of observed actions of the weak key own the
// daemon knows, the most recent first.
func (g *Grid) knownOf(own execution.Digest) []known {
	g.memo.Lock()
	defer g.memo.Unlock()
	return slices.Clone(g.memo.known[own])
}

// referenceAt is the reference of the result kept at where that the
// daemon read, or nil where it read none.
func (g *Grid) referenceAt(where at) *inputrootaccess.RecordReference {
	g.memo.Lock()
	kept, read := g.memo.references[where]
	g.memo.Unlock()
	if !read {
		return nil
	}
	return &inputrootaccess.RecordReference{RecordDigest: kept.record.ToProto(), WeakKeyDigest: &repb.Digest{Hash: kept.weak.Hash, SizeBytes: kept.weak.Size}}
}

// remember keeps the reference of a result read of where, where it holds
// one whose digests are sound: those alone, and nothing else it says.
func (g *Grid) remember(where at, done *repb.ActionResult) {
	reference := &inputrootaccess.RecordReference{}
	if !successfulRecord(done, reference) {
		return
	}
	record, sound := digestOf(reference.GetRecordDigest())
	weak, named := digestOf(reference.GetWeakKeyDigest())
	if !sound || !named {
		return
	}
	g.memo.Lock()
	defer g.memo.Unlock()
	keep(&g.memo.references, where, referenced{record: record, weak: execution.Digest{Hash: weak.Hash, Size: weak.Size}})
}

// keep keeps a thing in one of a memo's maps, its lock held: one that is
// full is let go of whole first.
func keep[K comparable, V any](kept *map[K]V, key K, value V) {
	if *kept == nil || len(*kept) >= remembered {
		*kept = make(map[K]V)
	}
	(*kept)[key] = value
}

// batchedAtMost is the most of the records an index names that are
// read in one request, where the grid says no less: well within what
// gRPC carries by default. A record larger is read alone when it is
// held to a root.
const batchedAtMost = 1 << 20

// prefetch reads the records the first execution.ObservedAtMost results of
// an index name that the daemon does not keep, as few requests as fit
// what the grid says a batch carries, so that each is held to the root
// without a request of its own: a dozen records read one by one cost a
// miss more than everything else it asks of the grid. Only these reads
// are batched, never what is sent: what the grid does not give, or a
// batch it refuses, is read alone when it is needed (recorded), which
// is always right.
func (g *Grid) prefetch(ctx context.Context, listed []*repb.Digest) {
	most := int64(batchedAtMost)
	if g.batchAtMost > 0 && g.batchAtMost < most {
		most = g.batchAtMost
	}
	var batches [][]*repb.Digest
	var batch []*repb.Digest
	var size int64
	seen := map[digest.Digest]bool{}
	g.memo.Lock()
	for n, each := range listed {
		if n >= execution.ObservedAtMost {
			break
		}
		at, sound := digestOf(each)
		if !sound || at.Size > most || seen[at] {
			continue
		}
		if _, read := g.memo.records[at]; read {
			continue
		}
		seen[at] = true
		if size+at.Size > most {
			batches, batch, size = append(batches, batch), nil, 0
		}
		batch, size = append(batch, at.ToProto()), size+at.Size
	}
	g.memo.Unlock()
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	if len(seen) < 2 {
		return
	}
	for _, digests := range batches {
		answer, err := g.client.BatchReadBlobs(ctx, &repb.BatchReadBlobsRequest{InstanceName: g.client.InstanceName, Digests: digests})
		if err != nil {
			return
		}
		for _, each := range answer.GetResponses() {
			at, sound := digestOf(each.GetDigest())
			content := each.GetData()
			if !sound || each.GetStatus().GetCode() != 0 || int64(len(content)) != at.Size || digest.NewFromBlob(content) != at {
				continue
			}
			read := &inputrootaccess.Record{}
			if err := proto.Unmarshal(content, read); err != nil {
				continue
			}
			kept := parsed(read)
			g.memo.Lock()
			keep(&g.memo.records, at, kept)
			g.memo.Unlock()
		}
	}
}

// record is a record as it is held to a root: what it says was
// touched, and as a tree (seen), or why it is not believed.
type record struct {
	observation execution.Observation
	seen        *execution.Seen
	refused     error
}

// recorded is the record a result references, read from the grid's
// storage once for the daemon's life (memo): false where the result
// holds no reference, or one of a record too large to be believed; an
// error where the grid's storage does not give it, as one it let go of.
func (g *Grid) recorded(ctx context.Context, reference *inputrootaccess.RecordReference) (record, bool, error) {
	at, sound := digestOf(reference.GetRecordDigest())
	if !sound || at.Size > recordAtMost {
		return record{}, false, nil
	}
	g.memo.Lock()
	kept, read := g.memo.records[at]
	g.memo.Unlock()
	if read {
		return kept, true, nil
	}
	got := &inputrootaccess.Record{}
	if _, err := g.client.ReadProto(ctx, at, got); err != nil {
		return record{}, false, err
	}
	kept = parsed(got)
	g.memo.Lock()
	keep(&g.memo.records, at, kept)
	g.memo.Unlock()
	return kept, true, nil
}

// observed is a result kept of an action of the observed action's weak
// key, in its own instance and then each it reads, among the first
// execution.ObservedAtMost of each, whose record holds of what is staged for
// it now (root, of which blobs are the directories made for it) and
// whose files the grid holds under the daemon's own instance; nil where
// none does. Running the action is always right: what an instance
// answers other than a result, and a record that cannot be read or is
// not believed, is taken for nothing kept.
func (g *Grid) observed(ctx context.Context, action execution.Action, own execution.Digest, root digest.Digest, blobs []*uploadinfo.Entry) (*repb.ActionResult, known, error) {
	program, directory := ranBy(action)
	staged := &stagedRoot{grid: g, ctx: ctx, made: inputBlobs(blobs), setup: g.setupPath(action)}
	// What the daemon ran or found of the weak key is tried first, and
	// not again from an index.
	tried := 0
	seen := map[at]bool{}
	whole := func(done *repb.ActionResult) (*repb.ActionResult, error) {
		if agrees, err := g.agrees(ctx, action, done, root, staged); err != nil || !agrees {
			return nil, ctx.Err()
		}
		if whole, err := g.held(ctx, done, staged.tree); err == nil && whole {
			trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
			return done, nil
		}
		return nil, ctx.Err()
	}
	try := func(candidate known) (*repb.ActionResult, error) {
		where := at{candidate.instance, candidate.key}
		seen[where] = true
		tried++
		// A result read before, or one whose record its index names, is
		// asked for only where what it touched holds of the root: the
		// grid answers a result slowly, checking it holds every file it
		// names first. The result asked for is held to its own record
		// all the same.
		reference := g.referenceAt(where)
		if reference == nil && candidate.record != (digest.Digest{}) {
			reference = candidate.reference()
		}
		if reference != nil {
			if holds, err := g.holdsRecord(ctx, reference, candidate.weak, root, staged, program, directory); err != nil || !holds {
				return nil, ctx.Err()
			}
		}
		done, err := once(ctx, g.client, candidate.instance, candidate.key.ToProto())
		if err != nil {
			return nil, ctx.Err()
		}
		g.remember(where, done)
		if holds, err := g.holdsOf(ctx, done, candidate.weak, root, staged, program, directory); err != nil || !holds {
			return nil, ctx.Err()
		}
		return whole(done)
	}
	// A result the daemon knows is held to the root by its record, which
	// the daemon keeps: the grid is asked for it only where it holds,
	// and it is that result only where the grid keeps it by that record.
	for _, candidate := range g.knownOf(own) {
		seen[at{candidate.instance, candidate.key}] = true
		tried++
		reference := candidate.reference()
		if holds, err := g.holdsRecord(ctx, reference, candidate.weak, root, staged, program, directory); err != nil || !holds {
			if ctx.Err() != nil {
				return nil, known{}, ctx.Err()
			}
			continue
		}
		done, err := once(ctx, g.client, candidate.instance, candidate.key.ToProto())
		if err != nil {
			continue
		}
		kept := &inputrootaccess.RecordReference{}
		if !successfulRecord(done, kept) || !proto.Equal(kept, reference) {
			continue
		}
		if done, err := whole(done); done != nil || err != nil {
			return done, candidate, err
		}
	}
	if g.local != nil {
		return nil, known{}, ctx.Err()
	}
	// Each instance read is tried for its own first dozen: what is stale
	// in one starves no other.
	instances := append([]string{g.client.InstanceName}, g.reads...)
	for i, instance := range instances {
		weak, err := execution.WeakDigest(g.wireAction(action), instance, execution.ObserveVersion)
		if err != nil {
			return nil, known{}, nil
		}
		found, err := once(ctx, g.client, instance, &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size})
		if err != nil {
			if i > 0 {
				g.missed(ctx, i, err)
			}
			if ctx.Err() != nil {
				return nil, known{}, ctx.Err()
			}
			continue
		}
		index := &inputrootaccess.WeakIndex{}
		if !auxiliary(found, indexType, index) {
			continue
		}
		// The record of each result, where the index names one beside
		// it: an index that names fewer records than results names
		// none, as one a worker that did not say records wrote.
		records := index.GetRecordDigests()
		if len(records) != len(index.GetActionDigests()) {
			records = nil
		}
		if records != nil {
			g.prefetch(ctx, records)
		}
		for n, listed := range index.GetActionDigests() {
			if n >= execution.ObservedAtMost {
				break
			}
			key, sound := digestOf(listed)
			candidate := known{instance: instance, weak: weak, key: key}
			if records != nil {
				if record, named := digestOf(records[n]); named {
					candidate.record = record
				}
			}
			if sound && !seen[at{instance, key}] {
				if done, err := try(candidate); done != nil || err != nil {
					return done, candidate, err
				}
			}
		}
	}
	trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
	return nil, known{}, nil
}

// auxiliary reads the message of a type a result holds among its
// auxiliary metadata, and says whether it holds one.
// Only successful commands can supply a reusable input record, even
// when another cache writer stores failures with execution metadata.
func successfulRecord(done *repb.ActionResult, into *inputrootaccess.RecordReference) bool {
	return done.GetExitCode() == 0 && auxiliary(done, referenceType, into)
}

func auxiliary(done *repb.ActionResult, kind string, into proto.Message) bool {
	for _, each := range done.GetExecutionMetadata().GetAuxiliaryMetadata() {
		if each.GetTypeUrl() == kind {
			return proto.Unmarshal(each.GetValue(), into) == nil
		}
	}
	return false
}

// holdsOf is whether the record a result kept of an observed action, of
// the weak key it was found by, holds of the root staged for it now, and
// saw the directory it ran in and the program it ran (saw).
func (g *Grid) holdsOf(ctx context.Context, done *repb.ActionResult, weak execution.Digest, root digest.Digest, staged *stagedRoot, program, directory string) (bool, error) {
	reference := &inputrootaccess.RecordReference{}
	if !successfulRecord(done, reference) {
		return false, nil
	}
	return g.holdsRecord(ctx, reference, weak, root, staged, program, directory)
}

// holdsRecord is whether the record a reference names, of the weak key
// it was found by, holds of the root staged now, as holdsOf says: read
// from the grid's storage only where the daemon does not keep it.
func (g *Grid) holdsRecord(ctx context.Context, reference *inputrootaccess.RecordReference, weak execution.Digest, root digest.Digest, staged *stagedRoot, program, directory string) (bool, error) {
	// Found by another weak key than its own, it is not this action's.
	if said := reference.GetWeakKeyDigest(); said.GetHash() != weak.Hash || said.GetSizeBytes() != weak.Size {
		return false, nil
	}
	kept, top, err := g.recordOver(ctx, reference, root, staged)
	if err != nil || top == nil {
		return false, err
	}
	if saw, err := saw(kept.observation, top, program, directory); err != nil || !saw {
		return false, err
	}
	return kept.seen.Holds(top)
}

// recordOver is the record a reference names, believed, and the root
// staged now it is held to; a nil root where there is no such record.
func (g *Grid) recordOver(ctx context.Context, reference *inputrootaccess.RecordReference, root digest.Digest, staged *stagedRoot) (record, execution.Staged, error) {
	kept, found, err := g.recorded(ctx, reference)
	if err != nil || !found || kept.refused != nil {
		return record{}, nil, err
	}
	// Check both the index's record and the result's own record. A name
	// or metadata lookup alone cannot establish the command environment.
	if _, read := kept.observation.Files[staged.setup]; staged.setup != "" && !read {
		return record{}, nil, nil
	}
	top, err := staged.directory(root)
	return kept, top, err
}

// The worker creates missing output parents before the command starts.
// A lookup under such a directory cannot observe an input that appears
// there later. Require evidence for every parent now in the input tree.
func recordedOutputParents(action execution.Action, seen execution.Observation, top execution.Staged) (bool, error) {
	for _, output := range action.Outputs {
		at := path.Join(action.WorkingDirectory, output)
		for parent := path.Dir(at); parent != "." && parent != "/"; parent = path.Dir(parent) {
			thing, _, found, err := stagedAt(top, parent)
			if err != nil {
				return false, err
			}
			if found && (thing.Kind != execution.Directory || !slices.Contains(seen.Directories, parent)) {
				return false, nil
			}
		}
	}
	return true, nil
}

// agrees is whether a result found by an action's weak key left at its
// outputs what is staged there now, for an action that leaves something
// staged for it (execution.Action.LeavesStaged): the worker brings back what
// is at an output whether or not the action read it, so a file there the
// record does not name, as read or as a link followed, is what was
// staged for the action the result is of, unread. Each such file staged
// now is in the result as it is staged, or the result is not this
// action's. What the record names is held by the record (Holds), which
// holds no name it found absent where one is staged. What is staged
// beneath the outputs is gathered once for every candidate, and each
// tree a result left is read once for this and for held.
func (g *Grid) agrees(ctx context.Context, action execution.Action, done *repb.ActionResult, root digest.Digest, staged *stagedRoot) (bool, error) {
	if len(action.Outputs) == 0 {
		return true, nil
	}
	reference := &inputrootaccess.RecordReference{}
	if !successfulRecord(done, reference) {
		return false, nil
	}
	kept, top, err := g.recordOver(ctx, reference, root, staged)
	if err != nil || top == nil {
		return false, err
	}
	if ok, err := recordedOutputParents(action, kept.observation, top); err != nil || !ok {
		return false, err
	}
	if !action.LeavesStaged() {
		return true, nil
	}
	there, err := staged.beneath(action, top)
	if err != nil {
		return false, err
	}
	left, err := staged.left(action.WorkingDirectory, done)
	if err != nil || left == nil {
		return false, err
	}
	return agreesWith(kept.observation, there, left), nil
}

// agreesWith is whether a result left (left) each file and link staged
// beneath an action's outputs (there) that what it was seen to touch
// does not name, as it is staged.
func agreesWith(seen execution.Observation, there, left map[string]execution.Thing) bool {
	for at, thing := range there {
		if _, read := seen.Files[at]; read {
			continue
		}
		if _, followed := seen.Links[at]; followed {
			continue
		}
		if got, is := left[at]; !is || got != thing {
			return false
		}
	}
	return true
}

// beneath is each file and link staged at an action's outputs, or
// beneath one, by its path from the root, gathered once for the lookup.
func (s *stagedRoot) beneath(action execution.Action, top execution.Staged) (map[string]execution.Thing, error) {
	if s.there != nil {
		return s.there, nil
	}
	there := map[string]execution.Thing{}
	for _, output := range action.Outputs {
		if err := stagedBeneath(top, path.Join(action.WorkingDirectory, output), there); err != nil {
			return nil, err
		}
	}
	s.there = there
	return there, nil
}

// stagedBeneath gathers each file and link a root staged holds at a path,
// or beneath it where it is a directory, by its path from the root.
func stagedBeneath(top execution.Staged, at string, into map[string]execution.Thing) error {
	if at == "." {
		return stagedWithin(top, "", into)
	}
	thing, below, there, err := stagedAt(top, at)
	switch {
	case err != nil || !there:
		return err
	case thing.Kind == execution.Directory:
		return stagedWithin(below, at, into)
	}
	into[at] = thing
	return nil
}

// stagedWithin gathers each file and link beneath a staged directory at a
// path ("" the root), by its path from the root.
func stagedWithin(dir execution.Staged, at string, into map[string]execution.Thing) error {
	members, err := dir.Members()
	if err != nil {
		return err
	}
	for _, member := range members {
		thing, below, _, err := dir.Lookup(member.Name)
		if err != nil {
			return err
		}
		if beneath := path.Join(at, member.Name); thing.Kind == execution.Directory {
			if err := stagedWithin(below, beneath, into); err != nil {
				return err
			}
		} else {
			into[beneath] = thing
		}
	}
	return nil
}

// left is each file and link a result left, by its path from the root,
// as a root staged names one; nil where a directory it left cannot be
// read whole, which is taken for nothing kept.
func (s *stagedRoot) left(directory string, done *repb.ActionResult) (map[string]execution.Thing, error) {
	left := map[string]execution.Thing{}
	for _, file := range done.GetOutputFiles() {
		left[path.Join(directory, file.GetPath())] = execution.Thing{Kind: execution.File, Entry: execution.Entry{
			Digest: execution.Digest{Hash: file.GetDigest().GetHash(), Size: file.GetDigest().GetSizeBytes()}, Executable: file.GetIsExecutable()}}
	}
	for _, links := range [][]*repb.OutputSymlink{done.GetOutputSymlinks(), done.GetOutputFileSymlinks(), done.GetOutputDirectorySymlinks()} {
		for _, link := range links {
			left[path.Join(directory, link.GetPath())] = execution.Thing{Kind: execution.Link, Target: target(link.GetTarget())}
		}
	}
	for _, output := range done.GetOutputDirectories() {
		at, sound := digestOf(output.GetTreeDigest())
		if !sound {
			return nil, nil
		}
		tree, found, err := s.tree(s.ctx, at)
		if err != nil || !found {
			return nil, err
		}
		if !leftOf(tree, path.Join(directory, output.GetPath()), left) {
			return nil, nil
		}
	}
	return left, nil
}

// leftOf gathers each file and link of a tree a result left, at a path
// from the root; false where it names a directory the tree does not hold.
func leftOf(tree *repb.Tree, at string, into map[string]execution.Thing) bool {
	children := make(map[digest.Digest]*repb.Directory, len(tree.GetChildren()))
	for _, child := range tree.GetChildren() {
		named, err := digest.NewFromMessage(child)
		if err != nil {
			return false
		}
		children[named] = child
	}
	return leftWithin(tree.GetRoot(), at, children, into)
}

// leftWithin gathers each file and link of a directory a result left, at
// a path from the root; false where it names a directory its tree does
// not hold.
func leftWithin(dir *repb.Directory, at string, children map[digest.Digest]*repb.Directory, into map[string]execution.Thing) bool {
	for _, file := range dir.GetFiles() {
		into[path.Join(at, file.GetName())] = execution.Thing{Kind: execution.File, Entry: execution.Entry{
			Digest: execution.Digest{Hash: file.GetDigest().GetHash(), Size: file.GetDigest().GetSizeBytes()}, Executable: file.GetIsExecutable()}}
	}
	for _, link := range dir.GetSymlinks() {
		into[path.Join(at, link.GetName())] = execution.Thing{Kind: execution.Link, Target: target(link.GetTarget())}
	}
	for _, node := range dir.GetDirectories() {
		named, sound := digestOf(node.GetDigest())
		child, held := children[named]
		if !sound || !held || !leftWithin(child, path.Join(at, node.GetName()), children, into) {
			return false
		}
	}
	return true
}

// ranBy is where an observed action's command runs, and the program it
// runs where the command names it by a path beneath the root, each
// relative to the root: "" where it runs in the root itself, or names
// its program by no such path (a name its PATH finds, or a path of the
// system's). The program is the command the confiner its runner starts is told to
// run, where the confiner runs it: a path with a slash in it is found
// from where the command runs, and one beneath the root the action is
// held to is beneath the root.
func ranBy(action execution.Action) (program, directory string) {
	directory = path.Clean("/" + action.WorkingDirectory)[1:]
	command := action.Arguments
	if len(command) == 0 {
		return "", directory
	}
	word := command[0]
	root := action.Platform[execution.FixedRootProperty]
	switch {
	case root != "" && strings.HasPrefix(word, root+"/"):
		program = path.Clean(strings.TrimPrefix(word, root+"/"))
	case path.IsAbs(word) || !strings.Contains(word, "/"):
		return "", directory
	default:
		program = path.Join(directory, word)
	}
	if program == "." || !plainPath(program) {
		return "", directory
	}
	return program, directory
}

// saw is whether a record looked up what the action's command could not
// have run without, where the root staged now holds it: the directory it
// ran in, a directory, and its program, a file or a link that leads to
// one. One that did not saw less than the action did, as a recorder that
// missed what it ran, and is not believed. What the root does not hold
// now the worker made, or found elsewhere, and is not looked for.
func saw(seen execution.Observation, top execution.Staged, program, directory string) (bool, error) {
	if directory != "" {
		thing, _, there, err := stagedAt(top, directory)
		if err != nil {
			return false, err
		}
		if there && thing.Kind == execution.Directory && !slices.Contains(seen.Directories, directory) {
			return false, nil
		}
	}
	if program != "" {
		_, _, there, err := stagedAt(top, program)
		if err != nil {
			return false, err
		}
		_, file := seen.Files[program]
		_, link := seen.Links[program]
		if there && !file && !link {
			return false, nil
		}
	}
	return true, nil
}

// stagedAt is what a root staged holds at a path beneath it, and the
// directory where that is one, each directory on the way looked up;
// false where it holds nothing there.
func stagedAt(top execution.Staged, at string) (execution.Thing, execution.Staged, bool, error) {
	dir := top
	names := strings.Split(at, "/")
	for i, name := range names {
		thing, below, found, err := dir.Lookup(name)
		if err != nil || !found {
			return execution.Thing{}, nil, false, err
		}
		if i == len(names)-1 {
			return thing, below, true, nil
		}
		if below == nil {
			return execution.Thing{}, nil, false, nil
		}
		dir = below
	}
	return execution.Thing{}, nil, false, nil
}

// observation is what the record an answer of an observed action holds
// says the action touched, read through the memo: nil where the answer
// holds no reference, the grid's storage does not give the record, or
// it is not believed. What was run and where are the command's, and are
// not the record's to say.
func (g *Grid) observation(ctx context.Context, done *repb.ActionResult) *execution.Observation {
	reference := &inputrootaccess.RecordReference{}
	if !successfulRecord(done, reference) {
		return nil
	}
	kept, found, err := g.recorded(ctx, reference)
	if err != nil || !found || kept.refused != nil {
		return nil
	}
	observation := kept.observation
	return &observation
}

// parsed is a record read as what was seen, or why it is not believed.
func parsed(read *inputrootaccess.Record) record {
	observation, err := Observed(read)
	if err != nil {
		return record{refused: err}
	}
	return record{observation: observation, seen: observation.Seen()}
}

// Observed is what a record says an observed action touched, strictly:
// what an input root cannot hold, a path that leaves the root and a file
// of no digest are errors. What it ran, where, and what recorded it are
// not the record's to say, and are left out.
func Observed(read *inputrootaccess.Record) (execution.Observation, error) {
	out := execution.Observation{
		ExactOnly:                     read.GetExactOnly(),
		BuildDirectoryOutputsConfined: read.GetBuildDirectoryOutputsConfined(),
		Files:                         map[string]execution.Entry{},
		Links:                         map[string]string{},
		Listings:                      map[string][]execution.Member{},
	}
	// A directory can be both looked up and listed, once each. Reject
	// duplicates before a later observation overwrites an earlier one.
	looked := make(map[string]bool, len(read.GetLookups()))
	for n, lookup := range read.GetLookups() {
		at := lookup.GetPath()
		if !plainPath(at) {
			return execution.Observation{}, fmt.Errorf("the record's lookup %d names no plain path of the root", n+1)
		}
		if at == "" && lookup.GetDirectory() == nil {
			return execution.Observation{}, fmt.Errorf("the record's input root must be a directory")
		}
		if looked[at] {
			return execution.Observation{}, fmt.Errorf("the record repeats the lookup of %q", at)
		}
		looked[at] = true
		switch result := lookup.GetResult().(type) {
		case *inputrootaccess.Lookup_File_:
			file, sound := digestOf(result.File.GetDigest())
			if !sound {
				return execution.Observation{}, fmt.Errorf("the record's lookup %d is of a file of no digest", n+1)
			}
			files := out.Files
			if result.File.GetMetadataOnly() {
				if out.Metadata == nil {
					out.Metadata = map[string]execution.Entry{}
				}
				files = out.Metadata
			}
			files[at] = execution.Entry{Digest: execution.Digest{Hash: file.Hash, Size: file.Size}, Executable: result.File.GetIsExecutable()}
		case *inputrootaccess.Lookup_Directory:
			out.Directories = append(out.Directories, at)
		case *inputrootaccess.Lookup_Symlink_:
			out.Links[at] = result.Symlink.GetTarget()
		case *inputrootaccess.Lookup_Absent:
			out.Absent = append(out.Absent, at)
		default:
			return execution.Observation{}, fmt.Errorf("the record's lookup %d found what an input root cannot hold", n+1)
		}
	}
	for n, listing := range read.GetListings() {
		if !plainPath(listing.GetPath()) {
			return execution.Observation{}, fmt.Errorf("the record's listing %d names no plain path of the root", n+1)
		}
		if _, repeated := out.Listings[listing.GetPath()]; repeated {
			return execution.Observation{}, fmt.Errorf("the record repeats the listing of %q", listing.GetPath())
		}
		names := make(directoryNames, len(listing.GetEntries()))
		members := make([]execution.Member, 0, len(listing.GetEntries()))
		for _, entry := range listing.GetEntries() {
			if err := names.add(entry.GetName()); err != nil {
				return execution.Observation{}, fmt.Errorf("the record's listing %d: %w", n+1, err)
			}
			kind, known := kinds[entry.GetType()]
			if !known {
				return execution.Observation{}, fmt.Errorf("the record's listing %d holds what an input root cannot", n+1)
			}
			members = append(members, execution.Member{Name: entry.GetName(), Kind: kind})
		}
		out.Listings[listing.GetPath()] = members
	}
	return out, nil
}

// kinds are the kinds of thing a listing names that an input root holds.
var kinds = map[inputrootaccess.Listing_Type]execution.Kind{
	inputrootaccess.Listing_FILE:      execution.File,
	inputrootaccess.Listing_DIRECTORY: execution.Directory,
	inputrootaccess.Listing_SYMLINK:   execution.Link,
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
	setup string
	grid  *Grid
	ctx   context.Context
	made  map[digest.Digest]*uploadinfo.Entry
	// there is what is staged beneath the action's outputs, gathered
	// once (beneath); trees, each tree a result found left, read once.
	there map[string]execution.Thing
	trees map[digest.Digest]*repb.Tree
}

// tree is a tree a result left, read once for the lookup; false where
// the grid no longer holds it.
func (s *stagedRoot) tree(ctx context.Context, at digest.Digest) (*repb.Tree, bool, error) {
	if tree, read := s.trees[at]; read {
		return tree, true, nil
	}
	tree, found, err := s.grid.tree(ctx, at)
	if found {
		if s.trees == nil {
			s.trees = map[digest.Digest]*repb.Tree{}
		}
		s.trees[at] = tree
	}
	return tree, found, err
}

func inputBlobs(blobs []*uploadinfo.Entry) map[digest.Digest]*uploadinfo.Entry {
	// File-backed entries can outnumber the directories by several orders
	// of magnitude. Reserve space only for the entries we index.
	n := 0
	for _, blob := range blobs {
		if blob.IsBlob() {
			n++
		}
	}
	index := make(map[digest.Digest]*uploadinfo.Entry, n)
	for _, blob := range blobs {
		if blob.IsBlob() {
			index[blob.Digest] = blob
		}
	}
	return index
}

// directory is the directory of a digest, as execution.Staged.
func (s *stagedRoot) directory(at digest.Digest) (execution.Staged, error) {
	if blob, made := s.made[at]; made {
		read := &repb.Directory{}
		if err := proto.Unmarshal(blob.Contents, read); err != nil {
			return nil, err
		}
		return &stagedDirectory{root: s, read: read}, nil
	}
	if s.grid == nil {
		return nil, execution.ErrNotKept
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
	return &stagedDirectory{root: s, read: read}, nil
}

// stagedDirectory is a directory of a root staged for an action.
type stagedDirectory struct {
	root *stagedRoot
	read *repb.Directory
}

// Lookup implements execution.Staged: a directory lists each kind of thing
// sorted by name.
func (d *stagedDirectory) Lookup(name string) (execution.Thing, execution.Staged, bool, error) {
	if i, found := slices.BinarySearchFunc(d.read.GetFiles(), name, func(f *repb.FileNode, n string) int { return strings.Compare(f.GetName(), n) }); found {
		file := d.read.GetFiles()[i]
		return execution.Thing{Kind: execution.File, Entry: execution.Entry{Digest: execution.Digest{Hash: file.GetDigest().GetHash(), Size: file.GetDigest().GetSizeBytes()}, Executable: file.GetIsExecutable()}}, nil, true, nil
	}
	if i, found := slices.BinarySearchFunc(d.read.GetSymlinks(), name, func(l *repb.SymlinkNode, n string) int { return strings.Compare(l.GetName(), n) }); found {
		return execution.Thing{Kind: execution.Link, Target: target(d.read.GetSymlinks()[i].GetTarget())}, nil, true, nil
	}
	if i, found := slices.BinarySearchFunc(d.read.GetDirectories(), name, func(c *repb.DirectoryNode, n string) int { return strings.Compare(c.GetName(), n) }); found {
		at, err := digest.NewFromProto(d.read.GetDirectories()[i].GetDigest())
		if err != nil {
			return execution.Thing{}, nil, false, err
		}
		below, err := d.root.directory(at)
		if err != nil {
			return execution.Thing{}, nil, false, err
		}
		return execution.Thing{Kind: execution.Directory}, below, true, nil
	}
	return execution.Thing{}, nil, false, nil
}

// Members implements execution.Staged.
func (d *stagedDirectory) Members() ([]execution.Member, error) {
	out := make([]execution.Member, 0, len(d.read.GetFiles())+len(d.read.GetDirectories())+len(d.read.GetSymlinks()))
	for _, file := range d.read.GetFiles() {
		out = append(out, execution.Member{Name: file.GetName(), Kind: execution.File})
	}
	for _, child := range d.read.GetDirectories() {
		out = append(out, execution.Member{Name: child.GetName(), Kind: execution.Directory})
	}
	for _, link := range d.read.GetSymlinks() {
		out = append(out, execution.Member{Name: link.GetName(), Kind: execution.Link})
	}
	slices.SortFunc(out, func(a, b execution.Member) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// target is a link's target as the worker records it, so that one
// staged is held to one recorded alike: as Buildbarn's path resolver
// writes a path it was given (bb-storage's path.Resolve into a Builder
// joined to path.VoidScopeWalker, then GetUNIXString), which
// InputRootAccessRecorder does of every link it records. Empty names
// and "." are dropped, ".." is kept but at the top of a path from the
// top, where it is dropped; a path that ends in a name and then a slash
// or "." keeps a slash; and a path of nothing is ".", or "/" from the
// top.
func target(raw string) string {
	top := strings.HasPrefix(raw, "/")
	var names []string
	trailing := false
	for _, name := range strings.Split(raw, "/") {
		switch name {
		case "", ".":
			trailing = true
		case "..":
			trailing = false
			if top && len(names) == 0 {
				continue
			}
			names = append(names, name)
		default:
			trailing = false
			names = append(names, name)
		}
	}
	out := strings.Join(names, "/")
	switch {
	case top:
		out = "/" + out
	case out == "":
		return "."
	}
	if trailing && len(names) > 0 && names[len(names)-1] != ".." {
		out += "/"
	}
	return out
}

// changesType is the type of a reference to what an action that
// generates source in place changed, as auxiliary metadata names it.
var changesType = "type.googleapis.com/" + string((&inputrootaccess.ChangesReference{}).ProtoReflect().Descriptor().FullName())

// changed is what an answer of an action that generates source in place
// says the action changed of its root, as the worker that ran it kept it
// (doc/input_root_changes.md, bb-remote-execution at frontseat/changes):
// a ChangesReference among its auxiliary metadata names, by digest, the
// Changes the grid's storage holds. False where the answer holds none,
// the grid no longer holds it or a file it wrote, or it is not believed:
// a path that leaves the root or is said twice or out of order, a file by
// no digest, a change that says nothing. The action is then run.
func (g *Grid) changed(ctx context.Context, done *repb.ActionResult) ([]execution.Change, bool, error) {
	reference := &inputrootaccess.ChangesReference{}
	if !auxiliary(done, changesType, reference) {
		return nil, false, nil
	}
	at, sound := digestOf(reference.GetChangesDigest())
	if !sound || at.Size > recordAtMost {
		return nil, false, nil
	}
	read := &inputrootaccess.Changes{}
	if _, err := g.client.ReadProto(ctx, at, read); err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	changes, err := Changed(read)
	if err != nil {
		return nil, false, nil
	}
	var named []*repb.Digest
	for _, change := range read.GetChanges() {
		if written := change.GetWritten(); written != nil {
			named = append(named, written.GetDigest())
		}
	}
	if whole, err := g.holds(ctx, named); err != nil || !whole {
		return nil, false, err
	}
	return changes, true, nil
}

// Changed is what a worker's record says an action that generates source
// in place changed, strictly: a path that leaves the root, one said twice
// or out of order, a file of no digest and a change that says nothing are
// errors.
func Changed(read *inputrootaccess.Changes) ([]execution.Change, error) {
	out := make([]execution.Change, 0, len(read.GetChanges()))
	// placed are the paths a file or a link was written at.
	placed := map[string]bool{}
	for n, change := range read.GetChanges() {
		at := change.GetPath()
		if !plainPath(at) || at == "" {
			return nil, fmt.Errorf("the record's change %d names no plain path of the root", n+1)
		}
		if n > 0 && read.GetChanges()[n-1].GetPath() >= at {
			return nil, fmt.Errorf("the record's change %d is out of order or said twice", n+1)
		}
		// What is written or linked at a path is all that is there: no
		// change is beneath it.
		for above := path.Dir(at); above != "."; above = path.Dir(above) {
			if placed[above] {
				return nil, fmt.Errorf("the record's change %d is beneath what another wrote", n+1)
			}
		}
		switch said := change.GetChange().(type) {
		case *inputrootaccess.Change_Written_:
			file, sound := digestOf(said.Written.GetDigest())
			if !sound {
				return nil, fmt.Errorf("the record's change %d is of a file of no digest", n+1)
			}
			out = append(out, execution.Change{Path: at, Effect: execution.FileWritten, File: execution.Entry{Digest: execution.Digest{Hash: file.Hash, Size: file.Size}, Executable: said.Written.GetIsExecutable()}})
			placed[at] = true
		case *inputrootaccess.Change_Symlink_:
			out = append(out, execution.Change{Path: at, Effect: execution.LinkMade, Target: said.Symlink.GetTarget()})
			placed[at] = true
		case *inputrootaccess.Change_Removed:
			out = append(out, execution.Change{Path: at, Effect: execution.PathRemoved})
		default:
			return nil, fmt.Errorf("the record's change %d says nothing of its path", n+1)
		}
	}
	return out, nil
}
