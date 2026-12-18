// Package publish runs what publishes a release (the action kind Publish) where
// the daemon is: its tool's own way of sending a release somewhere, a
// forge's command line or a registry's client, with the tools the
// repository pins, brought from the grid. It is given its unit's
// artifacts, brought from the grid into one directory, each beneath the
// namespace and the name of the Component it belongs to, with a file of
// their sha256s beside them (by their base names, where it is given them
// as arguments), runs in the directory of its own
// Component's artifacts, and is given the variables of where the daemon runs
// that it names and the daemon was told it may be given, which is how
// its tool is handed a token. Nothing of it is an action of the grid,
// and nothing is kept of it but whether it passed.
package publish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	execport "github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/here"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/core/plain"
)

// Checksums is the file of its artifacts' sha256s a publish is given
// beside them, as sha256sum writes and reads one.
const Checksums = "checksums.txt"

// Runner runs what publishes for one release.
type Runner struct {
	// Grid brings a tool's tree, and an artifact, here.
	Grid execport.Materializing
	// Tools is where its tools are asked of: one provisioner for the
	// release, renewed where a publish finds the grid let a tool go.
	Tools *tools.Shared
	// Kept is the directory its work is kept in while it runs, and tool
	// trees for as long as the daemon does.
	Kept string
	// Given are the variables of where the daemon runs that a publish
	// may be given: those the daemon was told. One a publish names that
	// is not among them is not given.
	Given []string
}

// Artifact is a file a unit ships, as the grid holds it: of the
// Component it belongs to, by its path among that Component's.
type Artifact struct {
	// Of is the directory of its Component's artifacts (Of).
	Of   string
	Name string
	Held execport.Held
}

// Of is the directory of a Component's artifacts, from the directory of
// what a publish is given: its namespace, then its name, so that two
// Components' files of one name are kept apart.
func Of(namespace, name string) string {
	return path.Join(namespace, name)
}

// Given is where an artifact is given to a publish, from the directory
// of what it is given.
func (a Artifact) Given() string {
	return path.Join(a.Of, a.Name)
}

// Release is what a publish is given of the unit it publishes.
type Release struct {
	Version    pluginhost.Version
	Artifacts  []Artifact
	Notes      string
	Remote     string
	Prerelease bool
	// Own is the directory of the artifacts of the Component that owns
	// the project of the action that publishes (Of), where it runs;
	// empty where no entity owns it, which runs in the directory of them
	// all.
	Own string
}

// Within is how long one publish may take: a tool that never answers
// would hold the daemon's one release for as long as it runs.
const Within = 30 * time.Minute

// printed is how much of what a publish printed is said of it: its end.
const printed = 64 << 10

// Named holds an artifact's name to one a publish can be given: a path
// beneath its Component's directory, with slashes, which reaches a
// command line, so each of its parts plain text that is no option; and a
// file a package left by its own name is no hidden file, as a file
// within a directory it left may be. It says why not, never repeating a
// name that is no plain text.
func Named(name string) error {
	if !plain.Text(name) || name == "" || strings.Contains(name, "\\") || path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) {
		return fmt.Errorf("an artifact has a name that is no plain path of files")
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, "-") {
			return fmt.Errorf("the artifact %s has a part that begins as an option does", name)
		}
	}
	if strings.HasPrefix(name, ".") && !strings.Contains(name, "/") {
		return fmt.Errorf("the artifact %s is named as a hidden file is", name)
	}
	return nil
}

// Flat says two files a publish given its artifacts as arguments
// (pluginhost.NamesArtifacts) would be given of one base name, whatever
// its case, each by where it is given, in order: a forge's release, as
// GitHub's, holds its files by their base names, and could hold only one
// of them. The file of sums is one of them.
func Flat(artifacts []Artifact) (string, string, bool) {
	given := []string{Checksums}
	for _, each := range artifacts {
		given = append(given, each.Given())
	}
	slices.Sort(given)
	seen := map[string]string{}
	for _, each := range given {
		base := strings.ToLower(path.Base(each))
		if other, taken := seen[base]; taken {
			return other, each, true
		}
		seen[base] = each
	}
	return "", "", false
}

// without is text with each of the values left out, and what each
// becomes trimmed or line by line: the longest first, so that one value
// that begins another does not leave the other's end.
func without(text string, values []string) string {
	var secrets []string
	for _, value := range values {
		for _, each := range append([]string{value, strings.TrimSpace(value)}, strings.Split(value, "\n")...) {
			if each = strings.TrimSpace(each); each != "" && !slices.Contains(secrets, each) {
				secrets = append(secrets, each)
			}
		}
		if value != "" && !slices.Contains(secrets, value) {
			secrets = append(secrets, value)
		}
	}
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, each := range secrets {
		pairs = append(pairs, each, "…")
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// Run runs an action that publishes, for a unit. It is an error where
// it could not be run, took longer than Within or ended with a non-zero
// exit code, with the end of what it printed, whatever it was given of
// where the daemon runs left out. Whatever it started is ended with it.
func (r Runner) Run(ctx context.Context, snapshot *source.Snapshot, action plan.Action, of Release) error {
	what := "the publish " + action.Label.String()
	ctx, cancel := context.WithTimeout(ctx, Within)
	defer cancel()
	if err := os.MkdirAll(r.Kept, 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(r.Kept, "publish-")
	if err != nil {
		return err
	}
	// What it was given is its own to delete: a directory made here,
	// for this run, which nothing else names.
	defer os.RemoveAll(work)
	given, root := filepath.Join(work, "given"), filepath.Join(work, "work")
	for _, dir := range []string{given, root} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	artifacts := slices.Clone(of.Artifacts)
	slices.SortFunc(artifacts, func(a, b Artifact) int { return strings.Compare(a.Given(), b.Given()) })
	// A publish given its artifacts as arguments hands them to what holds
	// them by their base names, as a forge's release does, so its sums
	// name each by its base name, which a release has held unique (Flat):
	// they check the files as they are downloaded. Any other names each
	// by where it is given.
	flat := pluginhost.NamesArtifacts(action.Declared)
	var files []string
	var sums strings.Builder
	for i, each := range artifacts {
		if err := Named(each.Name); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		at := each.Given()
		switch {
		case each.Of == "" || path.Clean(each.Of) != each.Of || strings.Count(each.Of, "/") != 1 || Named(each.Of) != nil:
			return fmt.Errorf("%s: the artifact %s is of no Component", what, each.Name)
		case i > 0 && artifacts[i-1].Given() == at:
			return fmt.Errorf("%s: two artifacts are given as %s", what, at)
		case each.Held.Directory:
			return fmt.Errorf("%s: the artifact %s is a directory", what, at)
		case !each.Held.Digest.Valid():
			return fmt.Errorf("%s: the artifact %s is held by what is no sha256", what, at)
		}
		into := filepath.Join(given, filepath.FromSlash(at))
		// A file one artifact is given at, which a release refuses to be
		// the directory of another's, would be found in the way of the
		// other's here.
		if err := os.MkdirAll(filepath.Dir(into), 0o755); err != nil {
			return fmt.Errorf("%s: the artifact %s could not be given: %w", what, at, err)
		}
		if err := r.Grid.Materialize(ctx, each.Held, into); err != nil {
			return fmt.Errorf("%s: the artifact %s could not be brought: %w", what, at, err)
		}
		summed := at
		if flat {
			summed = path.Base(at)
		}
		fmt.Fprintf(&sums, "%s  %s\n", each.Held.Digest.Hash, summed)
		files = append(files, into)
	}
	if len(artifacts) > 0 {
		if err := os.WriteFile(filepath.Join(given, Checksums), []byte(sums.String()), 0o644); err != nil {
			return err
		}
		files = append(files, filepath.Join(given, Checksums))
		slices.Sort(files)
	}
	// It runs in the directory of its own Component's artifacts, made
	// where that Component shipped none; where no entity owns it, in
	// the directory of them all.
	in := given
	if of.Own != "" {
		if strings.Count(of.Own, "/") != 1 || Named(of.Own) != nil {
			return fmt.Errorf("%s: it is owned by no Component its artifacts can be given beneath", what)
		}
		in = filepath.Join(given, filepath.FromSlash(of.Own))
		if err := os.MkdirAll(in, 0o755); err != nil {
			return err
		}
	}
	// Its own files, in a directory of their own beside the artifacts'
	// and never among them, which goes with everything else of the run.
	told, err := own(work, action)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	notes := filepath.Join(work, "notes.md")
	if err := os.WriteFile(notes, []byte(of.Notes), 0o644); err != nil {
		return err
	}
	filled := pluginhost.FillPublish(action.Declared, of.Version, pluginhost.Published{Artifacts: files, Notes: notes, Remote: of.Remote, Prerelease: of.Prerelease, Files: told})
	command := filled.GetCommand()
	asked := here.Asked{
		What: what, Label: action.Label.String(), Repository: snapshot.Paths[action.Repository], Tools: action.Declared.GetTools(),
		Variables: command.GetEnvironment(), Command: command, Given: action.Environment,
		Root: root, Scratch: work,
	}
	held := r.Tools.Current()
	env, program, err := here.Runner{Grid: r.Grid, Tools: held, Kept: r.Kept}.Ready(ctx, snapshot, asked)
	// A tool the grid let go of since it was asked where it is is asked
	// again, once, as a run starts over (run.Runner.Run): the grid makes
	// again what it let go. Its tags are pushed already, and a publish
	// that fails for it is not finished by making the release again.
	// It is made ready again in scratch of its own.
	if errors.Is(err, execport.ErrNotKept) {
		asked.Scratch = filepath.Join(work, "again")
		env, program, err = here.Runner{Grid: r.Grid, Tools: r.Tools.Renew(held), Kept: r.Kept}.Ready(ctx, snapshot, asked)
	}
	if err != nil {
		return err
	}
	// What it names of where the daemon runs, and the daemon was told
	// it may be given, as it is there. Each is kept out of what is said
	// of the run: a tool that prints its token is not repeated.
	var secrets []string
	for _, name := range action.Declared.GetPublish().GetEnvironment() {
		if !slices.Contains(r.Given, name) {
			continue
		}
		if value, set := os.LookupEnv(name); set {
			env = append(env, name+"="+value)
			secrets = append(secrets, value)
		}
	}
	// What it prints goes to a file, not through the daemon: something
	// it left running holds no pipe the daemon would wait on, and what
	// is said of it is its end, however much it printed.
	said, err := os.Create(filepath.Join(work, "printed"))
	if err != nil {
		return err
	}
	defer said.Close()
	run := exec.CommandContext(ctx, program, command.GetArguments()[1:]...)
	run.Dir, run.Env, run.Stdout, run.Stderr = in, env, said, said
	// It is a group of its own, ended whole: when its time is up or the
	// daemon ends, and once it has ended, whatever it left running.
	run.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	run.Cancel = func() error { return confine.SignalGroup(run.Process.Pid, syscall.SIGKILL) }
	failed := run.Run()
	if run.Process != nil {
		_ = confine.SignalGroup(run.Process.Pid, syscall.SIGKILL)
	}
	if failed == nil {
		return nil
	}
	end, cut, from := make([]byte, printed), "", int64(0)
	if info, err := said.Stat(); err == nil && info.Size() > printed {
		cut, from = "… ", info.Size()-printed
	}
	n, _ := said.ReadAt(end, from)
	if ctx.Err() == context.DeadlineExceeded {
		failed = fmt.Errorf("it took longer than %s and was ended", Within)
	}
	text := strings.ToValidUTF8(string(end[:n]), "")
	// Where the end was cut, its first line is the end of one: what it
	// holds of a value left out could not be told for one, and it is
	// not said.
	if cut != "" {
		if _, rest, found := strings.Cut(text, "\n"); found {
			text = rest
		} else {
			text = ""
		}
	}
	// What its own files hold is never said of it, as a tool that prints
	// its settings would: each is left out as a value it was given of
	// where the daemon runs is, whole and line by line.
	for _, file := range action.Declared.GetFiles() {
		secrets = append(secrets, string(file.GetContent()))
	}
	return fmt.Errorf("%s: %w\n%s%s", what, failed, cut, strings.TrimSpace(without(text, secrets)))
}

// own writes the files an action that publishes is given (Action.files)
// into a directory of their own in work, beside the artifacts', and
// answers it: empty, where it is given none, which its command then
// names nowhere (CheckPublish). A file is named as the contract holds it
// (checkFiles), and is held to the directory all the same; what it holds
// is never said.
func own(work string, action plan.Action) (string, error) {
	dir := filepath.Join(work, "files")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	for i, file := range action.Declared.GetFiles() {
		name := filepath.FromSlash(file.GetPath())
		if !filepath.IsLocal(name) {
			return "", fmt.Errorf("its file of entry %d is no file of its own directory", i+1)
		}
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return "", err
		}
		mode := os.FileMode(0o600)
		if file.GetExecutable() {
			mode = 0o700
		}
		// Each is made anew, so that two names the file system takes for
		// one (Settings.xml and settings.xml) are refused, and neither
		// replaces the other.
		written, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("two of its files are one file where it runs (entry %d is another's place)", i+1)
		}
		if err != nil {
			return "", fmt.Errorf("its file of entry %d could not be made: %w", i+1, err)
		}
		_, err = written.Write(file.GetContent())
		if closed := written.Close(); err == nil {
			err = closed
		}
		if err != nil {
			return "", fmt.Errorf("its file of entry %d could not be written: %w", i+1, err)
		}
	}
	return dir, nil
}
