// Package git is git, as a workspace asks a version control system: it
// clones and widens a repository, says where it stands, reads its
// history and tags it. Git is run, and a remote is read, as frontseat's
// one package for git does it (common/git), and so runs none of the
// programs that package turns off. Only a clone and its widening reach a
// remote, and each only the address the repository was asked for from,
// given none of the git variables of the environment but the settings
// the sandbox was told, which say how a credential is presented; what
// asks where a repository stands, its history and its tags, and what
// tags it, reaches none and fetches nothing it lacks. A repository
// within the repository, which is not served, is asked nothing: it is
// said to be uncommitted.
package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	rungit "github.com/frontseat-dev/frontseat/common/git"
	"github.com/frontseat-dev/frontseat/common/vcs"
)

// System is git, as the program of that name on the path.
type System struct{}

var _ vcs.System = System{}
var _ vcs.History = System{}

// NameOf returns the last element of a remote's path, as git names the
// directory it clones one into.
func (System) NameOf(remote string) string { return rungit.Name(remote) }

// Revision holds a name to a commit's full hash. Git is asked for a
// commit by what it is named here, and reads anything else as a branch,
// a path or an option of its own.
func (System) Revision(name string) error {
	if len(name) != 40 && len(name) != 64 {
		return errors.New("is not a commit's full hash")
	}
	for _, c := range name {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return errors.New("is not a commit's full hash")
		}
	}
	return nil
}

// Clone clones a repository without its files' content, which git
// fetches as each is checked out, and returns the commit it stands at.
// Git runs where the clone is made, so that a remote written as a path
// is found from there.
func (s System) Clone(ctx context.Context, directory string, from vcs.Source) (string, error) {
	return s.clone(ctx, directory, from, "")
}

// CloneAt makes a detached checkout in a new directory. Only the recorded
// commit is materialized, even if the default branch has advanced.
func (s System) CloneAt(ctx context.Context, directory string, from vcs.Source, commit string) (err error) {
	if err = s.CheckoutRemote(from.Remote); err != nil {
		return err
	}
	if err = s.Revision(commit); err != nil {
		return err
	}
	if from.Ref != "" {
		return errors.New("a pinned checkout cannot also select a branch or tag")
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return err
	}
	if err = os.Mkdir(directory, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(directory))
		}
	}()
	_, err = s.clone(ctx, directory, from, commit)
	return err
}

func (s System) clone(ctx context.Context, directory string, from vcs.Source, commit string) (string, error) {
	args := []string{"clone", "--quiet", "--filter=blob:none"}
	if commit != "" {
		args = append(args, "--no-checkout", "--no-local")
	} else if from.Ref != "" {
		args = append(args, "--branch", from.Ref)
	}
	if len(from.Roots) > 0 {
		args = append(args, "--sparse")
	}
	if _, err := fetching(ctx, filepath.Dir(directory), from.Remote).Run(ctx, append(args, "--", from.Remote, directory)...); err != nil {
		return "", err
	}
	cloned := fetching(ctx, directory, from.Remote)
	if len(from.Roots) > 0 {
		if _, err := cloned.Run(ctx, append([]string{"sparse-checkout", "set", "--cone", "--"}, from.Roots...)...); err != nil {
			return "", err
		}
	}
	if commit != "" {
		held, err := s.Holds(ctx, directory, commit)
		if err != nil {
			return "", err
		}
		if !held {
			if err := s.Fetch(ctx, directory, from.Remote, commit); err != nil {
				return "", err
			}
		}
		if _, err := cloned.Run(ctx, "checkout", "--quiet", "--detach", commit, "--"); err != nil {
			return "", err
		}
	}
	head, err := trimmed(ctx, cloned, "rev-parse", "HEAD")
	if err == nil && commit != "" && head != commit {
		return "", errors.New("checkout did not resolve to the recorded commit")
	}
	return head, err
}

// PushTag implements vcs.History: the tag's own name, to the same name
// there, and nothing else of the repository; never forced, so that a
// tag the remote has at another commit stays, and git says it does. A
// tag of a commit no branch of the remote has is refused: it would
// publish what was made in the workspace and pushed nowhere.
func (s System) PushTag(ctx context.Context, directory, remote, name string) error {
	if err := s.TagName(ctx, name); err != nil {
		return fmt.Errorf("git push: %q %w", name, err)
	}
	ref := "refs/tags/" + name
	if _, err := in(ctx, directory).Run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return fmt.Errorf("git push: the repository has no tag %s", name)
	}
	// What a tag is pushed with is what the remote has of the commit
	// already: a commit made in the workspace that no branch there has
	// would leave it under the tag's name, and is pushed first. Asked of
	// rev-list, the commit if no branch of the remote reaches it, and
	// not of for-each-ref --contains: from git 2.56 that passes over a
	// branch it cannot read, says so on its error stream alone and ends
	// well, so a commit on that branch would be said to be on none.
	// rev-list ends in failure there, in every git.
	off, err := trimmed(ctx, in(ctx, directory), "rev-list", "--max-count=1", ref+"^{commit}", "--not", "--remotes=origin")
	if err != nil {
		return fmt.Errorf("git push: %s: which branch of the remote has its commit is not known: %w", name, err)
	}
	if off != "" {
		return fmt.Errorf("git push: the commit %s names is on no branch of the remote, as the repository last saw it: push the commit, then the tag", name)
	}
	// To origin, which is pinned to the remote given, and never to the
	// address itself: git reads an address first as the name of a remote
	// the repository's own settings describe.
	if _, err := fetching(ctx, directory, remote).Run(ctx, "push", "--atomic", "--no-follow-tags", "--no-signed", "--no-recurse-submodules", "--no-verify", "origin", ref+":"+ref); err != nil {
		return fmt.Errorf("git push: %s: %w", name, err)
	}
	return nil
}

// Origin implements vcs.History: the address the repository's own file
// gives its origin, and nothing git would put in its place, held as an
// address a caller names is: one with a password is refused and never
// repeated, one over ssh is pushed to over https at the same host and
// path, and whoever is named before the host is left out. A directory
// of this machine is taken as it is written, as a repository brought
// from one is. And a push there is one git may make: what the
// repository's own settings say of reaching an address is refused here,
// before anything is built or tagged, as it would be at the push.
func (System) Origin(ctx context.Context, directory string) (string, error) {
	written, err := trimmed(ctx, in(ctx, directory), "config", "--local", "--get-all", "remote.origin.url")
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1, err == nil && written == "":
		return "", errors.New("git: the repository says no origin it was brought from")
	case err != nil:
		return "", err
	case strings.Contains(written, "\n"):
		return "", errors.New("git: the repository's origin is written with several addresses: give it one")
	}
	origin := written
	switch address, err := rungit.Over(written); {
	case errors.Is(err, rungit.ErrLocal):
	case err != nil:
		// Said without the address, which may hold a password or a token.
		return "", fmt.Errorf("git: the repository's origin is %w", err)
	default:
		origin = address.Cloned
	}
	if _, err := fetching(ctx, directory, origin).Run(ctx, "rev-parse", "--git-dir"); err != nil {
		return "", fmt.Errorf("%w; a checkout a job makes keeps no credential of its own where it is made so (persist-credentials: false)", err)
	}
	return origin, nil
}

// Widen adds directories to a sparse checkout, or ends its being one,
// fetching what they hold from the remote it was cloned from.
func (System) Widen(ctx context.Context, directory, remote string, roots []string) error {
	args := []string{"sparse-checkout", "disable"}
	if len(roots) > 0 {
		args = append([]string{"sparse-checkout", "add", "--"}, roots...)
	}
	_, err := fetching(ctx, directory, remote).Run(ctx, args...)
	return err
}

// Standing says the branch a repository is on, the commit it stands at,
// and the default branch of the remote it was cloned from, which git
// records as origin's HEAD.
func (System) Standing(ctx context.Context, directory string) (vcs.Standing, error) {
	g := in(ctx, directory)
	// A checkout another made may hold part of its history, as a job's
	// does unless it asks for all of it: where it stands could be read,
	// and nothing of what led there, so a release would be planned as
	// if nothing were released before. It is refused, and says how the
	// whole is brought.
	if shallow, err := trimmed(ctx, g, "rev-parse", "--is-shallow-repository"); err != nil {
		return vcs.Standing{}, err
	} else if shallow != "false" {
		return vcs.Standing{}, errors.New("git: the repository holds part of its history, and its tags and commits cannot be read whole: bring all of it (a checkout of depth 0)")
	}
	// The directory is the repository's own, and not one within it: git
	// finds a repository above where it is run, and what is tagged and
	// read would be that one's.
	if within, err := trimmed(ctx, g, "rev-parse", "--show-prefix"); err != nil {
		return vcs.Standing{}, err
	} else if within != "" {
		return vcs.Standing{}, errors.New("git: the directory is within a repository, and is not one itself: its history is the repository's above it")
	}
	revision, err := trimmed(ctx, g, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return vcs.Standing{}, err
	}
	branch, err := trimmed(ctx, g, "branch", "--show-current")
	if err != nil {
		return vcs.Standing{}, err
	}
	origin, err := trimmed(ctx, g, "for-each-ref", "--format=%(symref)", "refs/remotes/origin/HEAD")
	if err != nil {
		return vcs.Standing{}, err
	}
	written, err := trimmed(ctx, g, "show", "--no-patch", "--format=%ct", revision)
	if err != nil {
		return vcs.Standing{}, err
	}
	committed, err := strconv.ParseInt(written, 10, 64)
	if err != nil {
		return vcs.Standing{}, fmt.Errorf("git: %s was committed at %q, which is no time", revision, written)
	}
	return vcs.Standing{Branch: branch, Revision: revision, DefaultBranch: strings.TrimPrefix(origin, "refs/remotes/origin/"), Time: committed}, nil
}

// Tags returns the repository's tags, each with the commit it names: a
// tag with a message names the commit it was made of, and says its
// message, read from the tag as it is written.
func (System) Tags(ctx context.Context, directory string) ([]vcs.Tag, error) {
	g := in(ctx, directory)
	listed, err := trimmed(ctx, g, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(*objectname)%00%(objecttype)", "refs/tags")
	if err != nil || listed == "" {
		return nil, err
	}
	merged, err := trimmed(ctx, g, "for-each-ref", "--merged", "HEAD", "--format=%(refname)", "refs/tags")
	if err != nil {
		return nil, err
	}
	reachable := map[string]bool{}
	for _, ref := range strings.Split(merged, "\n") {
		reachable[ref] = true
	}
	var tags []vcs.Tag
	var annotated []string
	for _, line := range strings.Split(listed, "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 4 {
			return nil, fmt.Errorf("git for-each-ref: a tag was listed as %q", line)
		}
		revision := fields[1]
		if fields[2] != "" {
			revision = fields[2]
		}
		if fields[3] == "tag" {
			annotated = append(annotated, fields[1])
		}
		tags = append(tags, vcs.Tag{Name: strings.TrimPrefix(fields[0], "refs/tags/"), Revision: revision, Reachable: reachable[fields[0]], Object: fields[1]})
	}
	if len(annotated) == 0 {
		return tags, nil
	}
	objects, err := read(ctx, g, annotated)
	if err != nil {
		return nil, err
	}
	for i, tag := range tags {
		if raw, written := objects[tag.Object]; written {
			_, message, _ := strings.Cut(raw, "\n\n")
			tags[i].Message = message
		}
	}
	return tags, nil
}

// read reads objects of a repository as they are written, by their names,
// in one asking: what each holds, by its name.
func read(ctx context.Context, g rungit.Git, objects []string) (map[string]string, error) {
	out, err := g.Given(ctx, []byte(strings.Join(objects, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	held := make(map[string]string, len(objects))
	for rest := out; rest != ""; {
		header, after, found := strings.Cut(rest, "\n")
		fields := strings.Fields(header)
		if !found || len(fields) != 3 {
			return nil, fmt.Errorf("git cat-file: an object was read as %q", header)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 || size+1 > len(after) || after[size] != '\n' {
			return nil, fmt.Errorf("git cat-file: the object %s was read whole as no object", fields[0])
		}
		held[fields[0]] = after[:size]
		rest = after[size+1:]
	}
	return held, nil
}

// Changes returns the commits of the history that changed a file in one
// of the directories. Each directory is given to git as a name, after
// what ends its options and with its patterns turned off.
func (s System) Changes(ctx context.Context, directory, since string, directories []string) ([]vcs.Change, error) {
	if len(directories) == 0 {
		return nil, errors.New("git log: no directory is named")
	}
	for _, each := range directories {
		if each == "" || path.IsAbs(each) || path.Clean(each) != each || each == ".." || strings.HasPrefix(each, "../") {
			return nil, fmt.Errorf("git log: %q is no directory of the repository, written plainly", each)
		}
	}
	history := "HEAD"
	if since != "" {
		if err := s.Revision(since); err != nil {
			return nil, fmt.Errorf("git log: %q %w", since, err)
		}
		history = since + "..HEAD"
	}
	args := append([]string{"--literal-pathspecs", "log", "-z", "--reverse", "--format=%H%n%ct%n%B", history, "--"}, directories...)
	logged, err := in(ctx, directory).Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var changes []vcs.Change
	for _, record := range strings.Split(logged, "\x00") {
		if record == "" {
			continue
		}
		fields := strings.SplitN(record, "\n", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("git log: a commit was logged as %q", record)
		}
		at, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("git log: a commit's time was logged as %q", fields[1])
		}
		changes = append(changes, vcs.Change{Revision: fields[0], Message: strings.TrimRight(fields[2], "\n"), Time: at})
	}
	return changes, nil
}

// TagName asks git whether it takes a name for a tag, by the rule it
// holds every reference to (git check-ref-format). The name is given as
// the reference it would be, so that it is never read as an option. Git
// is asked in a directory made for the question, where nothing is: the
// one the build daemon runs in may be in a repository, whose settings are not
// this question's. A git that fails otherwise than by refusing the name
// says so itself.
func (System) TagName(ctx context.Context, name string) error {
	if name == "" || strings.ContainsRune(name, 0) {
		return errors.New("is no name git takes for a tag")
	}
	nowhere, err := os.MkdirTemp("", "frontseat-tag-name-")
	if err != nil {
		return err
	}
	// Its own to delete: a directory made here, for this one question.
	defer os.RemoveAll(nowhere)
	_, err = in(ctx, nowhere).Run(ctx, "check-ref-format", "refs/tags/"+name)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		// check-ref-format says a name is none by its status of 1.
		return errors.New("is no name git takes for a tag")
	}
	return fmt.Errorf("could not be held to git's rule for a tag: %w", err)
}

// status asks git status of everything, each entry as "XY path": files
// it does not keep, a submodule that stands at another commit whatever
// the repository says of looking at them, and a file's mode, which a
// repository can tell git to overlook. What a submodule's own files are
// is not asked: git would ask it as a repository of its own, which runs
// what its configuration names.
func status(ctx context.Context, g rungit.Git, more ...string) ([][2]string, error) {
	args := append([]string{"-c", "core.fileMode=true", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=dirty"}, more...)
	listed, err := g.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var entries [][2]string
	for _, entry := range strings.Split(listed, "\x00") {
		if entry == "" {
			continue
		}
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, fmt.Errorf("git status: a file was listed as %q", entry)
		}
		entries = append(entries, [2]string{entry[:2], entry[3:]})
	}
	return entries, nil
}

// Uncommitted asks git status for what is not as HEAD has it, and the
// index for what git was told not to look at: a file marked as assumed
// unchanged, and one marked to be skipped that is there all the same,
// which a sparse checkout does not leave. Git says nothing of either,
// so neither can be said to be as its commit has it. Nor can anything
// where a submodule would be: one that is there, a repository of its
// own, which is not asked, or files written where one is not.
func (System) Uncommitted(ctx context.Context, directory string) ([]string, error) {
	g := in(ctx, directory)
	entries, err := status(ctx, g)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry[1]] = true
	}
	// Each entry is "T MODE OBJECT STAGE\tpath".
	indexed, err := g.Run(ctx, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	for _, entry := range strings.Split(indexed, "\x00") {
		described, file, found := strings.Cut(entry, "\t")
		fields := strings.Fields(described)
		if !found || len(fields) != 4 || len(fields[0]) != 1 {
			if entry == "" {
				continue
			}
			return nil, fmt.Errorf("git ls-files: a file was listed as %q", entry)
		}
		tag, mode := fields[0][0], fields[1]
		at := filepath.Join(directory, filepath.FromSlash(file))
		assumed := tag >= 'a' && tag <= 'z'
		skipped := tag == 'S' || tag == 's'
		if skipped {
			if _, err := os.Lstat(at); err != nil {
				skipped = false
			}
		}
		within := false
		if mode == "160000" {
			within, err = something(at)
			if err != nil {
				return nil, err
			}
		}
		if assumed || skipped || within {
			seen[file] = true
		}
	}
	paths := make([]string, 0, len(seen))
	for file := range seen {
		paths = append(paths, file)
	}
	sort.Strings(paths)
	return paths, nil
}

// something says whether there is anything where a submodule would be:
// a submodule that is there, or files written where one is not, which
// git keeps nowhere and says nothing of. An empty directory, or none, as
// a clone leaves one, is nothing.
func something(at string) (bool, error) {
	info, err := os.Lstat(at)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return true, nil
	}
	dir, err := os.Open(at)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	if _, err := dir.Readdirnames(1); err == io.EOF {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// Ignored asks git status for what it ignores that is there.
func (System) Ignored(ctx context.Context, directory string) ([]string, error) {
	entries, err := status(ctx, in(ctx, directory), "--ignored=matching")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if entry[0] == "!!" {
			paths = append(paths, entry[1])
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// Tagger is who the tags frontseat writes are by: a fixed name, and no
// address. It names no person, so a tag is the same bytes whoever
// writes it.
const Tagger = "frontseat"

// tagObject is the tag Tag writes, as git writes a tag object: of a
// commit, by Tagger at the time the commit was committed, in no time
// zone of anyone's.
func (s System) tagObject(ctx context.Context, g rungit.Git, name, revision, message string) ([]byte, error) {
	if err := s.TagName(ctx, name); err != nil {
		return nil, fmt.Errorf("git tag: %q %w", name, err)
	}
	if err := s.Revision(revision); err != nil {
		return nil, fmt.Errorf("git tag: %q %w", revision, err)
	}
	if strings.ContainsRune(message, 0) {
		return nil, errors.New("git tag: a message holds a NUL, which no tag holds")
	}
	if _, err := g.Run(ctx, "cat-file", "-e", revision+"^{commit}"); err != nil {
		return nil, fmt.Errorf("git tag: the repository has no commit %s", revision)
	}
	committed, err := trimmed(ctx, g, "show", "--no-patch", "--format=%ct", revision)
	if err != nil {
		return nil, err
	}
	if _, err := strconv.ParseInt(committed, 10, 64); err != nil {
		return nil, fmt.Errorf("git: %s was committed at %q, which is no time", revision, committed)
	}
	return []byte("object " + revision + "\ntype commit\ntag " + name + "\ntagger " + Tagger + " <> " + committed + " +0000\n\n" + message), nil
}

// TagObject implements vcs.History: the name git gives the tag Tag
// would write, written nowhere.
func (s System) TagObject(ctx context.Context, directory, name, revision, message string) (string, error) {
	g := in(ctx, directory)
	object, err := s.tagObject(ctx, g, name, revision, message)
	if err != nil {
		return "", err
	}
	return fed(ctx, g, object, "hash-object", "-t", "tag", "--stdin")
}

// Tag writes a tag with a message as the reference it is, only where
// there is none: so that a name is never read as an option, and two that
// tag at once do not write over each other. The tag is checked as git
// checks a tag it is given (mktag) before it is kept. One of the name
// that is there already is left where it is this tag, the same object;
// any other is refused, one with no message among them: a tag is never
// written over, nor given a message it was not made with.
func (s System) Tag(ctx context.Context, directory, name, revision, message string) error {
	g := in(ctx, directory)
	object, err := s.tagObject(ctx, g, name, revision, message)
	if err != nil {
		return err
	}
	wanted, err := fed(ctx, g, object, "hash-object", "-t", "tag", "--stdin")
	if err != nil {
		return err
	}
	ref := "refs/tags/" + name
	there := func() error {
		at, err := trimmed(ctx, g, "rev-parse", "--verify", "--quiet", ref)
		if err != nil {
			return nil
		}
		if at == wanted {
			return errTagThere
		}
		commit, err := trimmed(ctx, g, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err == nil && commit != revision {
			return fmt.Errorf("git tag: %s names %s already, another commit", name, commit)
		}
		return fmt.Errorf("git tag: %s is there already, and is not the tag a release writes of %s: it is left as it is", name, revision)
	}
	switch err := there(); {
	case errors.Is(err, errTagThere):
		return nil
	case err != nil:
		return err
	}
	made, err := fed(ctx, g, object, "mktag")
	if err != nil {
		return err
	}
	if made != wanted {
		return fmt.Errorf("git mktag: the tag was written as %s, and not as it was hashed", made)
	}
	_, written := g.Run(ctx, "update-ref", ref, made, strings.Repeat("0", len(revision)))
	if written == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Another wrote it meanwhile: it is left where it is this tag.
	switch err := there(); {
	case errors.Is(err, errTagThere):
		return nil
	case err != nil:
		return err
	}
	return written
}

// errTagThere is a tag that is there already as it would be written.
var errTagThere = errors.New("the tag is there already")

// Files implements vcs.History: what git lists of a commit's tree,
// every file beneath every directory, each by its mode and its object.
func (s System) Files(ctx context.Context, directory, revision string) ([]vcs.File, error) {
	if err := s.Revision(revision); err != nil {
		return nil, fmt.Errorf("git ls-tree: %q %w", revision, err)
	}
	listed, err := in(ctx, directory).Run(ctx, "ls-tree", "-r", "-z", "--full-tree", revision+"^{commit}")
	if err != nil {
		return nil, err
	}
	var files []vcs.File
	for _, entry := range strings.Split(listed, "\x00") {
		if entry == "" {
			continue
		}
		described, file, found := strings.Cut(entry, "\t")
		fields := strings.Fields(described)
		if !found || len(fields) != 3 || file == "" {
			return nil, fmt.Errorf("git ls-tree: a file was listed as %q", entry)
		}
		files = append(files, vcs.File{Path: file, Mode: fields[0], Object: fields[2]})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// Extract implements vcs.History: each file of the commit's tree,
// written from the object git holds of it, byte for byte; a link as a
// link; a repository within the repository, which is not served, as an
// empty directory, as a clone leaves one. Nothing of the repository's
// own settings or attributes is asked: git is asked only for what it
// holds. What a partial clone lacks of the commit is fetched first, in
// one asking, from remote.
func (s System) Extract(ctx context.Context, directory, remote, revision, into string) error {
	files, err := s.Files(ctx, directory, revision)
	if err != nil {
		return err
	}
	if remote != "" {
		if err := s.fill(ctx, directory, remote, revision); err != nil {
			return err
		}
	}
	var wanted []string
	for _, file := range files {
		if file.Mode != "160000" {
			wanted = append(wanted, file.Object)
		}
	}
	held := map[string]string{}
	if len(wanted) > 0 {
		if held, err = read(ctx, in(ctx, directory), wanted); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(into)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, file := range files {
		at := filepath.FromSlash(file.Path)
		if err := root.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		content, there := held[file.Object]
		switch {
		case file.Mode == "160000":
			err = root.Mkdir(at, 0o755)
		case !there:
			err = fmt.Errorf("git cat-file: the repository holds no %s, the file %s at %s", file.Object, file.Path, revision)
		case file.Mode == "120000":
			err = root.Symlink(content, at)
		case file.Mode == "100755":
			err = root.WriteFile(at, []byte(content), 0o755)
		default:
			err = root.WriteFile(at, []byte(content), 0o644)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// fill fetches, in one asking, the objects of a commit's tree that a
// partial clone lacks, from remote alone, as git fetches one it lacks
// when it is read.
func (System) fill(ctx context.Context, directory, remote, revision string) error {
	listed, err := in(ctx, directory).Run(ctx, "rev-list", "--objects", "--no-walk", "--missing=print", revision)
	if err != nil {
		return err
	}
	var missing []string
	for _, line := range strings.Split(listed, "\n") {
		if object, lacking := strings.CutPrefix(line, "?"); lacking {
			missing = append(missing, object)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	_, err = fetching(ctx, directory, remote).Given(ctx, []byte(strings.Join(missing, "\n")+"\n"), "-c", "fetch.negotiationAlgorithm=noop", "fetch", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", "--filter=blob:none", "--stdin", "origin")
	return err
}

// Holds implements vcs.History.
func (s System) Holds(ctx context.Context, directory, revision string) (bool, error) {
	if err := s.Revision(revision); err != nil {
		return false, fmt.Errorf("git cat-file: %q %w", revision, err)
	}
	_, err := in(ctx, directory).Run(ctx, "cat-file", "-e", revision+"^{commit}")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == 128:
		return false, nil
	}
	return false, err
}

// Fetch implements vcs.History: the commit alone, by its name, from
// origin, which is pinned to the remote given, with no tag and nothing
// recorded of where it was fetched from. A remote that says it has no
// such commit says so in git's own words (LC_ALL=C), which are read.
func (s System) Fetch(ctx context.Context, directory, remote, revision string) error {
	if err := s.Revision(revision); err != nil {
		return fmt.Errorf("git fetch: %q %w", revision, err)
	}
	_, err := fetching(ctx, directory, remote).Run(ctx, "fetch", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", "origin", revision)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, said := range []string{"not our ref", "couldn't find remote ref", "no such remote ref", "unadvertised object"} {
		if strings.Contains(err.Error(), said) {
			return fmt.Errorf("git fetch: %s: %w", revision, vcs.ErrNoRevision)
		}
	}
	return err
}

// in is git as it is run in a directory to ask what is there:
// it reaches no remote and fetches nothing a partial clone lacks.
func in(ctx context.Context, directory string) rungit.Git {
	return rungit.In(ctx, directory, rungit.Options{Offline: true})
}

// fetching is git as it is run in a directory to fetch from a
// remote: that remote alone, with what its sandbox was told, which says
// how a credential is presented.
func fetching(ctx context.Context, directory, remote string) rungit.Git {
	return rungit.In(ctx, directory, rungit.Options{Told: true, Remote: remote})
}

// fed runs git given what it reads, and returns what it printed, its
// surrounding space trimmed.
func fed(ctx context.Context, g rungit.Git, input []byte, args ...string) (string, error) {
	out, err := g.Given(ctx, input, args...)
	return strings.TrimSpace(out), err
}

// trimmed runs git and returns what it printed, its surrounding space
// trimmed.
func trimmed(ctx context.Context, g rungit.Git, args ...string) (string, error) {
	out, err := g.Run(ctx, args...)
	return strings.TrimSpace(out), err
}

// Tracked asks the index which files beneath a directory it tracks, and
// what it says of each: skip-worktree, and a conflict a merge left (a
// stage of its own for each side). Git reads the path as written, never
// as a pattern.
func (System) Tracked(ctx context.Context, directory, beneath string) ([]vcs.Tracked, error) {
	args := []string{"ls-files", "-v", "--stage", "-z", "--"}
	if beneath != "" {
		args = append(args, ":(top,literal)"+beneath)
	}
	// Each entry is "T MODE OBJECT STAGE\tpath".
	indexed, err := in(ctx, directory).Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	byPath := map[string]vcs.Tracked{}
	for _, entry := range strings.Split(indexed, "\x00") {
		if entry == "" {
			continue
		}
		described, file, found := strings.Cut(entry, "\t")
		fields := strings.Fields(described)
		if !found || len(fields) != 4 || len(fields[0]) != 1 {
			return nil, fmt.Errorf("git ls-files: a file was listed as %q", entry)
		}
		tag, stage := fields[0][0], fields[3]
		at := byPath[file]
		at.Path = file
		at.Skipped = at.Skipped || tag == 'S' || tag == 's'
		at.Unmerged = at.Unmerged || stage != "0"
		byPath[file] = at
	}
	out := make([]vcs.Tracked, 0, len(byPath))
	for _, each := range byPath {
		out = append(out, each)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// LeftOut asks git which of paths a sparse checkout's rules leave out,
// as it reads its own rules (sparse-checkout check-rules); none where the
// checkout is not sparse.
func (System) LeftOut(ctx context.Context, directory string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	g := in(ctx, directory)
	sparse, err := g.Run(ctx, "config", "--type=bool", "--default=false", "core.sparseCheckout")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sparse) != "true" {
		return nil, nil
	}
	kept, err := g.Given(ctx, []byte(strings.Join(paths, "\x00")+"\x00"), "sparse-checkout", "check-rules", "-z")
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, file := range strings.Split(kept, "\x00") {
		in[file] = true
	}
	var out []string
	for _, file := range paths {
		if !in[file] {
			out = append(out, file)
		}
	}
	return out, nil
}

// IgnoredOf asks git which of paths its ignore rules leave out and its
// index does not track, as it reads its own rules (check-ignore, which
// says nothing of a file the index tracks). git says it found none by its
// status of 1.
func (System) IgnoredOf(ctx context.Context, directory string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	said, err := in(ctx, directory).Given(ctx, []byte(strings.Join(paths, "\x00")+"\x00"), "check-ignore", "-z", "--stdin")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ignored := map[string]bool{}
	for _, file := range strings.Split(said, "\x00") {
		ignored[file] = true
	}
	var out []string
	for _, file := range paths {
		if ignored[file] {
			out = append(out, file)
		}
	}
	return out, nil
}

// SparseFile asks git where a repository's sparse checkout rules are
// kept, which a worktree keeps apart from the repository it is of.
func (System) SparseFile(ctx context.Context, directory string) (string, error) {
	return gitPath(ctx, directory, "info/sparse-checkout")
}

// gitPath asks git where a file of a repository's own is kept.
func gitPath(ctx context.Context, directory, file string) (string, error) {
	at, err := in(ctx, directory).Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", file)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(at), nil
}

// IndexFile asks git where a repository's index is kept, which a
// worktree keeps apart from the repository it is of.
func (System) IndexFile(ctx context.Context, directory string) (string, error) {
	return gitPath(ctx, directory, "index")
}
