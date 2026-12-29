// Package tools puts the tools actions run with on the grid. A tool is
// what its repository pins with mise, and mise is what fetches it: one
// action, the only kind that reaches the network, runs mise against the
// tool's pins, cut from the repository's (pins.For), and leaves the
// tool's installation as a directory. Actions receive that tree or, for
// shared fetches, selected regular files. Each has its own home, with
// what mise says the tool and the repository's mise.toml put in the
// environment: asked of mise once, by an action laid out as
// the action's root is, and not at every action. An action so sees its
// tools as it sees its sources: as inputs, the same on every worker.
//
// Standard execution uses a setup script in the input root. The worker
// provides the shell, mise and the utilities used to unpack downloads.
// The execution platform enforces isolation and network access. Installs
// and fetches request the network queue.
package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"

	"github.com/frontseat-dev/frontseat/build/engine/pins"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/telemetry"
)

// home is the directory of an action's root that holds what frontseat
// puts there: the tools, and the action's own home and scratch space.
const home = ".frontseat"

// Home is an action's home, relative to its root: where a tool keeps
// what is its own, such as what it fetched.
const Home = home + "/home"

// temporary is where mise keeps its temporary files beneath an action's
// root, and data where it keeps its own, the tools among it
// (confine.MiseInstalls).
const (
	temporary = home + "/tmp"
	data      = home + "/mise"
)

// Downloads is where what a fetch downloaded is placed in its root, each
// by its digest.
const Downloads = home + "/downloads"

// External is where in an action's root what an action of another
// repository than its own left sits, each beneath a directory of the
// workspace's name for that repository, never of where the workspace
// holds it: the action's own repository is at the top of its root
// (stage), as Bazel's execroot holds the main repository at its top
// and every other beneath external/, by its canonical name. Files of
// another repository's project it is handed, and what is provided or
// generated for it, are in its own project instead. It is beneath the
// directory frontseat keeps for itself, so no directory of a
// repository's own stands in its place.
const External = home + "/external"

// Path is where the system's programs are found, on a worker and where
// the daemon runs what it runs itself.
const Path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

type workerEnvironment struct {
	base       []confine.Variable
	installing []byte
}

var (
	standardWorker = newWorkerEnvironment(Path)
	macWorker      = newWorkerEnvironment(Path + ":/opt/homebrew/bin")
)

// Use the execution platform, never the daemon's inherited PATH.
func (p *Provisioner) worker() *workerEnvironment {
	if strings.EqualFold(p.Platform["OSFamily"], "darwin") {
		return &macWorker
	}
	return &standardWorker
}

func newWorkerEnvironment(search string) workerEnvironment {
	worker := []confine.Variable{
		{Name: "PATH", Parts: []string{search}},
		{Name: "MISE_YES", Parts: []string{"1"}},
		{Name: "MISE_TRUSTED_CONFIG_PATHS", Parts: []string{"/"}},
	}

	// installing is how a tool a repository pins is installed, in a root
	// that holds the repository's pin files and nothing else. A repository's
	// pins can name a step of its own to run once a tool is installed, and a
	// repository is not the worker's to trust: so mise, and whatever it
	// runs, is confined to the root, as an action is. It has the network, to
	// fetch with. mise is held to the lock: what it fetches has the checksum
	// the lock holds, and a lock it cannot read, or one that does not pin
	// the tool, is a failure. Without that a mise older than the lock's
	// format reads no lock and installs what it is served; and the lock mise
	// keeps of a tool from npm beside mise.lock (pins.Sidecars) is held to
	// the digest mise.lock names only where mise is locked: otherwise mise
	// takes one that was edited for what it says.
	installingAction := confine.Action{
		Home:      ".home",
		Temporary: ".tmp",
		Environment: append([]confine.Variable{
			{Name: "MISE_DATA_DIR", Parts: beneath(".mise")},
			{Name: "MISE_LOCKED", Parts: []string{"1"}},
		}, worker...),
	}

	// base is what every action's command runs with, after its own
	// environment and before what mise and what it is given as written say:
	// its home, its temporary directory and mise's own beneath its root, and
	// mise offline; the confiner then gives the command a temporary
	// directory of its own beside the root, in place of this one, which mise
	// keeps. Its own environment names none of them for it.
	base := append([]confine.Variable{
		{Name: "HOME", Parts: beneath(Home)},
		{Name: "TMPDIR", Parts: beneath(temporary)},
		{Name: "MISE_DATA_DIR", Parts: beneath(data)},
		{Name: "MISE_OFFLINE", Parts: []string{"1"}},
		{Name: "MISE_EXEC_AUTO_INSTALL", Parts: []string{"0"}},
	}, worker...)
	return workerEnvironment{base: base, installing: mustEncode(installingAction)}
}

// beneath is a path relative to the root known only on the worker.
func beneath(at string) []string { return []string{"", "/" + at} }

// sets says whether what runs an action sets name itself: frontseat-confine
// (HOME, TMPDIR, PATH, PWD and mise's MISE_*).
func sets(name string) bool {
	switch name {
	case "HOME", "TMPDIR", "PATH", "PWD":
		return true
	}
	return strings.HasPrefix(name, "MISE_")
}

// Within refuses what an action is given as written (within) where it
// could not be given as it is: under a name that is no variable's, one
// that what runs and confines the action sets itself, one that mise
// gives for its tools or its repository's mise.toml (mise, by name), or
// one the action is given already (own). It is the one check, for an
// action of the grid and for a fix, which runs where the daemon is.
func Within(label string, within map[string]string, mise []string, own ...map[string]string) error {
	for _, name := range sortedNames(within) {
		if !testservice.Exportable(name) {
			// What was written may hold a value: it is not repeated.
			return fmt.Errorf("%s must be given what is no name of a variable", label)
		}
		if sets(name) {
			return fmt.Errorf("%s must be given %s as it is, and what runs and confines it sets %s itself", label, name, name)
		}
		for _, each := range own {
			if _, also := each[name]; also {
				return fmt.Errorf("%s must be given %s as it is, and is given it twice", label, name)
			}
		}
		if slices.Contains(mise, name) {
			return fmt.Errorf("%s must be given %s as it is, and mise sets %s for its tools or its repository's mise.toml", label, name, name)
		}
	}
	return nil
}

// command is how an action's command runs, as frontseat-confine is told:
// confined to its root, with its own environment (own), then what every
// action runs with (base), then what its tools and its repository's
// mise.toml put in the environment (given), then what the action is
// given as written (within), and with no network unless it fetches
// (network). A later one of a name replaces an earlier: what mise gives
// is the repository's word on what the action's own environment said. What a fetch's network holds is not this one's to say: a
// worker is on a network that holds the proxy and nothing else.
//
// The environment is mise's, asked once (environ), and not
// asked again at every action: mise x around each command cost every
// action a process of its own.
//
// All of it is set inside what confines the action, by frontseat-confine
// just before the command runs: a repository's mise.toml says what a path holds
// and what a variable is, and a plugin what its command is given, and
// nothing either says reaches what confines the action, nor where that is
// found. An action that reaches no network is held to the grid's root
// (root), which the confiner is told, to run it nowhere else; one that
// reaches it is held to none.
func (w *workerEnvironment) command(own map[string]string, given []given, within map[string]string, network bool, root string) ([]byte, error) {
	env := w.owned(own, len(given)+len(within))
	for _, each := range given {
		env = append(env, confine.Variable{Name: each.name, Parts: each.parts})
	}
	for _, name := range sortedNames(within) {
		env = append(env, confine.Variable{Name: name, Parts: []string{within[name]}})
	}
	if network {
		root = ""
	}
	return confine.Encode(confine.Action{Home: Home, Temporary: temporary, Root: root, Environment: env})
}

// asking is how mise is asked for the environment of some tools and of
// the repository's mise.toml, in a root laid out as an action's is and in
// the repository's directory, confined as an action is, with the
// action's own environment (own), which a repository's mise.toml may
// build on: the root it ran in, on its first line, then mise's answer.
// It reaches no network, so it is held to the grid's root (root) as
// every such action is.
func (w *workerEnvironment) asking(own map[string]string, root string) ([]byte, error) {
	return confine.Encode(confine.Action{Home: Home, Temporary: temporary, SayRoot: true, Root: root, Environment: w.owned(own, 0)})
}

// owned is what every command an action runs by is first given: the
// action's own environment, by name, then the base every action has,
// with room for more after them.
func (w *workerEnvironment) owned(own map[string]string, more int) []confine.Variable {
	env := make([]confine.Variable, 0, len(own)+len(w.base)+more)
	for _, name := range sortedNames(own) {
		env = append(env, confine.Variable{Name: name, Parts: []string{own[name]}})
	}
	return append(env, w.base...)
}

// commands are the two an action of an environment runs by, as its
// root tells frontseat-confine (confine.ActionFile): with no network,
// and as a fetch.
type commands struct {
	identity   *EnvironmentID
	run, fetch []byte
	// given is what they set, as mise gave it.
	given []given
}

// given is a variable mise gave, its value cut where it named the root
// it was asked in: what stands between one cut and the next follows the
// root, a path beneath it. One with no value is one the repository's
// mise.toml unsets.
type given struct {
	name  string
	parts []string
}

// sortedNames is the names of an environment, in order.
func sortedNames(variables map[string]string) []string {
	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// mustEncode is an action's file made once, of values this package holds.
func mustEncode(told confine.Action) []byte {
	encoded, err := confine.Encode(told)
	if err != nil {
		panic(err)
	}
	return encoded
}

// Provisioner puts tools on a grid, for one run. It asks the grid for a
// tool once and holds where it is from then on. The grid is what knows
// whether it still holds a tool, and may let one go at any time; where
// the daemon keeps what the grid answered (Answers), an answer is kept
// from one run to the next, as the answer of an action is, and let go of
// with it whenever the grid is found to have let something go: the run
// that found it starts over, and asks the grid again.
type Provisioner struct {
	// Executor runs the action that fetches a tool.
	Executor execution.Executor
	// Answers is what the daemon keeps of what the grid answered, for
	// its whole life: where the grid holds each tool, by the action that
	// installs it, and what mise gave an action of some tools, by
	// everything it was asked with, are kept there, so that a run asks
	// the grid only of what changed. Nil, each run asks the grid itself.
	Answers *cache.Remembering
	// Platform is the platform of the workers the tools are for.
	Platform map[string]string
	// Platforms are the properties of the workers of each platform an
	// action may say it runs on (Action.platform), by its name,
	// "linux/amd64", as the daemon's settings name them: such an action
	// is staged by the provisioner of that platform (On).
	Platforms map[string]map[string]string
	// Root is the one absolute root every action that reaches no network
	// runs at on the grid (execution.HeldRoot), recorded (execution.Recorded): a
	// step of a build (stage) and the ask of mise's environment alike.
	// Empty, no action is held to one.
	Root string

	// recorded is Platform with what says an action runs at the root,
	// recorded (execution.Recorded), made once for the run: every action that
	// reaches no network is sent with it.
	recorded     map[string]string
	recordedOnce sync.Once

	// installs are the trees of the tools installed for the run, or
	// kept by the daemon (Answers), each installed once however many
	// actions ask for it at once, and none holding up the install of
	// another.
	installs shared[execution.Digest]
	// environs are the commands an action of some tools of a repository
	// runs by, with what mise puts in their environment, asked of mise
	// once for the run where the daemon did not keep them (Answers).
	environs shared[*prepared]
	// selections shares CAS directory lookups across independent module fetches.
	selections shared[map[string]execution.Held]

	// named is the platform this provisioner is of, "linux/amd64", where
	// it is one an action said it runs on (On); empty for the workers'
	// own. What the daemon keeps of the grid's answers for it (Answers)
	// is kept apart by it.
	named string
	// on are the provisioners of the run for the actions that say they
	// run on a platform (On), by its name, guarded by mu; joined says the
	// provisioner was joined, and makes no more.
	on     map[string]*Provisioner
	joined bool

	// mu guards asked and on, and is held across nothing that waits.
	mu sync.Mutex
	// asked is what the run was answered for each tool of each
	// repository: its pins are read once, as the run's files are.
	asked map[string]asked
	// tools are what each tool of each repository is pinned as, and
	// installed by, read of its pins once for the run, however many
	// actions ask for it at once.
	tools onceEach[toolPin]
	// given are the pins each repository gives an action of some tools,
	// made once for the run: the run's files do not change under it.
	given onceEach[pinned]
	// What each repository's environment reads of its tools, by its
	// root and repository (reads).
	readMu sync.Mutex
	read   map[[2]string]envReads
}

// CanRecord reports whether offline actions have a recording worker.
// Embedded workers mount a private root instead of using a fixed path.
func (p *Provisioner) CanRecord() bool {
	local, _ := p.Executor.(interface{ RecordsLocally() bool })
	return p.Root != "" || (local != nil && local.RecordsLocally())
}

// Recorded selects the recording platform. Action.Observed separately
// controls whether cache lookup can reuse a different input root.
func (p *Provisioner) Recorded() map[string]string {
	p.recordedOnce.Do(func() { p.recorded = execution.Recorded(p.Platform) })
	return p.recorded
}

// ErrPlatformNotServed is an action that says it runs on a platform
// (Action.platform) whose workers the daemon's settings do not name
// (Provisioner.Platforms): it is never run on the grid's own workers in
// its place.
var ErrPlatformNotServed = errors.New("the daemon's settings name no workers of the platform")

// On is the provisioner of the run for an action that says it runs on a
// worker of platform ("linux/amd64"). Identical workers share the default
// provisioner. Other workers get a separate provisioner, made once
// for the run, sent with the properties the settings name for that
// platform (Platforms) in place of the workers' own, whose tools are
// installed for it, what the daemon keeps of whose answers is kept apart,
// and which is joined with this one. A platform the settings do not name
// is refused (ErrPlatformNotServed).
func (p *Provisioner) On(platform string) (*Provisioner, error) {
	properties, served := p.Platforms[platform]
	if !served {
		return nil, fmt.Errorf("%w (%s): name it under platforms in the build's settings", ErrPlatformNotServed, platform)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if other, held := p.on[platform]; held {
		return other, nil
	}
	// A provisioner that was joined makes none: what it would make would
	// be joined by no one.
	if p.joined {
		return nil, ErrEnded
	}
	other := &Provisioner{Executor: p.Executor, Answers: p.Answers, Platform: properties, Root: p.Root, named: platform}
	// Match both the mise lock target and every scheduling property. Keep
	// aliases in the lookup table so they remain known after Join.
	if maps.Equal(p.Platform, properties) && p.platformName() == other.platformName() {
		other = p
	}
	if p.on == nil {
		p.on = make(map[string]*Provisioner, 1)
	}
	p.on[platform] = other
	return other, nil
}

// platformName is the platform the tools are installed for, as mise
// names one in its lock (pins.Locked): the one an action said it runs on,
// or the workers' own.
func (p *Provisioner) platformName() string {
	if p.named == "" {
		return lockPlatform(PlatformName(p.Platform))
	}
	os, arch, _ := strings.Cut(p.named, "/")
	if named, is := map[string]string{"amd64": "x64"}[arch]; is {
		arch = named
	}
	return lockPlatform(os + "-" + arch)
}

// kept is a key of what the daemon keeps of the grid's answers
// (Answers), kept apart for the provisioner of a platform an action said
// it runs on.
func (p *Provisioner) kept(key string) string {
	if p.named == "" || key == "" {
		return key
	}
	return "on " + p.named + "\x00" + key
}

// Join stops whatever the provisioner still has the grid doing and
// returns once it has stopped: an install or an ask of mise that none
// waits for any more is told to stop when the last gives up, and goes on
// until its call to the grid returns. A run joins its provisioner before
// it ends, so that the grid it asks is closed only after nothing of the
// run asks it. A provisioner that was joined asks the grid nothing more:
// what it has not been answered already it refuses (ErrEnded).
func (p *Provisioner) Join() {
	p.installs.join()
	p.environs.join()
	p.selections.join()
	p.mu.Lock()
	p.joined = true
	on := make([]*Provisioner, 0, len(p.on))
	for _, other := range p.on {
		if other != p {
			on = append(on, other)
		}
	}
	p.mu.Unlock()
	for _, other := range on {
		other.Join()
	}
}

// Shared is where a build's tools are, for each of its runs (its
// evaluations, then its actions): one provisioner, so that one build asks
// the grid once for each tool, until a run finds the grid let go of what
// it was answered and starts over. That run renews it (Renew), letting go
// of what the daemon kept, and every run after it holds the new answer. Join ends every provisioner it held,
// once the build's runs have ended.
type Shared struct {
	// Executor, Answers, Platform, Platforms and Root are each
	// provisioner's.
	Executor  execution.Executor
	Answers   *cache.Remembering
	Platform  map[string]string
	Platforms map[string]map[string]string
	Root      string

	mu      sync.Mutex
	current *Provisioner
	held    []*Provisioner
}

// Current is the provisioner a run of the build begins with.
func (s *Shared) Current() *Provisioner {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		s.renew()
	}
	return s.current
}

// Renew is the provisioner a run that held stale starts over with: a new
// one, which asks the grid again, where stale is still the current one,
// and the current one where another run renewed it already. What the
// daemon kept of the grid's answers is let go of (Answers.Forget), the
// tools among it: whatever found the grid let go of something, a tool's
// tree may be what it let go.
func (s *Shared) Renew(stale *Provisioner) *Provisioner {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current == stale {
		if s.Answers != nil {
			s.Answers.Forget()
		}
		s.renew()
	}
	return s.current
}

func (s *Shared) renew() {
	s.current = &Provisioner{Executor: s.Executor, Answers: s.Answers, Platform: s.Platform, Platforms: s.Platforms, Root: s.Root}
	s.held = append(s.held, s.current)
}

// Join ends every provisioner the build held (Provisioner.Join).
func (s *Shared) Join() {
	s.mu.Lock()
	held := s.held
	s.mu.Unlock()
	for _, each := range held {
		each.Join()
	}
}

// asked is a tool as a run was answered for it: its tree, and the name
// of the directory mise keeps it in.
type asked struct {
	tree      execution.Digest
	installed string
}

// Use makes an action run confined to its root, with the tools it names,
// and with no network unless it is a fetch. Each tool's
// tree is put in its root, the pins of those tools are written where the
// repository's are (pins.For), or, for an action that reads the
// repository's pins itself, those are its inputs whole; and its command
// runs with what mise says those tools and the repository's mise.toml
// put in the environment (environ). The repository is the
// directory, relative to the action's Root, of the repository the action
// belongs to.
//
// An action that names no tool is confined all the same: what it may
// reach does not depend on what it runs with. It is given the
// environment of its repository's mise.toml, as one that names tools is.
//
// A tool the repository's lock holds no checksum of, for the workers'
// platform, nor, for a tool from npm, the lock mise keeps of its packages
// beside it, is refused: nothing would say what the action ran with.
//
// The action's own Environment is set first, and what mise gives after
// it, so a name both set is mise's; mise is asked with it, as a
// repository's mise.toml may build on it. within is what the action is
// given as written, set after what mise gives. One that what runs the
// action sets itself (sets), or that mise gives for its tools or its
// repository's mise.toml, is refused by name, never replaced without a
// word. All of it is set by frontseat-confine just before it runs the
// action, and none of it is in the environment of what starts and
// confines it: the action is returned with no environment, and all of
// it is in what its root tells the confiner (execution.Action.Told), so in
// its key.
func (p *Provisioner) Use(ctx context.Context, action execution.Action, repository string, tools []string, fetch bool, within map[string]string) (execution.Action, error) {
	return p.UseRecording(ctx, action, repository, tools, fetch, within, nil, nil)
}

// UseRecording resolves the full environment before narrowing the tools of
// a shared fetch and records which environment supplied the staged command.
func (p *Provisioner) UseRecording(ctx context.Context, action execution.Action, repository string, tools []string, fetch bool, within map[string]string, selected map[string][]string, record **EnvironmentID) (execution.Action, error) {
	if err := Within(action.Label, within, nil, action.Environment); err != nil {
		return execution.Action{}, err
	}
	given, err := p.environ(ctx, action.Root, action.Files, repository, tools, action.Environment)
	if err != nil {
		return execution.Action{}, err
	}
	if err := Within(action.Label, within, given.names); err != nil {
		return execution.Action{}, err
	}
	held := make(map[string]execution.Held, len(action.Held)+len(given.installs))
	maps.Copy(held, action.Held)
	maps.Copy(held, given.installs)
	for _, tool := range slices.Sorted(maps.Keys(selected)) {
		versions, err := given.versions()
		if err != nil {
			return execution.Action{}, err
		}
		if err := p.selectFiles(ctx, held, given.roots[tool], versions[tool], selected[tool]); err != nil {
			return execution.Action{}, fmt.Errorf("%s selecting files of %s: %w", action.Label, tool, err)
		}
	}
	action.Held = held
	if len(given.installs) > 0 {
		pinned := [2]string{path.Join(repository, pins.Files[0]), path.Join(repository, pins.Files[1])}
		read := false
		for _, at := range pinned {
			// Nothing else written for the action stands in their place.
			if _, over := action.Written[at]; over {
				return execution.Action{}, fmt.Errorf("%s writes %s, which is where the repository's tool pins are given", action.Label, at)
			}
			read = read || slices.Contains(action.Inputs, at)
		}
		if read {
			// An action that reads the repository's pins itself is
			// given them whole: it is given what it reads, and the files
			// beside the lock mise reads with it, which are beneath a
			// directory of dots no input takes.
			for _, at := range pinned {
				if !slices.Contains(action.Inputs, at) {
					action.Inputs = append(action.Inputs, at)
				}
			}
			beside, err := besideWhole(action.Root, action.Files, repository)
			if err != nil {
				return execution.Action{}, err
			}
			if len(beside) > 0 {
				written := maps.Clone(action.Written)
				if written == nil {
					written = make(map[string]execution.Written, len(beside))
				}
				for at, content := range beside {
					at = path.Join(repository, at)
					if _, over := written[at]; over {
						return execution.Action{}, fmt.Errorf("%s writes %s, which is where the repository's tool pins are given", action.Label, at)
					}
					written[at] = execution.Written{Content: content}
				}
				action.Written = written
			}
		} else {
			// The pins of its tools, where the repository's are: what its
			// environment was asked of mise by, and nothing of another
			// tool's or of a task, which the action never runs with.
			written := make(map[string]execution.Written, len(action.Written)+len(given.pins))
			for at, each := range given.pins {
				written[at] = each
			}
			for at, each := range action.Written {
				if _, over := written[at]; over {
					return execution.Action{}, fmt.Errorf("%s writes %s, which is where the repository's tool pins are given", action.Label, at)
				}
				written[at] = each
			}
			action.Written = written
		}
	}
	told := given.run
	if fetch {
		told = given.fetch
	}
	if len(within) > 0 {
		if told, err = p.worker().command(action.Environment, given.given, within, fetch, p.Root); err != nil {
			return execution.Action{}, err
		}
	}
	// What the action is given is in what its root tells frontseat-confine,
	// and nothing of it in the environment of what starts and confines it.
	action.Told = told
	if record != nil {
		*record = given.identity
	}
	action.Environment = nil
	return action, nil
}

// prepared belongs to one run and platform. Only commands are shared
// across builds, under the content key computed by keptEnviron.
type prepared struct {
	commands
	names    []string
	installs map[string]execution.Held
	roots    map[string]string
	versions func() (map[string]string, error)
	pins     map[string]execution.Written
}

// environ returns the commands an action of a repository that names
// some tools runs by, with what mise puts in their environment, asked of
// mise once (keptEnviron): by an action laid out as the action's root is,
// the tools' trees where the action has them and the pins it is given
// (pinsOf), which hold the repository's [env], with the action's own
// environment, and in the repository's directory, where its mise.toml
// is: what mise.toml says of a path or of the directory it is asked in
// is said of the repository's. An action that names no tool is given
// the [env] alone; a repository with no mise.toml gives it nothing.
// Actions that ask at once wait for one answer.
//
// mise names a tool by where it is, in the root it was asked in; each
// action's root is elsewhere, so a value is cut where it names that
// root, and frontseat-confine joins it by the action's own. Each tool must be on the path mise gives, in its own tree,
// as a fix's are (fix.toolsEnvironment).
func (p *Provisioner) environ(ctx context.Context, root string, files execution.Files, repository string, tools []string, variables map[string]string) (*prepared, error) {
	tools, err := p.Needed(root, files, repository, tools)
	if err != nil {
		return nil, err
	}
	key := keyOf(root, repository, tools, variables)
	if given, there := p.environs.known(key); there {
		return given, nil
	}
	// Shared work can outlive a caller that stopped waiting.
	tools = slices.Clone(tools)
	variables = maps.Clone(variables)
	return p.environs.do(ctx, key, func(asking context.Context) (*prepared, error) {
		installs := make(map[string]execution.Held, len(tools))
		roots := make(map[string]string, len(tools))
		for _, tool := range tools {
			tree, installed, err := p.Installed(asking, root, files, repository, tool)
			if err != nil {
				return nil, err
			}
			roots[tool] = path.Join(confine.MiseInstalls, installed)
			installs[roots[tool]] = execution.Held{Digest: tree, Directory: true}
		}
		pinsGiven, err := p.pinsOf(root, files, repository, tools)
		if len(tools) == 0 && errors.Is(err, fs.ErrNotExist) {
			pinsGiven, err = pinned{}, nil
		}
		if err != nil {
			return nil, err
		}
		var kept string
		if p.Answers != nil && pinsGiven.config != nil {
			kept = p.kept(keptEnviron(p.Root, key, pinsGiven, installs))
		}
		cmds, err := remembered(asking, p.Answers, kept, func(ctx context.Context) (commands, error) {
			return p.ask(ctx, root, repository, tools, pinsGiven, installs, variables)
		})
		if err != nil {
			return nil, err
		}
		names := make([]string, len(cmds.given))
		for i, each := range cmds.given {
			names[i] = each.name
		}
		return &prepared{
			commands: cmds, names: names, installs: installs, roots: roots, pins: pinsGiven.inRepository,
			versions: sync.OnceValues(func() (map[string]string, error) {
				return pins.Resolved(pinsGiven.lock)
			}),
		}, nil
	})
}

// selectFiles replaces a whole tool in the private action root. Keep the
// environment's installation intact for other commands and for mise itself.
func (p *Provisioner) selectFiles(ctx context.Context, held map[string]execution.Held, root, version string, paths []string) error {
	if !fs.ValidPath(version) || version == "." || strings.ContainsAny(version, "/\\\x00") {
		return fmt.Errorf("expected one locked installation version, got %q", version)
	}
	tree := held[root]
	if root == "" || !tree.Directory || len(paths) == 0 {
		return fmt.Errorf("missing installation or empty selection")
	}
	// mise installs into <tool>/<resolved version>. Keep that component
	// in the staged paths, as referenced by the environment mise returned.
	within := make([]string, len(paths))
	for i, name := range paths {
		within[i] = version + "/" + name
	}
	key := keyOf(tree.Digest.Hash, strconv.FormatInt(tree.Digest.Size, 10), within, nil)
	files, err := p.selections.do(ctx, key, func(ctx context.Context) (map[string]execution.Held, error) {
		finder, ok := p.Executor.(execution.Finding)
		if !ok {
			return nil, fmt.Errorf("the grid cannot find files in a tool installation")
		}
		return finder.Find(ctx, tree, within)
	})
	if err != nil {
		return err
	}
	for _, name := range within {
		file, ok := files[name]
		if !ok || file.Directory {
			return fmt.Errorf("%q is missing or is not a regular file", name)
		}
		at := path.Join(root, name)
		if _, exists := held[at]; exists {
			return fmt.Errorf("input already present at %q", at)
		}
		held[at] = file
	}
	delete(held, root)
	return nil
}

// keptEnviron is what the daemon keeps what mise gave an action of some
// tools by, from one run to the next (Answers): the run's key (keyOf)
// and everything the ask is laid out with that the key does not say,
// each by its content: the pins written where the repository is, and
// each tool's tree where it sits. Pins changed, or a tool installed
// anew, are another key.
func keptEnviron(root, key string, given pinned, held map[string]execution.Held) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%d\n", root, len(key))
	sum.Write([]byte(key))
	written := make([]string, 0, len(given.inRepository))
	for at := range given.inRepository {
		written = append(written, at)
	}
	sort.Strings(written)
	for _, at := range written {
		content := given.inRepository[at].Content
		fmt.Fprintf(sum, "written %s\x00%d\n", at, len(content))
		sum.Write(content)
	}
	installs := make([]string, 0, len(held))
	for at := range held {
		installs = append(installs, at)
	}
	sort.Strings(installs)
	for _, at := range installs {
		fmt.Fprintf(sum, "held %s\x00%s/%d\n", at, held[at].Digest.Hash, held[at].Digest.Size)
	}
	return "mise env\x00" + hex.EncodeToString(sum.Sum(nil))
}

// remembered is what ask answers, kept by the daemon under a key from
// one run to the next (cache.Remembering.Keep): recalled where it was
// kept, and asked and kept where it was not. With nothing to keep it in,
// or no key, it is asked.
func remembered[T any](ctx context.Context, answers *cache.Remembering, key string, ask func(context.Context) (T, error)) (T, error) {
	if answers == nil || key == "" {
		return ask(ctx)
	}
	if kept, there := answers.Recall(ctx, key); there {
		if given, is := kept.(T); is {
			return given, nil
		}
	}
	since := answers.Since()
	given, err := ask(ctx)
	if err == nil {
		answers.Keep(ctx, key, given, since)
	}
	return given, err
}

// keyOf is what environ knows an answer by: the root, the repository,
// the tools and the environment, its names in order, made in one go.
// Count tools separately from environment pairs and length-prefix each
// field, even for values that have not yet been validated by mise.
func keyOf(root, repository string, tools []string, variables map[string]string) string {
	var room [16]string
	names := room[:0]
	for name := range variables {
		names = append(names, name)
	}
	slices.Sort(names)
	size := len(root) + len(repository) + 3*8
	for _, tool := range tools {
		size += len(tool) + 8
	}
	for _, name := range names {
		size += len(name) + len(variables[name]) + 16
	}
	var key strings.Builder
	key.Grow(size)
	number := func(n int) {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		key.Write(b[:])
	}
	field := func(value string) { number(len(value)); key.WriteString(value) }
	field(root)
	field(repository)
	number(len(tools))
	for _, tool := range tools {
		field(tool)
	}
	for _, name := range names {
		field(name)
		field(variables[name])
	}
	return key.String()
}

// ask asks mise, on the grid, what environ answers.
func (p *Provisioner) ask(ctx context.Context, root, repository string, tools []string, pinsGiven pinned, installs map[string]execution.Held, variables map[string]string) (commands, error) {
	config := pinsGiven.config
	var vars []given
	if config != nil {
		told, err := p.worker().asking(variables, p.Root)
		if err != nil {
			return commands{}, err
		}
		ask := execution.Action{
			Label:            strings.TrimSpace("mise env " + strings.Join(tools, " ")),
			Root:             root,
			Written:          maps.Clone(pinsGiven.inRepository),
			Held:             map[string]execution.Held{},
			WorkingDirectory: repository,
			Arguments:        []string{"mise", "env", "--json"},
			Told:             told,
			Platform:         p.Platform,
		}
		// Let mise inspect installed tools lazily. Its environment is
		// still cached only for the exact inputs it was given.
		if p.CanRecord() {
			ask.Platform = p.Recorded()
		}
		for at, each := range installs {
			ask.Held[at] = each
		}
		spanned, span := telemetry.Start(ctx, "environment", attribute.StringSlice("tools", tools))
		done, err := p.execute(spanned, ask)
		telemetry.End(span, err)
		if err != nil {
			return commands{}, err
		}
		if done.ExitCode != 0 {
			return commands{}, fmt.Errorf("%s exited %d: %s", ask.Label, done.ExitCode, strings.TrimSpace(string(done.Stderr)))
		}
		if vars, err = exported(done.Stdout, installs); err != nil {
			return commands{}, fmt.Errorf("%s: %w", ask.Label, err)
		}
		// What the repository unsets, mise does not name: it is unset as
		// mise x unset it, where mise gave it no value.
		unset, err := pins.Unset(config)
		if err != nil {
			return commands{}, err
		}
		for _, name := range unset {
			if !slices.ContainsFunc(vars, func(each given) bool { return each.name == name }) {
				vars = append(vars, given{name: name})
			}
		}
	}
	run, err := p.worker().command(variables, vars, nil, false, p.Root)
	if err != nil {
		return commands{}, err
	}
	fetch, err := p.worker().command(variables, vars, nil, true, p.Root)
	if err != nil {
		return commands{}, err
	}
	return commands{identity: new(EnvironmentID), run: run, fetch: fetch, given: vars}, nil
}

// exported reads what asking printed: each variable mise gave, by name,
// its value cut where it names the root mise was asked in. Each tool's
// tree must be on the path it gives.
func exported(printed []byte, installs map[string]execution.Held) ([]given, error) {
	asked, answer, found := bytes.Cut(printed, []byte("\n"))
	if !found || len(asked) == 0 {
		return nil, fmt.Errorf("it printed no root: %q", printed)
	}
	var answered map[string]string
	if err := json.Unmarshal(answer, &answered); err != nil {
		return nil, fmt.Errorf("mise's answer is no environment: %w", err)
	}
	names := make([]string, 0, len(answered))
	for name := range answered {
		if !testservice.Exportable(name) {
			return nil, fmt.Errorf("mise gives %q, which is no variable's name", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for at := range installs {
		if !OnPath(answered["PATH"], string(asked)+"/"+at, lexically) {
			return nil, fmt.Errorf("%s is not on the path mise gives", at)
		}
	}
	vars := make([]given, 0, len(names))
	for _, name := range names {
		vars = append(vars, given{name: name, parts: strings.Split(answered[name], string(asked))})
	}
	return vars, nil
}

// OnPath reports whether a tool's tree is on a PATH mise gives: one of
// its directories is the tree or beneath it, as beneath tells where the
// path is read (by its text on the grid, on the disk where the daemon is).
// A program of the system's by the same name is not the tool.
func OnPath(path, tree string, beneath func(tree, dir string) bool) bool {
	return slices.ContainsFunc(filepath.SplitList(path), func(dir string) bool { return beneath(tree, dir) })
}

// lexically reports whether a directory is a tree or beneath it by its
// text alone, as a path mise printed elsewhere is read.
func lexically(tree, dir string) bool {
	return dir == tree || strings.HasPrefix(dir, tree+"/")
}

// Layout is where a directory laid out as an action's root is, and where
// what an action keeps beneath its root is kept there: its home, its
// temporary files and mise's own. A fix is run so, where the daemon is.
type Layout struct {
	Root, Home, Temporary, Data string
}

// ended reports whether what follows a path ends its name: nothing, or
// what no file name holds, such as /, : or a space.
func ended(rest string) bool {
	if rest == "" {
		return true
	}
	c := rest[0]
	return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c == '+' || c == '@' || c >= 0x80)
}

// Environment returns what mise puts in the environment of an action of
// a repository that names some tools and runs with some variables, as
// name=value, the same that the run's actions of those tools are given
// (environ), placed in a layout: what mise named beneath the root it was
// asked in is beneath the layout's own. A variable the repository unsets
// is its name alone. A fix so runs with what its check ran with.
func (p *Provisioner) Environment(ctx context.Context, root string, files execution.Files, repository string, tools []string, variables map[string]string, layout Layout) ([]string, error) {
	answered, err := p.environ(ctx, root, files, repository, tools, variables)
	if err != nil {
		return nil, err
	}
	beneath := []struct{ within, at string }{
		{"/" + data, layout.Data},
		{"/" + Home, layout.Home},
		{"/" + temporary, layout.Temporary},
		{"", layout.Root},
	}
	out := make([]string, 0, len(answered.given))
	for _, each := range answered.given {
		if each.parts == nil {
			out = append(out, each.name)
			continue
		}
		var value strings.Builder
		value.WriteString(each.parts[0])
		for _, part := range each.parts[1:] {
			for _, place := range beneath {
				if rest, is := strings.CutPrefix(part, place.within); is && (place.within == "" || ended(rest)) {
					value.WriteString(place.at + rest)
					break
				}
			}
		}
		out = append(out, each.name+"="+value.String())
	}
	return out, nil
}

// ExecutionPlatform names the default worker independently of shipping targets.
func ExecutionPlatform(platform map[string]string) string {
	os, arch := workerPlatform(platform)
	if os == "" || arch == "" {
		return ""
	}
	if arch == "x64" {
		arch = "amd64"
	}
	return os + "/" + arch
}

// PlatformName is the name mise gives the workers' platform, as the lock
// pins a tool for it: linux-arm64. An architecture mise has no name of
// its own for is named as the platform names it, so that a lock that
// pins nothing for it says which.
func PlatformName(platform map[string]string) string {
	os, arch := workerPlatform(platform)
	return os + "-" + arch
}

func workerPlatform(platform map[string]string) (string, string) {
	arch, named := map[string]string{"aarch64": "arm64", "x86-64": "x64"}[platform["ISA"]]
	if !named {
		arch = strings.ToLower(platform["ISA"])
	}
	return strings.ToLower(platform["OSFamily"]), arch
}

// DaemonPlatform is the daemon's platform, named as PlatformName names
// the workers': linux-arm64. What runs where the daemon is, a fix or a
// program, runs what the workers installed or built only where the two
// are the same.
func DaemonPlatform() string {
	arch, named := map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH]
	if !named {
		arch = runtime.GOARCH
	}
	return runtime.GOOS + "-" + arch
}

// OtherPlatform is what the workers installed or built, asked to run
// where the daemon is, on another platform than theirs: it is not the
// daemon's to run.
type OtherPlatform struct {
	// What is what was asked to run and what it has of the workers', as
	// a refusal says it before it names their platform.
	What            string
	Workers, Daemon string
}

func (e *OtherPlatform) Error() string {
	return fmt.Sprintf("%s %s, and the daemon is on %s: it runs where the daemon's platform is the workers'", e.What, e.Workers, e.Daemon)
}

// RunsHere refuses what the workers installed or built for a platform
// where the daemon is not on it (OtherPlatform).
func RunsHere(what string, platform map[string]string) error {
	if workers, daemon := PlatformName(platform), DaemonPlatform(); workers != daemon {
		return &OtherPlatform{What: what, Workers: workers, Daemon: daemon}
	}
	return nil
}

// Local is what a command the daemon runs where it is, a fix or a
// program, runs with before anything else: the system's programs, and a
// home and scratch space of its own; nothing of the daemon's.
func Local(home, tmp string) []string {
	return []string{"PATH=" + Path, "HOME=" + home, "TMPDIR=" + tmp}
}

// Assignments returns variables as a command's environment is written,
// name=value, sorted.
func Assignments(variables map[string]string) []string {
	out := make([]string, 0, len(variables))
	for name, value := range variables {
		out = append(out, name+"="+value)
	}
	slices.Sort(out)
	return out
}

// Installed returns a tool of a repository as the run was answered for
// it, asking where it has not been asked: a tree the grid holds, and the
// name of the directory mise keeps it in. An action is given it in its
// root, and a fix runs with it where the checkout is, the same tool the
// check runs with on the grid.
func (p *Provisioner) Installed(ctx context.Context, root string, files execution.Files, repository, tool string) (execution.Digest, string, error) {
	key := keyOf(root, repository, []string{tool}, nil)
	p.mu.Lock()
	known, there := p.asked[key]
	p.mu.Unlock()
	if there {
		return known.tree, known.installed, nil
	}
	tree, installed, err := p.pinned(ctx, root, files, repository, tool)
	if err != nil {
		return execution.Digest{}, "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.asked == nil {
		p.asked = map[string]asked{}
	}
	p.asked[key] = asked{tree: tree, installed: installed}
	return tree, installed, nil
}

// pinned returns a tool's installation as a tree the grid holds, fetching
// it where the grid has not kept it, and the name of the directory mise
// keeps it in. A plugin names a tool; the repository's lock says what it
// is pinned as, which is the tool's own name or that name with what
// provides it, and mise is asked for it by that.
func (p *Provisioner) pinned(ctx context.Context, root string, files execution.Files, repository, tool string) (tree execution.Digest, installed string, err error) {
	pin, err := p.tools.do(keyOf(root, repository, []string{tool}, nil), func() (toolPin, error) {
		given, err := p.pinsOf(root, files, repository, []string{tool})
		if err != nil {
			return toolPin{}, err
		}
		named, err := pins.Named(given.lock, tool)
		if err != nil {
			return toolPin{}, fmt.Errorf("the tool %s: %w", tool, err)
		}
		if err := pins.Locked(given.lock, tool, p.platformName()); err != nil {
			return toolPin{}, fmt.Errorf("the tool %s: %w", tool, err)
		}
		// mise names a tool's directory after what it is pinned as, with
		// what would not be a file name made one.
		installed := strings.NewReplacer(":", "-", "/", "-").Replace(named)
		return toolPin{given: given, named: named, installed: installed, key: given.key(named)}, nil
	})
	if err != nil {
		return execution.Digest{}, "", err
	}
	tree, err = p.installs.do(ctx, pin.key, func(fetching context.Context) (execution.Digest, error) {
		// Kept from one run to the next by the action that installs it:
		// pins changed are another install.
		return remembered(fetching, p.Answers, p.kept("mise install\x00"+pin.key), func(fetching context.Context) (execution.Digest, error) {
			return p.install(fetching, root, repository, tool, pin.named, pin.installed, pin.given)
		})
	})
	return tree, pin.installed, err
}

// toolPin is what a tool of a repository is pinned as (named), the
// directory mise keeps it in (installed), the pins it is installed with
// (given), and what its install is done once for (key).
type toolPin struct {
	given                 pinned
	named, installed, key string
}

// install fetches a tool's installation on the grid and returns it as a
// tree the grid holds. It holds no lock: it lasts as long as the fetch
// does, and the other tools of the run are installed meanwhile.
func (p *Provisioner) install(ctx context.Context, root, repository, tool, named, installed string, given pinned) (tree execution.Digest, err error) {
	// The action's root is the tool's pins and nothing else, at no path of
	// the repository's: repositories that pin the tool alike share it.
	ctx, span := telemetry.Start(ctx, "tool", attribute.String("tool", named))
	defer func() { telemetry.End(span, err) }()
	output := path.Join(".mise", "installs", installed)
	fetch := execution.Action{
		Label:                  "mise install " + named,
		StoreOutputDirectories: true,
		Root:                   filepath.Join(root, filepath.FromSlash(repository)),
		Written:                given.written("."),
		Arguments:              []string{"mise", "install", named},
		Told:                   p.worker().installing,
		Outputs:                []string{output},
		// It fetches the tool, so it is sent where the network is reached.
		Platform: execution.Reaching(p.Platform),
	}
	done, err := p.execute(ctx, fetch)
	if err != nil {
		return execution.Digest{}, err
	}
	if done.ExitCode != 0 {
		return execution.Digest{}, fmt.Errorf("the tool %s: mise install exited %d: %s", tool, done.ExitCode, strings.TrimSpace(string(done.Stderr)))
	}
	left, there := done.Outputs[output]
	if !there || !left.Directory {
		return execution.Digest{}, fmt.Errorf("the tool %s: mise install left nothing at %s", tool, output)
	}
	return left.Digest, nil
}

// execute has the grid answer what the provisioner asks it itself, an
// install or an ask of mise. Where the grid says it let go of something
// the ask was handed (execution.ErrNotKept), everything the daemon kept of
// the grid's answers is let go of (Answers.Forget), as it is where an
// action finds it so, whether or not whoever asked asks again: what is
// known gone is never kept for whatever comes after.
func (p *Provisioner) execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	done, err := p.Executor.Execute(ctx, action)
	if p.Answers != nil && errors.Is(err, execution.ErrNotKept) {
		p.Answers.Forget()
	}
	return done, err
}

// pinned is what a repository pins some tools by, cut to them
// (pins.For): its mise.toml and its mise.lock, and the files beside the
// lock mise reads to install them (pins.Sidecars), by their paths from
// the repository's root.
type pinned struct {
	config, lock []byte
	sidecars     map[string][]byte
	// inRepository is what is written where the repository is
	// (written), made once with the rest.
	inRepository map[string]execution.Written
}

// written is what is written for an action, or an install, of the tools,
// where the repository is in its root (dir): its pins, and the files
// beside them.
func (given pinned) written(dir string) map[string]execution.Written {
	out := make(map[string]execution.Written, len(pins.Files)+len(given.sidecars))
	out[path.Join(dir, pins.Files[0])] = execution.Written{Content: given.config}
	out[path.Join(dir, pins.Files[1])] = execution.Written{Content: given.lock}
	for at, content := range given.sidecars {
		out[path.Join(dir, at)] = execution.Written{Content: content}
	}
	return out
}

// key is what an install of a tool, pinned as named, is done once for:
// the name and every file written for it, its pins and the files beside
// its lock, by path and content, so that any of them changed installs it
// anew.
func (given pinned) key(named string) string {
	sum := sha256.New()
	written := given.written(".")
	at := make([]string, 0, len(written))
	for each := range written {
		at = append(at, each)
	}
	sort.Strings(at)
	for _, each := range at {
		fmt.Fprintf(sum, "%s\x00%d\n", each, len(written[each].Content))
		sum.Write(written[each].Content)
	}
	return named + " " + hex.EncodeToString(sum.Sum(nil))
}

// Needed returns the tools an action of a repository that names some
// tools runs with: those, and each its repository's environment reads
// (pins.Needed), read once for the run (reads). An action that names
// every tool its environment reads is answered with its own tools, as
// they are.
func (p *Provisioner) Needed(root string, files execution.Files, repository string, tools []string) ([]string, error) {
	read, err := p.reads(root, files, repository)
	if err != nil {
		return nil, err
	}
	out := tools
	for _, tool := range read {
		if !slices.Contains(tools, tool) {
			if len(out) == len(tools) {
				out = slices.Clone(tools)
			}
			out = append(out, tool)
		}
	}
	return out, nil
}

// reads returns the tools a repository's environment reads (pins.Reads),
// asked once for the run: none where it has no mise.toml.
func (p *Provisioner) reads(root string, files execution.Files, repository string) ([]string, error) {
	key := [2]string{root, repository}
	p.readMu.Lock()
	defer p.readMu.Unlock()
	if known, is := p.read[key]; is {
		return known.tools, known.err
	}
	var known envReads
	config, err := reader(root, files, repository)(pins.Files[0])
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		known.err = fmt.Errorf("the repository's tool pins: %w", err)
	default:
		known.tools, known.err = pins.Reads(config)
	}
	if p.read == nil {
		p.read = map[[2]string]envReads{}
	}
	p.read[key] = known
	return known.tools, known.err
}

// envReads is what a repository's environment reads of its tools, or why
// that could not be said.
type envReads struct {
	tools []string
	err   error
}

// pinsOf returns the pins an action of a repository that runs with some
// tools is given (pins.For), made once for the run. The repository's pins
// are the run's files, read as the run reads any other: what a tool is
// found by is what the run began with.
func (p *Provisioner) pinsOf(root string, files execution.Files, repository string, tools []string) (pinned, error) {
	return p.given.do(keyOf(root, repository, tools, nil), func() (pinned, error) {
		given, err := pinsFor(root, files, repository, tools)
		if err != nil {
			return pinned{}, err
		}
		given.inRepository = given.written(repository)
		return given, nil
	})
}

// pinsFor reads a repository's pins and cuts them to some tools, with the
// files beside its lock that mise reads to install them.
func pinsFor(root string, files execution.Files, repository string, tools []string) (pinned, error) {
	read := reader(root, files, repository)
	var content [2][]byte
	for i, file := range pins.Files {
		var err error
		content[i], err = read(file)
		if err != nil && i == 1 && len(tools) == 0 && errors.Is(err, fs.ErrNotExist) {
			// A mise.toml of no tool locks nothing: its [env] needs no lock.
			continue
		}
		if err != nil {
			return pinned{}, fmt.Errorf("the tools %s: their repository pins them in %s: %w", strings.Join(tools, ", "), strings.Join(pins.Files, " and "), err)
		}
	}
	config, lock, err := pins.For(content[0], content[1], tools)
	if err != nil {
		return pinned{}, err
	}
	beside, err := pins.Sidecars(lock, tools)
	if err != nil {
		return pinned{}, err
	}
	sidecars, err := readBeside(read, beside)
	if err != nil {
		return pinned{}, fmt.Errorf("the tools %s: %w", strings.Join(tools, ", "), err)
	}
	return pinned{config: config, lock: lock, sidecars: sidecars}, nil
}

// reader reads a file of a repository, by its path from the repository's
// root, as the run reads it.
func reader(root string, files execution.Files, repository string) func(file string) ([]byte, error) {
	return func(file string) ([]byte, error) {
		at := filepath.Join(root, filepath.FromSlash(repository), filepath.FromSlash(file))
		if files != nil {
			return files.Content(at)
		}
		return os.ReadFile(at)
	}
}

// readBeside reads the files beside a lock that mise reads (pins.Sidecars),
// by their paths from the repository's root; none where there are none.
func readBeside(read func(string) ([]byte, error), beside []string) (map[string][]byte, error) {
	var out map[string][]byte
	for _, file := range beside {
		held, err := read(file)
		if err != nil {
			return nil, fmt.Errorf("mise.lock holds the lock of their packages in %s: %w", file, err)
		}
		if out == nil {
			out = map[string][]byte{}
		}
		out[file] = held
	}
	return out, nil
}

// besideWhole is every file beside a repository's lock that mise reads
// to install any tool it holds (pins.EverySidecar), by its path from the
// repository's root: what an action given the lock whole reads beside it.
func besideWhole(root string, files execution.Files, repository string) (map[string][]byte, error) {
	read := reader(root, files, repository)
	lock, err := read(pins.Files[1])
	if err != nil {
		return nil, fmt.Errorf("the repository's tool pins: %w", err)
	}
	beside, err := pins.EverySidecar(lock)
	if err != nil {
		return nil, err
	}
	sidecars, err := readBeside(read, beside)
	if err != nil {
		return nil, fmt.Errorf("the repository's tool pins: %w", err)
	}
	return sidecars, nil
}

func lockPlatform(name string) string {
	if arch, ok := strings.CutPrefix(name, "darwin-"); ok {
		return "macos-" + arch
	}
	return name
}

// EnvironmentID identifies one answer of mise. Reinstalling a tool with
// different contents changes keptEnviron, and recomputing an expired
// environment always gives it a new identity.
type EnvironmentID struct{ _ byte }

func (p *Provisioner) EnvironmentID(ctx context.Context, root string, files execution.Files, repository string, tools []string, variables map[string]string) (*EnvironmentID, error) {
	given, err := p.environ(ctx, root, files, repository, tools, variables)
	if err != nil {
		return nil, err
	}
	return given.identity, nil
}
