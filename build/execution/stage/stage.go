package stage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/telemetry"
)

// Of describes an action as the grid runs it: the files of the workspace
// its patterns name, what it was handed of other projects, what its
// plugin wrote for its tool, what the actions it needs left, its command
// where its project is, the tools it names, and the platform of the
// workers that run it. What was left is given by the path each thing
// sits at in the workspace. The files are those of the run's source, and
// are sent as the source says they were. A shared action is given none of
// them: only its own files, in its repository's directory or its home, and
// its tools; one that downloads is given what the asset service fetched
// for it, by digest, and a command that unpacks it, with no network.
//
// Where its tool says what its plugin reads (pluginhost.ResultSources: an
// evaluation's result, a test's report, an export's report), a file is
// asked of the grid as one more output and cleared by the confiner before
// the command runs, so that only this run's is read; and what it prints
// is brought only up to what a plugin is given (plan.ReportAtMost). A test
// whose runner ends a run of no tests otherwise than 0
// (TestReport.no_tests_exit_code) is told so through its confiner, which
// ends it 0 and says so at confine.IdleMark, asked of the grid as one more
// output, so that the grid keeps what it left as it keeps a run that
// passed (Ended).
func Of(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]execution.Held) (staged execution.Action, err error) {
	return OfRecording(ctx, snapshot, excerpts, action, provisioner, downloads, left, nil)
}

// Record captures the environment and projected inputs used by staging.
type Record struct {
	Environment *tools.EnvironmentID
	Inputs      Inputs
}

func OfRecording(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]execution.Held, record *Record) (staged execution.Action, err error) {
	staged, err = of(ctx, snapshot, excerpts, action, provisioner, downloads, left, buildAction, nil, record)
	sources := pluginhost.ResultSources(action.Declared)
	if err != nil || len(sources) == 0 {
		return staged, err
	}
	noTests := int(action.Declared.GetTest().GetReport().GetNoTestsExitCode())
	var cleared []string
	for _, source := range sources {
		file := source.GetFile()
		if file == "" {
			staged.StdoutAtMost = plan.ReportAtMost
			continue
		}
		at, asked, err := Sits(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory(), file)
		if err != nil {
			return execution.Action{}, err
		}
		// What its tool reports into is this run's alone: nothing it is
		// given is there.
		if slices.Contains(staged.Inputs, at) {
			return execution.Action{}, fmt.Errorf("%s is given %s, which is where its tool says what its plugin reads", action.Label, path.Join(snapshot.Paths[action.Repository], action.ProjectRoot, file))
		}
		if !slices.Contains(cleared, at) {
			cleared = append(cleared, at)
			staged.Outputs = append(staged.Outputs, asked)
		}
	}
	if staged.Told == nil {
		return execution.Action{}, fmt.Errorf("%s tells its confiner nothing, so nothing would clear what its tool reports into", action.Label)
	}
	if staged.Told, err = confine.Told(staged.Told, noTests, cleared); err != nil {
		return execution.Action{}, err
	}
	if noTests != 0 {
		staged.Outputs = append(staged.Outputs, idleAsked(action))
	}
	return staged, nil
}

// Reported is what an action's tool left where a result source of it
// says, as the grid answered the action: a file it was asked for as one
// more output (Of), or what it printed, which is brought only where it
// is no more than a plugin is given. It returns what is held, or what was
// printed, and how many bytes it holds; there is false where it left no
// file there.
func Reported(action plan.Action, source *pluginv1.ResultSource, done execution.Result) (held execution.Held, printed []byte, size int64, there bool, err error) {
	file := source.GetFile()
	if file == "" {
		if done.StdoutNotBrought > 0 {
			return execution.Held{}, nil, done.StdoutNotBrought, true, nil
		}
		return execution.Held{}, done.Stdout, int64(len(done.Stdout)), true, nil
	}
	_, asked, err := Sits(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory(), file)
	if err != nil {
		return execution.Held{}, nil, 0, false, err
	}
	held, there = done.Outputs[asked]
	if held.Directory {
		return execution.Held{}, nil, 0, false, nil
	}
	return held, nil, held.Digest.Size, there, nil
}

// Filled is what an evaluation's tool left at the directory it fills
// for its Plan (Evaluate.directory), as the grid answered the action: a
// place it was asked for as one more output (Of). There is false where
// it left nothing there.
func Filled(action plan.Action, done execution.Result) (held execution.Held, there bool, err error) {
	_, asked, err := Sits(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory(), action.Declared.GetEvaluate().GetDirectory())
	if err != nil {
		return execution.Held{}, false, err
	}
	held, there = done.Outputs[asked]
	return held, there, nil
}

// Ended returns the code by which an action's command ended: the one its
// confiner says at confine.IdleMark, where it ended 0 for the code by
// which the action's test's runner ends a run of no tests, and the code
// it ended by otherwise. A mark that holds anything else says nothing.
func Ended(action plan.Action, done execution.Result) int {
	code := int(action.Declared.GetTest().GetReport().GetNoTestsExitCode())
	if code == 0 || done.ExitCode != 0 {
		return done.ExitCode
	}
	held, there := done.Outputs[idleAsked(action)]
	if !there || held.Directory {
		return done.ExitCode
	}
	said := strconv.Itoa(code)
	sum := sha256.Sum256([]byte(said))
	if held.Digest == (execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(said))}) {
		return code
	}
	return done.ExitCode
}

// idleAsked is where an action's confiner says that its test's runner
// ended a run of no tests, as it is asked of the grid: relative to where
// the command runs, as every output is.
func idleAsked(action plan.Action) string {
	asked, _ := askedFrom(path.Join(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory()), confine.IdleMark)
	return asked
}

// Program prepares a service's complete input root and pinned tool environment,
// without executing the program. Bindings are set only inside confinement:
// what its root tells the confiner (execution.Action.Told), which the services
// runner starts it by, told it is a program (confine.Program).
func Program(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]execution.Held, bindings map[string]string) (execution.Action, error) {
	return of(ctx, snapshot, excerpts, action, provisioner, downloads, left, serviceProgram, bindings, nil)
}

type destination int

const (
	buildAction destination = iota
	serviceProgram
	localProgram
)

// LocalProgram uses exactly the service program's input selection and placement.
// The daemon prepares its own tool environment after materializing those inputs.
func LocalProgram(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, left map[string]execution.Held) (execution.Action, error) {
	return of(ctx, snapshot, excerpts, action, provisioner, nil, left, localProgram, nil, nil)
}

func of(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]execution.Held, to destination, exported map[string]string, record *Record) (staged execution.Action, err error) {
	ctx, span := telemetry.Start(ctx, "stage")
	defer func() {
		span.SetAttributes(attribute.Int("inputs", len(staged.Inputs)))
		telemetry.End(span, err)
	}()
	if err := plan.CheckHanded(action); err != nil {
		return execution.Action{}, err
	}
	// An action that says the platform it runs on (Action.platform) is
	// staged by the provisioner of that platform: sent with the
	// properties the settings name for it in place of the workers' own,
	// with its tools installed for it. One the settings name no workers
	// of is refused, and never run on the workers' own in its place.
	if named := action.Declared.GetPlatform(); named != "" {
		if provisioner, err = provisioner.On(named); err != nil {
			return execution.Action{}, fmt.Errorf("%s runs on %s: %w", action.Label, named, err)
		}
	}
	// Its own repository is at the top of its root (own), wherever the
	// workspace holds it (folder) and whatever it names it: an action of a
	// repository is one action, by one key, whether the repository is
	// built as a checkout of its own, alone in a workspace or beside
	// others. What an action of another repository left sits beneath
	// tools.External, and its home where it is (placed); files of
	// another repository's project it is handed sit in its own project.
	folder := snapshot.Paths[action.Repository]
	if left, err = placed(snapshot.Tree, action.Repository, left); err != nil {
		return execution.Action{}, fmt.Errorf("%s: %w", action.Label, err)
	}
	// A shared build's source groups are relative to the repository.
	files, err := snapshot.Select(ctx, action.Repository, action.Sources)
	if err != nil {
		return execution.Action{}, err
	}
	// What a group reads as committed is given as committed, generated
	// source included: nothing generates it for the action.
	var committed map[string]bool
	for i, group := range action.Sources {
		if !group.Committed {
			continue
		}
		read := files
		if len(action.Sources) > 1 {
			read, err = snapshot.Select(ctx, action.Repository, action.Sources[i:i+1])
			if err != nil {
				return execution.Action{}, err
			}
		}
		if committed == nil {
			committed = make(map[string]bool, len(read))
		}
		for _, file := range read {
			committed[file] = true
		}
	}
	inputs := make([]string, 0, len(files)+len(action.WorkspaceFiles))
	for _, file := range files {
		if !committed[file] && !action.AcceptsSnapshot(action.Repository, file) {
			continue
		}
		// Snapshot names are already relative to the root of this
		// repository. Reuse the strings across actions.
		inputs = append(inputs, file)
	}
	// What its own groups select of the checkout that it is not given,
	// where another action leaves files or generates source, is refused,
	// naming both: it would drop out of what it reads without a word.
	if err := unread(ctx, snapshot, action, files, committed); err != nil {
		return execution.Action{}, err
	}
	// What its tool reads above it, for the whole workspace, where it is.
	for _, file := range action.WorkspaceFiles {
		if _, _, _, err := snapshot.File(filepath.Join(snapshot.Root, filepath.FromSlash(folder), filepath.FromSlash(file))); err != nil {
			return execution.Action{}, fmt.Errorf("%s names %s as a file of its workspace, which the repository does not hold", action.Label, path.Join(folder, file))
		}
		inputs = append(inputs, path.Join(own, file))
	}
	// What it is handed of other projects, in the directory its tool
	// looks in.
	// Made only where something is: most actions are handed nothing.
	var copies map[string]execution.Copy
	// What the action is given of its own repository, once it is handed
	// some where it is: each file once.
	var given map[string]bool
	// Track full copies too when they can overlap an excerpt of our own.
	reduce := len(action.Handed) != 0 && excerpts != nil && !action.IsShared() &&
		(slices.ContainsFunc(action.Handed, func(h plan.Handed) bool { return len(h.Excerpted) > 0 }) ||
			record != nil && pattern.AnyReduced(action.Sources))
	var projections map[string]*providerSources
	if reduce {
		action.Sources = slices.Clip(action.Sources)
	}
	var whole map[string]bool
	for _, handed := range action.Handed {
		if len(handed.Patterns) == 0 {
			continue
		}
		files, err := snapshot.Within(ctx, handed.Repository, handed.Root, handed.Patterns)
		if err != nil {
			return execution.Action{}, err
		}
		from := snapshot.Paths[handed.Repository]
		// Handed of its own repository at its provider's own directory
		// ({root}), they are that repository's files where they are: the
		// action is given them as its own, beside its sources, and nothing
		// is copied over them.
		where := path.Join(action.ProjectRoot, handed.Into)
		if handed.Repository == action.Repository && where == path.Clean(path.Join(".", handed.Root)) {
			if reduce {
				action.Sources = append(action.Sources, providerGroup(handed))
			}
			if given == nil {
				given = make(map[string]bool, len(inputs))
				for _, input := range inputs {
					given[input] = true
				}
			}
			for _, file := range files {
				if at := path.Join(own, file); action.AcceptsSnapshot(handed.Repository, file) {
					if !reduce {
						whole = put(whole, at, true)
					}
					if !given[at] {
						given[at] = true
						inputs = append(inputs, at)
					}
				}
			}
			continue
		}
		within := make([]string, 0, len(files))
		for _, file := range files {
			if !action.AcceptsSnapshot(handed.Repository, file) {
				continue
			}
			rel, err := filepath.Rel(filepath.FromSlash("/"+handed.Root), filepath.FromSlash("/"+file))
			if err != nil {
				return execution.Action{}, err
			}
			within = append(within, filepath.ToSlash(rel))
		}
		// Dependencies of one directory may share a place (CheckHanded):
		// what each selects of it is placed there together, each file once.
		at := path.Join(own, action.ProjectRoot, handed.Into)
		if reduce {
			if projections[at] == nil {
				projections = put(projections, at, &providerSources{repository: handed.Repository, root: handed.Root})
			}
			projections[at].groups = append(projections[at].groups, providerGroup(handed))
		}
		if placed, is := copies[at]; is {
			within = append(placed.Files, within...)
			slices.Sort(within)
			within = slices.Compact(within)
		}
		copies = put(copies, at, execution.Copy{
			From:  filepath.Join(snapshot.Root, filepath.FromSlash(from), filepath.FromSlash(handed.Root)),
			Files: within,
		})
	}
	// What it is given of a file as its excerpt is written in the
	// file's place, as its plugin says its tool reads it (Excerpt).
	inputs, written, err := excerpted(ctx, snapshot, excerpts, action, folder, inputs, whole, record)
	if err != nil {
		return execution.Action{}, err
	}
	for at, provider := range projections {
		if !pattern.AnyReduced(provider.groups) {
			continue
		}
		placed := copies[at]
		selection := plan.Action{Repository: provider.repository, Label: action.Label, Sources: provider.groups}
		var same *Record
		if provider.repository == action.Repository {
			same = record
		}
		kept, cutFiles, err := projectSources(ctx, snapshot, excerpts, selection, snapshot.Paths[provider.repository], placed.Files, nil, same, provider.root)
		if err != nil {
			return execution.Action{}, err
		}
		placed.Files = kept
		placed.Written = cutFiles
		copies[at] = placed
	}
	// A projection is sufficient only if no destination also receives
	// the full file. Resolve overlaps after staging every copy, in any order.
	if record != nil && len(record.Inputs) != 0 && len(copies) != 0 {
		for _, name := range inputs {
			delete(record.Inputs, name)
		}
		for at, copy := range copies {
			if provider := projections[at]; provider != nil && provider.repository == action.Repository {
				for _, name := range copy.Files {
					delete(record.Inputs, path.Join(provider.root, name))
				}
			}
		}
	}
	for _, file := range action.Arranged {
		// Above the project, a file is written for the workspace, and
		// never in place of a workspace file the action reads: nothing
		// the run read is shadowed.
		if above(action.ProjectRoot, file.Path) && slices.Contains(action.WorkspaceFiles, path.Clean(file.Path)) {
			return execution.Action{}, fmt.Errorf("%s writes %s for its workspace, which is a workspace file it reads", action.Label, path.Join(folder, file.Path))
		}
		at := path.Join(own, file.Path)
		if _, over := written[at]; over {
			return execution.Action{}, fmt.Errorf("%s writes %s, which is a file it is given", action.Label, at)
		}
		written = put(written, at, execution.Written{Content: file.Content, Executable: file.Executable})
	}
	// An action's own files (Action.files), in its directory or its
	// home: never where Arrange writes one for it, which would replace
	// the other without a word.
	for _, file := range action.Declared.GetFiles() {
		at, _, err := Sits(own, action.ProjectRoot, "", file.GetPath())
		if err != nil {
			return execution.Action{}, err
		}
		if _, over := written[at]; over {
			return execution.Action{}, fmt.Errorf("%s is given %s, where what it was handed is arranged for its tool", action.Label, file.GetPath())
		}
		written = put(written, at, execution.Written{Content: file.GetContent(), Executable: file.GetExecutable()})
	}
	// Nothing written is beneath another written: one would be a file
	// where the other needs a directory.
	for at := range written {
		for dir := path.Dir(at); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if _, over := written[dir]; over {
				return execution.Action{}, fmt.Errorf("%s writes %s, and %s beneath it as though it were a directory", action.Label, dir, at)
			}
		}
	}
	// Nothing written is put where a file of the source is: one would
	// replace the other without a word.
	for _, input := range inputs {
		if _, over := written[input]; over {
			return execution.Action{}, fmt.Errorf("%s writes %s, which is a file it is given", action.Label, input)
		}
	}
	command := action.Declared.GetCommand()
	arguments, environment := command.GetArguments(), command.GetEnvironment()
	var held map[string]execution.Held
	for at, each := range left {
		if _, over := written[at]; over {
			return execution.Action{}, fmt.Errorf("%s writes %s, which is where what another action left is given it", action.Label, at)
		}
		held = put(held, at, each)
	}
	// What a shared fetch downloads is brought by the asset service and
	// placed in the root by digest, beside the home; the command unpacks
	// each where the fetch says, and reaches nothing.
	fetch := action.Declared.GetFetch() != nil || action.Declared.GetSharedFetch() != nil
	if declared := action.Declared.GetSharedFetch().GetDownloads(); len(declared) > 0 {
		if declared[0].GetFile() != "" {
			return execution.Action{}, fmt.Errorf("verified archives are staged directly")
		}
		if downloads == nil {
			return execution.Action{}, fmt.Errorf("%s downloads, and the daemon was given no asset service to download with (grid.assets)", action.Label)
		}
		var unpacking, cutting []string
		for _, each := range declared {
			// A download that is cut into parts has no checksum of the
			// whole: it is fetched unchecked, and each part is checked
			// where it is cut.
			digest, err := downloads.Fetch(ctx, each.GetUrl(), each.GetSha256())
			if err != nil {
				return execution.Action{}, fmt.Errorf("%s: %w", action.Label, err)
			}
			at := path.Join(tools.Downloads, digest.Hash)
			held = put(held, at, execution.Held{Digest: digest})
			archive, err := filepath.Rel(filepath.FromSlash("/"+path.Join(own, action.ProjectRoot)), filepath.FromSlash("/"+at))
			if err != nil {
				return execution.Action{}, err
			}
			for _, part := range each.GetParts() {
				_, as, err := Sits(own, action.ProjectRoot, "", part.GetPath())
				if err != nil {
					return execution.Action{}, err
				}
				kind, sum := "sha256", part.GetSha256()
				if part.GetSha1() != "" {
					kind, sum = "sha1", part.GetSha1()
				}
				cutting = append(cutting, filepath.ToSlash(archive), strconv.FormatUint(part.GetOffset(), 10), strconv.FormatUint(part.GetLength(), 10), kind, sum, as, each.GetUrl())
			}
			if len(each.GetParts()) > 0 {
				continue
			}
			_, into, err := Sits(own, action.ProjectRoot, "", each.GetInto())
			if err != nil {
				return execution.Action{}, err
			}
			unpacking = append(unpacking, filepath.ToSlash(archive), into)
		}
		// An action's downloads are all of one form (pluginhost), so one
		// command places them.
		arguments, environment, fetch = download.Unpacking(unpacking...), nil, false
		if len(cutting) > 0 {
			arguments = download.Cutting(cutting...)
		}
	}
	// A shared fetch of what its lock holds whole has no command and
	// downloads nothing: the host's command places nothing, the files it
	// was given are what it leaves, and it reaches nothing.
	if action.IsShared() && len(arguments) == 0 {
		arguments, environment, fetch = download.Unpacking(), nil, false
	}
	declared := action.Declared.GetOutputs()
	outputs := make([]string, 0, len(declared))
	for _, output := range declared {
		asked, err := askedOutput(action.ProjectRoot, command.GetDirectory(), output.GetPath())
		if err != nil {
			return execution.Action{}, err
		}
		outputs = append(outputs, asked)
	}
	// What it is handed sits where the other action left it. A file of
	// the repository that the action reads at that place would be two
	// sources of one path, as Bazel refuses a generated file named as a
	// source file is; the grid refuses it too, and says less of why.
	// What is handed of other projects is placed apart (Handed.Into):
	// generated source goes among it by design (generated), and nothing
	// handed sits at the very place of one.
	// It is said by where it is in the workspace, which a person reads,
	// not by where it sits in the action's root.
	if at, is := shadowed(inputs, copies, left); is {
		return execution.Action{}, plan.Shadows(action, path.Join(folder, at))
	}
	platform := provisioner.Platform
	within := maps.Clone(action.Environment)
	bindings := [2]map[string]string{exported}
	// A test with services has a network: its runner sandbox's, which
	// holds a loopback, its services and nothing else; it runs only where
	// it is sent below, on the runners that make such a sandbox, which
	// refuse an action that names none. Any other action that reaches the
	// network, a fetch or a program, is sent to the runner sandboxes whose
	// policy lets them reach it (execution.NetworkProperty); every other action to
	// those that reach nothing.
	// A test with no services runs on the runner sandboxes that reach
	// nothing, as any step of a build does: its sandbox's loopback is its
	// own, and it listens there at any port, as Go's httptest does.
	network := fetch || to != buildAction
	runner := ""
	if beside := action.Beside; beside != nil {
		// What runs beside it, its services, runs on the grid's own
		// workers, where their programs were made: so does it.
		if action.Declared.GetPlatform() != "" {
			return execution.Action{}, fmt.Errorf("%s runs on %s, and is a test given services, which runs beside them on the grid's own workers: a test given services says no platform", action.Label, action.Declared.GetPlatform())
		}
		network = true
		// A test with services: what to start beside it is in its root, so
		// in its key; it is told what they export; and it is sent to the
		// runner that makes a runner sandbox for each action. Nothing else
		// stands where the runner reads what to start: not a file of the
		// repository, nor one written for the action, nor one another
		// action left in its home.
		if taken(inputs, written, held, copies) {
			return execution.Action{}, fmt.Errorf("%s is given %s, which is where what its runner sandbox holds is written", action.Label, RunnerSandbox)
		}
		written = put(written, RunnerSandbox, execution.Written{Content: beside.Sandbox})
		// What they export is set as written, inside what confines the
		// action and nowhere else (Use): it is what the repository's
		// catalog says, and reaches nothing that starts or confines the
		// action. One set again, by its plugin or anything else, is
		// refused there.
		bindings[1] = beside.Environment
		runner = execution.RunnerSandboxes
	}
	if runner != "" {
		platform = make(map[string]string, len(provisioner.Platform)+1)
		for k, v := range provisioner.Platform {
			platform[k] = v
		}
		platform[execution.RunnerProperty] = execution.RunnerSandboxes
	} else if network {
		platform = execution.Reaching(provisioner.Platform)
	}
	for _, values := range bindings {
		// Most actions are given nothing this way, and are not made to
		// pay for the order a refusal is said in.
		if len(values) == 0 {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(values)) {
			if _, twice := within[name]; twice {
				return execution.Action{}, fmt.Errorf("%s is given %s by both test configuration and a service", action.Label, name)
			}
			if within == nil {
				within = make(map[string]string, len(values))
			}
			within[name] = values[name]
		}
	}
	// A test is told where its repository is, as it stands in its root:
	// what it reads beyond its package it finds there, and never by
	// looking up from where it runs. Nothing else names it: not its
	// Component's catalog file, a service, nor the plugin that made it.
	if action.IsTest() {
		_, given := within[SourceVariable]
		if _, said := environment[SourceVariable]; given || said {
			return execution.Action{}, fmt.Errorf("%s must be given %s as it is, and what runs it sets %s itself", action.Label, SourceVariable, SourceVariable)
		}
		if within == nil {
			within = map[string]string{}
		}
		from := path.Join(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory())
		up, err := filepath.Rel(filepath.FromSlash("/"+from), filepath.FromSlash("/"+own))
		if err != nil {
			return execution.Action{}, err
		}
		within[SourceVariable] = filepath.ToSlash(up)
	}
	// Every action that reaches no network runs at the grid's one root
	// (provisioner.Root) and is recorded: it is sent to the workers that
	// run there and record what it touches (execution.Recorded), so its
	// platform says so, and its key, and the confiner is told the root,
	// to run it nowhere else; and it is kept by what they saw it touch
	// (observed), and found again by that. What reaches the network, a
	// fetch and a program, runs where no root is fixed and is never
	// recorded. A test given services runs in a build directory of its
	// own, two at once, where the root is no place it has, and is refused
	// where it names it; its runner records nothing of what it touches,
	// so it is kept by all it is given, the whole repository where it is
	// given that.
	atRoot := provisioner.Root != "" && !network
	observed := !network && action.Beside == nil && provisioner.CanRecord()
	if action.Beside != nil && namesRoot(provisioner.Root, arguments, environment, within) {
		return execution.Action{}, fmt.Errorf("%s names the grid's root %s, and is a test given services, which runs in a build directory of its own: it is held to no root", action.Label, provisioner.Root)
	}
	if observed {
		platform = provisioner.Recorded()
	}
	// An action that generates source in place is sent to the workers
	// that give it its root to write and keep what it changed, which run
	// at the grid's root and record what it touches.
	changes := action.Declared.GetChanges() != nil
	if changes {
		if !atRoot || !observed {
			return execution.Action{}, fmt.Errorf("%s generates source in place, and runs where what it touches is not recorded: it reaches no network and runs at the grid's root, or not at all", action.Label)
		}
		platform = execution.Changing(platform)
	}
	staged = execution.Action{
		CPU: int64(action.Declared.GetResources().GetCpu()), MemoryBytes: int64(action.Declared.GetResources().GetMemoryBytes()),
		Label: action.Label.String(),
		// Its files are read from its repository's directory, and each
		// sits at its path there in the root.
		Root:    snapshot.Directory(action.Repository),
		Inputs:  inputs,
		Files:   snapshot,
		Held:    held,
		Copies:  copies,
		Written: written,
		Outputs: outputs,
		// In its project's directory, or beneath it where its command
		// says so, which the plugin host held to the project.
		WorkingDirectory: path.Join(own, action.ProjectRoot, action.Declared.GetCommand().GetDirectory()),
		Arguments:        arguments,
		Environment:      environment,
		Platform:         platform,
		Fresh:            action.Fresh || action.Declared.GetFetch().GetFresh(),
		Observed:         observed,
		Changes:          changes,
	}
	for i := range arguments {
		if pluginhost.IsActionIDArgument(action.Declared, i) {
			staged.ActionIDArguments = append(staged.ActionIDArguments, i)
		}
	}
	if to == localProgram {
		return staged, nil
	}
	var identity **tools.EnvironmentID
	if record != nil {
		identity = &record.Environment
	}
	var selected map[string][]string
	if files := action.Declared.GetSharedFetch().GetToolFiles(); len(files) != 0 {
		selected = make(map[string][]string, len(files))
		for tool, selection := range files {
			selected[tool] = selection.GetPaths()
		}
	}
	staged, err = provisioner.UseRecording(ctx, staged, own, action.Declared.GetTools(), network, within, selected, identity)
	// The confiner is told the root where the action reaches no network
	// (tools.Provisioner.Use), to run it nowhere else.
	return staged, err
}

// namesRoot says whether a command's arguments or environments name the
// grid's root: a place only where the action runs at it.
func namesRoot(root string, arguments []string, environments ...map[string]string) bool {
	if root == "" {
		return false
	}
	if slices.ContainsFunc(arguments, func(each string) bool { return strings.Contains(each, root) }) {
		return true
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

// own is where an action's own repository is in its root: at the top.
const own = "."

// placed returns what an action of a repository is handed, each thing
// by where it sits in the action's root, of what is kept by where it
// sits in the workspace (Left): what is in the action's own repository's
// directory, at the top; what is in another repository's, beneath
// tools.External, in a directory of the workspace's name for that
// repository, never of where the workspace holds it; and anything else,
// its home, where it is. Where nothing moves, as for every action of a
// checkout built on its own, what was handed is returned as it is. Two
// places of the workspace that would sit at one place in the root are
// refused, naming both: neither is dropped for the other.
func placed(tree source.Tree, repository string, left map[string]execution.Held) (map[string]execution.Held, error) {
	if len(left) == 0 || (len(tree.Paths) == 1 && tree.Paths[repository] == own) {
		return left, nil
	}
	out := make(map[string]execution.Held, len(left))
	for at, held := range left {
		in := place(tree, repository, at)
		if _, there := out[in]; there {
			return nil, collided(tree, repository, left, at, in)
		}
		out[in] = held
	}
	return out, nil
}

// collided says which two places of the workspace an action of a
// repository would be handed at one place of its root (placed), the
// first of them first.
func collided(tree source.Tree, repository string, left map[string]execution.Held, at, in string) error {
	first, second := at, at
	for other := range left {
		if other != at && place(tree, repository, other) == in {
			first, second = min(other, at), max(other, at)
		}
	}
	return fmt.Errorf("it is handed %s and %s of the workspace, which would both be at %s in its root", first, second, in)
}

// place returns where a place of the workspace sits in the root of an
// action of a repository (placed): in the one repository's directory
// that holds it. No repository's directory is within another's: a
// snapshot of such a workspace is refused (source.Keeper.Take), so a
// place is never in two.
func place(tree source.Tree, repository, at string) string {
	// Its home is no repository's, even where one is at the top of the
	// workspace.
	if at == tools.Home || strings.HasPrefix(at, tools.Home+"/") {
		return at
	}
	for name, folder := range tree.Paths {
		var within string
		switch {
		case folder == own || folder == "":
			within = at
		case at == folder:
			within = own
		case strings.HasPrefix(at, folder) && at[len(folder)] == '/':
			within = at[len(folder)+1:]
		default:
			continue
		}
		if name == repository {
			return within
		}
		return path.Join(tools.External, name, within)
	}
	return at
}

// taken says whether something of the action's own already stands where
// what its runner sandbox holds is written: a file of the repository it
// reads, one written for it, or one another action left.
func taken(inputs []string, written map[string]execution.Written, held map[string]execution.Held, copies ...map[string]execution.Copy) bool {
	reserved := func(at string) bool {
		at = path.Clean(at)
		return at == "." || at == RuntimeDirectory || strings.HasPrefix(at, RuntimeDirectory+"/") || strings.HasPrefix(RuntimeDirectory, at+"/")
	}
	for _, at := range inputs {
		if reserved(at) {
			return true
		}
	}
	for at := range written {
		if reserved(at) {
			return true
		}
	}
	for at := range held {
		if reserved(at) {
			return true
		}
	}
	for _, group := range copies {
		for at, copy := range group {
			for file := range copy.Written {
				if reserved(path.Join(at, file)) {
					return true
				}
			}
			for _, file := range copy.Files {
				if reserved(path.Join(at, file)) {
					return true
				}
			}
		}
	}
	return false
}

const (
	// RunnerSandbox is where in an action's root what its runner sandbox
	// holds is written (frontseat.sandbox.v1alpha1.RunnerSandbox).
	RunnerSandbox = testservice.RunnerDescription
	// SourceVariable is what a test is told its repository is at: a
	// path from the directory it runs in, in its root. What it reads of
	// the repository beyond its own package, as its Component's catalog
	// file names it (spec.frontseat.test.inputs), is beneath it.
	SourceVariable = "FRONTSEAT_TEST_SRCDIR"
	// RuntimeDirectory is masked from the consuming test's mounted view.
	RuntimeDirectory = testservice.RuntimeDirectory
)

// shadowed returns a place something handed sits at where a file the
// action reads of the repository is, or is within, or where what it is
// handed of another project is placed. The inputs are files, so each
// handed place is looked for among them in order, by itself and as a
// directory. An action handed nothing is not looked at.
func shadowed(inputs []string, copies map[string]execution.Copy, left map[string]execution.Held) (string, bool) {
	if len(left) == 0 {
		return "", false
	}
	// A few places, as most actions are handed, are each looked for
	// among the inputs as they are; many are looked up among them in
	// order. Either way the first place in order is the one named.
	if len(left) <= lookedFor {
		var few [lookedFor]string
		n := 0
		for at := range left {
			few[n] = at
			n++
		}
		slices.Sort(few[:n])
		for _, at := range few[:n] {
			if _, placed := copies[at]; placed {
				return at, true
			}
			for _, input := range inputs {
				if strings.HasPrefix(input, at) && (len(input) == len(at) || input[len(at)] == '/') {
					return at, true
				}
			}
		}
		return "", false
	}
	sorted := slices.Clone(inputs)
	slices.Sort(sorted)
	places := make([]string, 0, len(left))
	for at := range left {
		places = append(places, at)
	}
	slices.Sort(places)
	for _, at := range places {
		if _, placed := copies[at]; placed {
			return at, true
		}
		// The place itself, or the first file within it: which is not
		// the file after the place, where a neighbour's name sorts
		// between the two ("made-x" between "made" and "made/").
		if _, found := slices.BinarySearch(sorted, at); found {
			return at, true
		}
		if i, _ := slices.BinarySearch(sorted, at+"/"); i < len(sorted) && strings.HasPrefix(sorted[i], at+"/") {
			return at, true
		}
	}
	return "", false
}

// lookedFor is how many handed places are each looked for among an
// action's inputs as they are, before the inputs are put in order.
const lookedFor = 4

// above reports whether a file of the repository is not beneath a
// project's directory.
func above(project, file string) bool {
	rel, err := filepath.Rel(filepath.FromSlash("/"+project), filepath.FromSlash("/"+file))
	return err != nil || rel == ".." || strings.HasPrefix(rel, "../")
}

// Left returns what an action that passed left, of what the grid says it
// left: each thing by where it sits in the workspace, which an action
// that needs it is handed it by (placed puts it where that action finds
// it, in its own root). It also returns the first output the
// action says it writes and did not leave, as the action wrote it; an
// action that passed leaves what it says it writes, or whatever needs it
// would run without it. An output it says it may not leave is not
// missed.
func Left(tree source.Tree, action plan.Action, outputs map[string]execution.Held) (left map[string]execution.Held, missing string, err error) {
	left = map[string]execution.Held{}
	for _, output := range action.Declared.GetOutputs() {
		// Asked of the grid from where it ran, its repository at the top
		// of its root; kept by where it sits in the workspace.
		asked, err := askedOutput(action.ProjectRoot, action.Declared.GetCommand().GetDirectory(), output.GetPath())
		if err != nil {
			return nil, "", err
		}
		at := Place(tree.Paths[action.Repository], action.ProjectRoot, output.GetPath())
		held, there := outputs[asked]
		switch {
		case there:
			left[at] = held
		case !output.GetOptional():
			return left, output.GetPath(), nil
		}
	}
	return left, "", nil
}

// A clean project-relative output already has the spelling the grid
// expects when the command runs at the project root.
func askedOutput(projectRoot, directory, output string) (string, error) {
	name := strings.TrimSuffix(output, "/")
	if directory == "" && !strings.HasPrefix(name, "~/") && !strings.Contains(name, "\\") && pattern.Local(name) && path.Clean(name) == name {
		return name, nil
	}
	_, asked, err := Sits(own, projectRoot, directory, output)
	return asked, err
}

// Sits returns where an output of an action sits in the action's root,
// given where its repository is there (own, the top, for every action
// of the grid; its directory in the workspace for whoever keeps it by
// where it is there), its project's directory and the directory beneath that its command runs
// in, empty for the project's own; and how it is asked of the grid:
// relative to where the command runs. An output is in the action's
// project, or, written "~/…", in its home. It is where an action that
// reads the output finds it.
func Sits(repository, projectRoot, directory, output string) (at, asked string, err error) {
	at = Place(repository, projectRoot, output)
	asked, err = askedFrom(path.Join(repository, projectRoot, directory), at)
	return at, asked, err
}

// askedFrom is how what sits at a place of an action's root is asked of
// the grid: relative to where its command runs.
func askedFrom(directory, at string) (string, error) {
	rel, err := filepath.Rel(filepath.FromSlash("/"+directory), filepath.FromSlash("/"+at))
	return filepath.ToSlash(rel), err
}

// Place returns where an output of an action sits in the action's root:
// the first of what Sits returns, for whoever asks nothing of the grid.
func Place(repository, projectRoot, output string) string {
	output = strings.TrimSuffix(output, "/")
	if rest, inHome := strings.CutPrefix(output, "~/"); inHome {
		return path.Join(tools.Home, rest)
	}
	return path.Join(repository, projectRoot, output)
}

// put puts a value in a map, made where there is none yet, and returns
// the map.
func put[V any](m map[string]V, at string, value V) map[string]V {
	if m == nil {
		m = map[string]V{}
	}
	m[at] = value
	return m
}

// unread refuses an action given the whole repository a file of the
// checkout its own source groups select (plan.Action.Unexcluded) that it
// is not given (files, committed): one where another action leaves files
// (plan.Action.Shadowed), or one of a generated region not bound into it
// at its place. It names the file and that action.
func unread(ctx context.Context, snapshot *source.Snapshot, action plan.Action, files []string, committed map[string]bool) error {
	if len(action.Unexcluded) == 0 || action.IsShared() {
		return nil
	}
	wanted, err := snapshot.Select(ctx, action.Repository, action.Unexcluded)
	if err != nil {
		return err
	}
	given := make(map[string]bool, len(files))
	for _, file := range files {
		if committed[file] || action.AcceptsSnapshot(action.Repository, file) {
			given[file] = true
		}
	}
	refuse := func(file string, by fmt.Stringer, made string) error {
		return fmt.Errorf("%s reads %s of the checkout, where %s %s: it would be given nothing there, and the file is not read as it is; remove it from the checkout, or read what %s leaves", action.Label, file, by, made, by)
	}
	for _, file := range wanted {
		if given[file] {
			continue
		}
		if claim, covered := coveringClaim(action, file); covered {
			if !boundAt(action, claim, file) {
				return refuse(file, claim.Producer, "generates source")
			}
			continue
		}
		for _, shadow := range action.Shadowed {
			if file == shadow.Place || strings.HasPrefix(file, shadow.Place+"/") {
				return refuse(file, shadow.By, "leaves what it makes")
			}
		}
	}
	return nil
}

// coveringClaim is the generated region a file of the action's repository
// is in, if any.
func coveringClaim(action plan.Action, file string) (plan.GeneratedSource, bool) {
	for _, claim := range action.GeneratedSources {
		if claim.Covers(action.Repository, file) {
			return claim, true
		}
	}
	return plan.GeneratedSource{}, false
}

// boundAt reports whether a generated region is bound into an action so
// that the file is given it at its own place, as its producer left it.
func boundAt(action plan.Action, claim plan.GeneratedSource, file string) bool {
	for _, bound := range action.Artifacts {
		if bound.Source.Producer != claim.Producer || path.Clean(bound.Source.Directory) != path.Clean(claim.Directory) {
			continue
		}
		base := path.Join(action.ProjectRoot, bound.Into)
		rel := file
		if base != "." {
			if !strings.HasPrefix(file, base+"/") {
				continue
			}
			rel = file[len(base)+1:]
		}
		if bound.Within != "" && !strings.HasPrefix(rel, bound.Within+"/") {
			continue
		}
		if bound.Accepts(rel) {
			return true
		}
	}
	return false
}

// Archive hands the CAS file to consumers directly. It needs neither an
// input tree nor a command that copies bytes already in the grid.
func Archive(ctx context.Context, snapshot *source.Snapshot, action plan.Action, p *tools.Provisioner, downloads download.Fetcher) (execution.Result, error) {
	d := action.Declared.GetSharedFetch().GetDownloads()[0]
	// The native manager owns custom registry routing. Resolve the same
	// mise environment once per repository before requesting any public URL.
	if strings.HasPrefix(d.GetUrl(), "https://registry.npmjs.org/") {
		env, err := p.Environment(ctx, snapshot.Directory(action.Repository), snapshot, own, nil, nil, tools.Layout{})
		if err != nil {
			return execution.Result{}, err
		}
		for _, entry := range env {
			key, value, _ := strings.Cut(entry, "=")
			switch strings.ToLower(key) {
			case "pnpm_config_registry", "npm_config_registry":
				if strings.TrimSuffix(value, "/") != "https://registry.npmjs.org" {
					if action.Declared.GetOutputs()[0].GetOptional() {
						return execution.Result{}, nil
					}
					return execution.Result{}, fmt.Errorf("a required public npm archive conflicts with the configured registry")
				}
			}
		}
	}
	raw, err := hex.DecodeString(d.GetSha512())
	if err != nil || len(raw) != 64 || downloads == nil {
		return execution.Result{}, fmt.Errorf("%s: expected a SHA-512 archive and downloader", action.Label)
	}
	_, name, err := Sits(own, action.ProjectRoot, "", d.GetFile())
	if err != nil {
		return execution.Result{}, err
	}
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(raw)
	held, err := downloads.Fetch(ctx, d.GetUrl(), integrity)
	if err != nil {
		if ctx.Err() != nil {
			return execution.Result{}, ctx.Err()
		}
		if !errors.Is(err, download.ErrIntegrity) {
			return execution.Result{}, err
		}
		return execution.Result{ExitCode: 1, Stderr: []byte(err.Error())}, nil
	}
	return execution.Result{Outputs: map[string]execution.Held{name: {Digest: held}}}, nil
}

// EnvironmentID uses the same platform, tool order and command environment
// as of for an ordinary build action.
func EnvironmentID(ctx context.Context, snapshot *source.Snapshot, action plan.Action, p *tools.Provisioner) (*tools.EnvironmentID, error) {
	if named := action.Declared.GetPlatform(); named != "" {
		var err error
		if p, err = p.On(named); err != nil {
			return nil, err
		}
	}
	return p.EnvironmentID(ctx, snapshot.Directory(action.Repository), snapshot, own, action.Declared.GetTools(), action.Declared.GetCommand().GetEnvironment())
}
