package exec

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/proto"
)

// ObserveProperty is the platform property only workers that see what an
// action touches serve, with the version of what records it
// (ObserveVersion): an observed action carries it, so it is part of what
// the action is and it is sent only to such workers.
const (
	ObserveProperty = "observe"
	ObserveVersion  = "v1"
)

// RootProperty is the platform property that says the one root every
// action on the grid runs at: part of every action's key, so a grid
// whose root changes serves nothing made at another.
const RootProperty = "root"

// HeldRoot is the one root the actions held to one run at on the grid
// (RootProperty): the worker's fixed action directory beneath its slot's
// build directory (/slot/build), which the runner sandbox holds at /slot.
const HeldRoot = "/slot/build/action/root"

// NamesRoot says whether a command's arguments or environments name a
// root (HeldRoot): such an action is held to it, and one that runs where
// no root is fixed is refused.
func NamesRoot(root string, arguments []string, environments ...map[string]string) bool {
	if root == "" {
		return false
	}
	for _, each := range arguments {
		if strings.Contains(each, root) {
			return true
		}
	}
	for _, environment := range environments {
		for _, value := range environment {
			if strings.Contains(value, root) {
				return true
			}
		}
	}
	return false
}

// Entry is a file as an observed action sees it: its content, and
// whether it may be run.
type Entry struct {
	Digest     Digest
	Executable bool
}

// Kind is what a thing in a directory is.
type Kind int

// The kinds of things in a directory.
const (
	File Kind = iota
	Directory
	Link
)

// Member is a thing a listed directory held: its name and its kind.
type Member struct {
	Name string
	Kind Kind
}

// Observation is what the worker saw an observed action touch of what
// was staged for it, as the action began to: each file it read, by what
// it held then; each name it looked for that was not there; each
// directory it listed, by the names in it, sorted, an empty one among
// them; and each link, by where it led. Program and WorkingDirectory are
// the command's program and the directory it ran in, as the worker saw
// them looked up; Recorder is the version of what recorded it. Paths are
// relative to the action's root, the root itself being "". Only a worker
// writes one.
type Observation struct {
	Files    map[string]Entry
	Absent   []string
	Listings map[string][]Member
	Links    map[string]string
	// Directories are the names it looked up that were directories.
	Directories      []string
	Program          string
	WorkingDirectory string
	Recorder         string
}

// Cone is what would be staged for an observed action now: each file by
// what it holds, each link by where it leads, and each empty directory,
// by path relative to the action's root.
type Cone struct {
	Files       map[string]Entry
	Links       map[string]string
	Directories []string
}

// ObservedAtMost is how many observations kept of one weak key are held
// to the cone before a build runs the action: BuildXL's bound on the
// candidates of one weak fingerprint.
const ObservedAtMost = 12

// Usable says whether an observation may be believed at all: one that
// does not hold the command's program and the directory it ran in saw
// less than the action did, and one of another recorder is not read as
// this daemon reads one.
func (o Observation) Usable() error {
	switch {
	case o.Program == "":
		return errors.New("the observation holds no program: it saw less than the action did, and is not believed")
	case o.WorkingDirectory == "":
		return errors.New("the observation holds no directory the action ran in: it saw less than the action did, and is not believed")
	case o.Recorder != ObserveVersion:
		return fmt.Errorf("the observation was recorded by another recorder than %s, which this daemon reads alone", ObserveVersion)
	}
	return nil
}

// Holds is whether what an observed action was seen to touch is the same
// in cone: every file it read holds the same content and may be run as
// it could, every name it found absent is still absent, every directory
// it listed lists the same names, and every link leads where it led.
func (o Observation) Holds(cone Cone) bool {
	holds, err := o.Seen().Holds(cone.Staged())
	return err == nil && holds
}

// Choose is the first of the observations kept under an observed
// action's weak key, in the order they were kept, that is usable and
// holds in cone, among the first ObservedAtMost; false where none does.
func Choose(kept []Observation, cone Cone) (int, bool) {
	staged := cone.Staged()
	for i, each := range kept[:min(len(kept), ObservedAtMost)] {
		if each.Usable() != nil {
			continue
		}
		if holds, err := each.Seen().Holds(staged); err == nil && holds {
			return i, true
		}
	}
	return -1, false
}

// Weak is the key an observed action's observations are kept under: its
// command as the grid holds it (its arguments, environment, working
// directory and outputs), its platform, the grid's instance and the
// version of what recorded them, and nothing of what is staged for it.
// It is said as the grid's digest of it is, hash and size; empty where
// the command cannot be said to the grid.
func Weak(action Action, instance, recorder string) string {
	weak, err := WeakDigest(action, instance, recorder)
	if err != nil {
		return ""
	}
	return weak.Hash + "-" + strconv.FormatInt(weak.Size, 10)
}

// WeakDigest is the digest the grid keeps an observed action's
// observations under (Weak), which its workers write and the daemon
// reads: Buildbarn's weak key of an action whose input root accesses
// were recorded (doc/input_root_access_recording.md, bb-remote-execution
// at frontseat/observe), of the action's command as the grid is sent it
// (Command), by SHA-256, and its platform (PlatformMessage).
func WeakDigest(action Action, instance, recorder string) (Digest, error) {
	command, err := proto.Marshal(action.Command())
	if err != nil {
		return Digest{}, err
	}
	sum := sha256.Sum256(command)
	return weakKey(instance, recorder, "sha256", Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(command))}, action.PlatformMessage()), nil
}

// weakKey is Buildbarn's weak key: the SHA-256 of its preimage, which is
// a zero byte, so that no Action message is it, then each of these, its
// length in bytes before it as an unsigned varint: the key's domain
// (buildbarn.inputrootaccess.WeakKey), the recorder's version, the
// instance, the digest function's name, the command's digest's hash and
// its size in decimal, the number of the platform's properties in
// decimal, and each property's name and value, in the platform's order;
// its size is the preimage's length.
func weakKey(instance, recorder, function string, command Digest, platform *repb.Platform) Digest {
	preimage := []byte{0}
	field := func(value string) {
		preimage = binary.AppendUvarint(preimage, uint64(len(value)))
		preimage = append(preimage, value...)
	}
	field("buildbarn.inputrootaccess.WeakKey")
	field(recorder)
	field(instance)
	field(function)
	field(command.Hash)
	field(strconv.FormatInt(command.Size, 10))
	field(strconv.Itoa(len(platform.GetProperties())))
	for _, property := range platform.GetProperties() {
		field(property.GetName())
		field(property.GetValue())
	}
	sum := sha256.Sum256(preimage)
	return Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(preimage))}
}

// Command is the action's command as the grid is sent it: its arguments,
// its working directory, its outputs sorted and its environment sorted
// by name.
func (a Action) Command() *repb.Command {
	command := &repb.Command{
		Arguments:        a.Arguments,
		WorkingDirectory: a.WorkingDirectory,
		OutputPaths:      append(make([]string, 0, len(a.Outputs)), a.Outputs...),
	}
	sort.Strings(command.OutputPaths)
	if len(a.Environment) > 0 {
		command.EnvironmentVariables = make([]*repb.Command_EnvironmentVariable, 0, len(a.Environment))
		for _, name := range names(a.Environment) {
			command.EnvironmentVariables = append(command.EnvironmentVariables, &repb.Command_EnvironmentVariable{Name: name, Value: a.Environment[name]})
		}
	}
	return command
}

// PlatformMessage is the action's platform as the grid is sent it, its
// properties sorted by name.
func (a Action) PlatformMessage() *repb.Platform {
	platform := &repb.Platform{}
	if len(a.Platform) > 0 {
		platform.Properties = make([]*repb.Platform_Property, 0, len(a.Platform))
		for _, name := range names(a.Platform) {
			platform.Properties = append(platform.Properties, &repb.Platform_Property{Name: name, Value: a.Platform[name]})
		}
	}
	return platform
}

// names is a map's names, sorted.
func names(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for name := range values {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Lookups are where a build looks for an action before it runs it: by
// its exact key, and, for an observed action, among what was seen of
// actions of its weak key. An action a release builds fresh is looked for
// in neither way.
func Lookups(action Action) (exact, observed bool) {
	if action.Fresh {
		return false, false
	}
	return true, action.Observed
}

// ErrNoWorkers is how a grid refuses an action of a platform none of its
// workers serves, as Buildbarn's scheduler refuses the first Execute of
// one, read by its code and not its words.
var ErrNoWorkers = errors.New("the grid has no worker for the action's platform")

// Observable is the refusal a build gives where the grid refused an
// observed action as of a platform no worker serves (ErrNoWorkers): by
// name, never running it unobserved. Any other refusal, and any refusal
// of an action that is not observed, is as it was.
func Observable(action Action, refused error) error {
	if !action.Observed || !errors.Is(refused, ErrNoWorkers) {
		return refused
	}
	return fmt.Errorf("%s is observed, and the grid has no worker that sees what an action touches (%s=%s) for its platform: it is not run unobserved: %w", action.Label, ObserveProperty, ObserveVersion, refused)
}

// Thing is what is at a path of what is staged: its kind, a file's entry
// and a link's target.
type Thing struct {
	Kind   Kind
	Entry  Entry
	Target string
}

// Staged is a directory of what would be staged for an action now, as
// an observation is held to it.
type Staged interface {
	// Digest is the directory's digest as the grid holds it, where it is
	// known.
	Digest() (Digest, bool)
	// Lookup is what the directory holds by a name, and, where that is a
	// directory, the directory; false where it holds nothing by it.
	Lookup(name string) (Thing, Staged, bool, error)
	// Members is each thing the directory holds, by name and kind,
	// sorted by name.
	Members() ([]Member, error)
}

// Seen is an observation as a tree of the directories it touched, held
// to what is staged a directory at a time. Each directory of it keeps
// what it was found of the directories staged at its path, by their
// digests: a directory staged by a digest it was held to before is not
// looked into again, however the root around it changed (the coarse
// pre-hash). It is made once, and held to as many stagings as there are,
// at once.
type Seen struct {
	root *touched
}

// touched is a path an observation touched, and what beneath it it did.
type touched struct {
	name string
	// What was seen of the path itself: a file read, a link, a name not
	// there, a directory looked up (looked) or on the way to another
	// (directory).
	file, link, absent, directory, looked bool
	entry                                 Entry
	target                                string
	// decided is what was found of the directories staged at the path,
	// by digest, under mu.
	mu      sync.Mutex
	decided map[Digest]bool
	// listed is what a directory listed held, where it was listed.
	listed   []Member
	isListed bool
	children []*touched
}

// Seen is the observation as a tree (Seen).
func (o Observation) Seen() *Seen {
	root := &touched{directory: true}
	nodes := map[string]*touched{"": root}
	var at func(path string) *touched
	at = func(path string) *touched {
		path = strings.Trim(path, "/")
		if path == "." {
			path = ""
		}
		if node, there := nodes[path]; there {
			return node
		}
		parent, name := "", path
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			parent, name = path[:i], path[i+1:]
		}
		up := at(parent)
		up.directory = true
		node := &touched{name: name}
		up.children = append(up.children, node)
		nodes[path] = node
		return node
	}
	for path, entry := range o.Files {
		node := at(path)
		node.file, node.entry = true, entry
	}
	for _, path := range o.Absent {
		at(path).absent = true
	}
	for path, target := range o.Links {
		node := at(path)
		node.link, node.target = true, target
	}
	for _, path := range o.Directories {
		node := at(path)
		node.directory, node.looked = true, true
	}
	for path, members := range o.Listings {
		node := at(path)
		node.directory, node.looked, node.isListed = true, true, true
		node.listed = slices.SortedFunc(slices.Values(members), func(a, b Member) int { return strings.Compare(a.Name, b.Name) })
	}
	for _, node := range nodes {
		slices.SortFunc(node.children, func(a, b *touched) int { return strings.Compare(a.name, b.name) })
	}
	return &Seen{root: root}
}

// Holds is whether everything seen holds in what is staged, the root of
// it given.
func (s *Seen) Holds(root Staged) (bool, error) {
	return s.root.holdsIn(root)
}

// holdsIn is whether what was seen in a directory, and beneath it, holds
// in the directory staged at its path.
func (n *touched) holdsIn(dir Staged) (bool, error) {
	at, known := dir.Digest()
	if known {
		n.mu.Lock()
		holds, decided := n.decided[at]
		n.mu.Unlock()
		if decided {
			return holds, nil
		}
	}
	holds, err := n.lookedInto(dir)
	if err == nil && known {
		n.mu.Lock()
		if n.decided == nil || len(n.decided) >= decidedAtMost {
			n.decided = map[Digest]bool{}
		}
		n.decided[at] = holds
		n.mu.Unlock()
	}
	return holds, err
}

// decidedAtMost is how many staged directories a directory of what was
// seen keeps what it found of: when it is full, it is let go of whole.
const decidedAtMost = 16

// lookedInto is whether what was seen in a directory, and beneath it,
// holds in the directory staged at its path, looked into.
func (n *touched) lookedInto(dir Staged) (bool, error) {
	if n.isListed {
		members, err := dir.Members()
		if err != nil {
			return false, err
		}
		if !slices.Equal(members, n.listed) {
			return false, nil
		}
	}
	for _, child := range n.children {
		thing, below, found, err := dir.Lookup(child.name)
		if err != nil {
			return false, err
		}
		if holds, err := child.holds(thing, below, found); err != nil || !holds {
			return false, err
		}
	}
	return true, nil
}

// holds is whether what was seen at a path holds of what is staged there.
func (n *touched) holds(thing Thing, below Staged, found bool) (bool, error) {
	switch {
	case !found:
		// Nothing is there: what was seen holds where it found nothing
		// there, nor beneath.
		return n.onlyAbsent(), nil
	case n.absent || n.file && n.link || (n.file || n.link) && n.directory:
		return false, nil
	case n.file:
		return thing.Kind == File && thing.Entry == n.entry, nil
	case n.link:
		return thing.Kind == Link && thing.Target == n.target, nil
	default:
		if thing.Kind != Directory || below == nil {
			return false, nil
		}
		return n.holdsIn(below)
	}
}

// onlyAbsent is whether all that was seen at a path and beneath it is
// that nothing was there.
func (n *touched) onlyAbsent() bool {
	if n.file || n.link || n.looked {
		return false
	}
	for _, child := range n.children {
		if !child.onlyAbsent() {
			return false
		}
	}
	return n.absent || len(n.children) > 0
}

// Staged is the cone as a directory of what is staged (Staged), its
// root.
func (c Cone) Staged() Staged {
	root := &coneDirectory{}
	dir := func(path string) *coneDirectory {
		at := root
		if path == "" || path == "." {
			return at
		}
		for _, name := range strings.Split(path, "/") {
			next, there := at.things[name]
			if !there || next.below == nil {
				next = coneThing{Thing: Thing{Kind: Directory}, below: &coneDirectory{}}
				at.put(name, next)
			}
			at = next.below
		}
		return at
	}
	split := func(path string) (string, string) {
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			return path[:i], path[i+1:]
		}
		return "", path
	}
	for _, path := range slices.Sorted(maps.Keys(c.Files)) {
		parent, name := split(path)
		dir(parent).put(name, coneThing{Thing: Thing{Kind: File, Entry: c.Files[path]}})
	}
	for _, path := range slices.Sorted(maps.Keys(c.Links)) {
		parent, name := split(path)
		dir(parent).put(name, coneThing{Thing: Thing{Kind: Link, Target: c.Links[path]}})
	}
	for _, path := range c.Directories {
		dir(path)
	}
	return root
}

// coneDirectory is a directory of a cone.
type coneDirectory struct {
	things map[string]coneThing
}

type coneThing struct {
	Thing
	below *coneDirectory
}

func (d *coneDirectory) put(name string, thing coneThing) {
	if d.things == nil {
		d.things = map[string]coneThing{}
	}
	d.things[name] = thing
}

// Digest implements Staged: a cone says none.
func (d *coneDirectory) Digest() (Digest, bool) { return Digest{}, false }

// Lookup implements Staged.
func (d *coneDirectory) Lookup(name string) (Thing, Staged, bool, error) {
	thing, there := d.things[name]
	switch {
	case !there:
		return Thing{}, nil, false, nil
	case thing.below != nil:
		return thing.Thing, thing.below, true, nil
	default:
		return thing.Thing, nil, true, nil
	}
}

// Members implements Staged.
func (d *coneDirectory) Members() ([]Member, error) {
	out := make([]Member, 0, len(d.things))
	for _, name := range slices.Sorted(maps.Keys(d.things)) {
		out = append(out, Member{Name: name, Kind: d.things[name].Kind})
	}
	return out, nil
}
