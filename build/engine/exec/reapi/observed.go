package reapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// What an observing worker writes, and the daemon reads (Action.observed
// in the plugin contract), in the grid's action cache:
//
//   - Under an observed action's exact key, its result, as any worker
//     writes one, whose execution metadata holds, among its auxiliary
//     metadata, an Any of the type RecordType whose value is a Digest
//     message (build.bazel.remote.execution.v2.Digest, encoded): the
//     digest of the record of what the worker saw the action touch, which
//     the grid's storage holds.
//   - Under the action's weak key (exec.WeakDigest, for the instance it
//     ran under and the recorder's version), an index: an ActionResult
//     whose output files are the exact keys of the results written of
//     actions of that weak key, each as its digest, in the order they
//     are to be tried (the most recent first); the daemon tries the
//     first exec.ObservedAtMost of every instance it reads together.
//     Their paths say nothing. Each digest names an Action message the
//     grid's storage holds, so a cache that checks a result's files are
//     held keeps the index.
//
// The record is JSON, one object a line: its first line says what
// recorded it and the command, as the worker saw them,
//
//	{"recorder":"v1","program":"<path>","directory":"<path>"}
//
// the directory "." where the action ran at its root, and each other
// line one thing it saw of what was staged for the
// action, by its path relative to the action's root ("" the root
// itself), every path clean, relative and never leaving the root:
//
//	{"path":"<path>","kind":"file","digest":"<hash>/<size>","executable":true}
//	{"path":"<path>","kind":"absent"}
//	{"path":"<path>","kind":"link","target":"<target>"}
//	{"path":"<path>","kind":"directory","digest":"<hash>/<size>"}
//	{"path":"<path>","kind":"directory","members":[{"name":"<name>","kind":"file"}]}
//
// a file read, by its content and whether it may be run; a name looked up
// and not there; a link, by where it led; a directory looked up, by its
// digest as it was staged where the worker gives it; a directory listed,
// by each thing in it, its name and its kind (file, directory or link).
// A record that is not so, a line or a field the daemon does not know
// among it, is not believed, and its action is run.
const RecordType = "type.googleapis.com/frontseat.observe.v1.Record"

// recordAtMost is the most a record is read of: an observation larger is
// not believed.
const recordAtMost = 64 << 20

// remembered is how many of each thing the grid keeps in memory of what
// observed actions it was asked of (Grid.memo): when one is full, it is
// let go of whole.
const remembered = 1 << 14

// memo is what a grid keeps of observed actions for as long as the
// daemon runs, each by digest, so none changes: each record as a tree
// (exec.Seen) or why it is not believed, each verdict of a record held to
// a root, and each directory of a root read from the grid's storage.
type memo struct {
	sync.Mutex
	records     map[digest.Digest]record
	verdicts    map[[2]digest.Digest]bool
	directories map[digest.Digest]*repb.Directory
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
		index, err := once(ctx, g.client, instance, &repb.Digest{Hash: weak.Hash, SizeBytes: weak.Size})
		if err != nil {
			if i > 0 {
				g.missed(ctx, i, err)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		for _, candidate := range index.GetOutputFiles() {
			if tried >= exec.ObservedAtMost {
				break
			}
			tried++
			key, sound := digestOf(candidate.GetDigest())
			if !sound {
				continue
			}
			done, err := once(ctx, g.client, instance, key.ToProto())
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			holds, err := g.holdsOf(ctx, done, root, staged)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			if !holds {
				continue
			}
			whole, err := g.held(ctx, done)
			if err != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil && whole {
				trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
				return done, nil
			}
		}
	}
	trace.SpanFromContext(ctx).AddEvent("grid.observed", trace.WithAttributes(attribute.Int("tried", tried)))
	return nil, nil
}

// holdsOf is whether the record a result kept of an observed action holds
// of the root staged for it now: remembered by the record's digest and
// the root's, which say all of either.
func (g *Grid) holdsOf(ctx context.Context, done *repb.ActionResult, root digest.Digest, staged *stagedRoot) (bool, error) {
	at, found := recordOf(done)
	if !found {
		return false, nil
	}
	g.memo.Lock()
	verdict, known := g.memo.verdicts[[2]digest.Digest{at, root}]
	kept, read := g.memo.records[at]
	g.memo.Unlock()
	if known {
		return verdict, nil
	}
	if !read {
		blob, _, err := g.client.ReadBlob(ctx, at)
		if err != nil {
			return false, err
		}
		kept = parsed(blob)
		g.memo.Lock()
		if len(g.memo.records) >= remembered {
			g.memo.records = nil
		}
		if g.memo.records == nil {
			g.memo.records = map[digest.Digest]record{}
		}
		g.memo.records[at] = kept
		g.memo.Unlock()
	}
	if kept.refused != nil {
		return false, nil
	}
	top, err := staged.directory(root)
	if err != nil {
		return false, err
	}
	holds, err := kept.seen.Holds(top)
	if err != nil {
		return false, err
	}
	g.memo.Lock()
	if len(g.memo.verdicts) >= remembered {
		g.memo.verdicts = nil
	}
	if g.memo.verdicts == nil {
		g.memo.verdicts = map[[2]digest.Digest]bool{}
	}
	g.memo.verdicts[[2]digest.Digest{at, root}] = holds
	g.memo.Unlock()
	return holds, nil
}

// recordOf is the digest of the record a result names (RecordType).
func recordOf(done *repb.ActionResult) (digest.Digest, bool) {
	for _, each := range done.GetExecutionMetadata().GetAuxiliaryMetadata() {
		if each.GetTypeUrl() != RecordType {
			continue
		}
		named := &repb.Digest{}
		if proto.Unmarshal(each.GetValue(), named) != nil {
			return digest.Digest{}, false
		}
		at, sound := digestOf(named)
		return at, sound && at.Size <= recordAtMost
	}
	return digest.Digest{}, false
}

// header is a record's first line.
type header struct {
	Recorder  string `json:"recorder"`
	Program   string `json:"program"`
	Directory string `json:"directory"`
}

// fact is a record's every other line.
type fact struct {
	Path       string   `json:"path"`
	Kind       string   `json:"kind"`
	Digest     string   `json:"digest"`
	Executable bool     `json:"executable"`
	Target     string   `json:"target"`
	Members    []member `json:"members"`
}

type member struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// kinds are the kinds of thing a record names.
var kinds = map[string]exec.Kind{"file": exec.File, "directory": exec.Directory, "link": exec.Link}

// parsed is a record read (RecordType) as what was seen, or why it is not
// believed.
func parsed(blob []byte) record {
	observation, err := Parse(blob)
	if err == nil {
		err = observation.Usable()
	}
	if err != nil {
		return record{refused: err}
	}
	return record{seen: observation.Seen()}
}

// Parse reads a record of what a worker saw an observed action touch,
// written as RecordType says, strictly: anything else is an error.
func Parse(blob []byte) (exec.Observation, error) {
	lines := bufio.NewScanner(bytes.NewReader(blob))
	lines.Buffer(nil, recordAtMost)
	strict := func(line []byte, into any) error {
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			return err
		}
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return errors.New("more than one object on a line")
		}
		return nil
	}
	if !lines.Scan() {
		return exec.Observation{}, errors.New("the record is empty")
	}
	var said header
	if err := strict(lines.Bytes(), &said); err != nil {
		return exec.Observation{}, fmt.Errorf("the record's first line: %w", err)
	}
	out := exec.Observation{Recorder: said.Recorder, Program: said.Program, WorkingDirectory: said.Directory,
		Files: map[string]exec.Entry{}, Links: map[string]string{}, Listings: map[string][]exec.Member{}, Directories: map[string]exec.Digest{}}
	for n := 2; lines.Scan(); n++ {
		var each fact
		if err := strict(lines.Bytes(), &each); err != nil {
			return exec.Observation{}, fmt.Errorf("the record's line %d: %w", n, err)
		}
		if !plainPath(each.Path) {
			return exec.Observation{}, fmt.Errorf("the record's line %d names no plain path of the root", n)
		}
		sound := true
		switch each.Kind {
		case "file":
			var at exec.Digest
			at, sound = digestNamed(each.Digest)
			out.Files[each.Path] = exec.Entry{Digest: at, Executable: each.Executable}
		case "absent":
			out.Absent = append(out.Absent, each.Path)
		case "link":
			sound = each.Target != ""
			out.Links[each.Path] = each.Target
		case "directory":
			if each.Members != nil {
				members := make([]exec.Member, 0, len(each.Members))
				for _, m := range each.Members {
					kind, known := kinds[m.Kind]
					sound = sound && known && m.Name != "" && !strings.ContainsAny(m.Name, "/\x00") && m.Name != "." && m.Name != ".."
					members = append(members, exec.Member{Name: m.Name, Kind: kind})
				}
				out.Listings[each.Path] = members
			}
			var at exec.Digest
			if each.Digest != "" {
				at, sound = digestNamed(each.Digest)
			}
			if _, there := out.Directories[each.Path]; !there || at.Hash != "" {
				out.Directories[each.Path] = at
			}
		default:
			sound = false
		}
		if !sound {
			return exec.Observation{}, fmt.Errorf("the record's line %d is no thing it knows", n)
		}
	}
	if err := lines.Err(); err != nil {
		return exec.Observation{}, err
	}
	if out.WorkingDirectory != "." && !plainPath(out.WorkingDirectory) {
		return exec.Observation{}, errors.New("the record's directory is no plain path of the root")
	}
	return out, nil
}

// plainPath is whether a record's path is one of the root: "" or clean,
// relative and within it.
func plainPath(at string) bool {
	return at == "" || path.Clean(at) == at && at != "." && !path.IsAbs(at) && at != ".." && !strings.HasPrefix(at, "../")
}

// digestNamed is a digest as a record says one, "<hash>/<size>".
func digestNamed(said string) (exec.Digest, bool) {
	hash, size, found := strings.Cut(said, "/")
	n, err := strconv.ParseInt(size, 10, 64)
	at := exec.Digest{Hash: hash, Size: n}
	return at, found && err == nil && n >= 0 && at.Valid()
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
		if len(s.grid.memo.directories) >= remembered {
			s.grid.memo.directories = nil
		}
		if s.grid.memo.directories == nil {
			s.grid.memo.directories = map[digest.Digest]*repb.Directory{}
		}
		s.grid.memo.directories[at] = read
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
