package git

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/frontseat-dev/frontseat/common/vcs"
)

// ResolveCheckout resolves a local branch, tag or full object ID once.
// Only the selected tag can provide release pins. A branch at the same
// commit has its own history of successful builds.
func (s System) ResolveCheckout(ctx context.Context, dir, repository, ref string) (string, map[string]string, error) {
	if s.Revision(ref) == nil {
		return ref, nil, nil
	}
	if err := s.TagName(ctx, ref); err != nil {
		return "", nil, err
	}
	branch, tag := "refs/heads/"+ref, "refs/tags/"+ref
	if strings.HasPrefix(ref, "refs/heads/") {
		branch, tag = ref, ""
	} else if strings.HasPrefix(ref, "refs/tags/") {
		branch, tag = "", ref
	}
	g := in(ctx, dir)
	if within, err := trimmed(ctx, g, "rev-parse", "--show-prefix"); err != nil {
		return "", nil, err
	} else if within != "" {
		return "", nil, errors.New("checkout source is inside another repository")
	}
	args := []string{"for-each-ref", "--format=%(refname)%00%(objecttype)%00%(objectname)%00%(*objectname)%00%(objectsize)"}
	for _, name := range []string{branch, tag} {
		if name != "" {
			args = append(args, name)
		}
	}
	listed, err := trimmed(ctx, g, args...)
	if err != nil {
		return "", nil, err
	}
	var match []string
	for _, line := range strings.Split(listed, "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 5 || fields[0] != branch && fields[0] != tag {
			continue
		}
		if match != nil {
			return "", nil, errors.New("ambiguous reference: use refs/heads/ or refs/tags/")
		}
		match = fields
	}
	if match == nil {
		return "", nil, errors.New("no such branch or tag")
	}
	if match[1] == "commit" {
		return match[2], nil, nil
	}
	if match[0] != tag || match[1] != "tag" {
		return "", nil, errors.New("reference does not name a commit")
	}
	// Bound the entire object before cat-file buffers it. Allow space for
	// the tag headers in addition to the release record itself.
	size, err := strconv.ParseUint(match[4], 10, 64)
	if err != nil || size > 2*vcs.MaxRecordSize {
		return "", nil, errors.New("annotated tag exceeds checkout size limit")
	}
	raw, err := read(ctx, g, []string{match[2]})
	if err != nil {
		return "", nil, err
	}
	header, message, ok := strings.Cut(raw[match[2]], "\n\n")
	if !ok || !strings.Contains(header, "\ntype commit\n") {
		return "", nil, errors.New("expected a tag of a commit")
	}
	if !strings.HasPrefix(message, "frontseat release record") {
		return match[3], nil, nil
	}
	r, ok := vcs.ReadRecord(message, match[3])
	if !ok {
		return "", nil, errors.New("invalid Frontseat release record")
	}
	pins := map[string]string{repository: r.This.Commit}
	for _, other := range r.Others {
		if other.Repository == repository {
			return "", nil, errors.New("two recorded repositories map to the same checkout")
		}
		pins[other.Repository] = other.Commit
	}
	return match[3], pins, nil
}

// CheckoutCommit materializes an entire pinned repository.
func (s System) CheckoutCommit(ctx context.Context, dir, remote, commit string) error {
	return s.CloneAt(ctx, dir, vcs.Source{Remote: remote}, commit)
}

// CheckoutRemote rejects credentials and addresses relative to the fresh
// workspace. Only caller-authorized absolute paths can name local sources.
func (s System) CheckoutRemote(remote string) error {
	if filepath.IsAbs(remote) {
		return nil
	}
	u, err := url.Parse(remote)
	if err == nil && u.User == nil && !strings.ContainsAny(remote, "?#") {
		if u.Scheme == "file" && u.Host == "" && filepath.IsAbs(u.Path) {
			return nil
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			if _, err := s.Cloned(remote); err == nil {
				return nil
			}
		}
	}
	return errors.New("expected an absolute path or a credential-free checkout URL")
}

// CopyRevision copies a planned commit or, when empty, a clean HEAD.
// Git's sparse selection is preserved.
// Only a registered worktree may point outside its own Git directory.
func (s System) CopyRevision(ctx context.Context, dir, dest, commit string) (string, error) {
	root, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !root.IsDir() {
		return "", errors.New("expected a repository directory")
	}
	dot := filepath.Join(dir, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return "", err
	}
	g := in(ctx, dir)
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return "", errors.New("indirect Git metadata")
		}
		metadata, err := trimmed(ctx, g, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return "", err
		}
		back, err := os.ReadFile(filepath.Join(metadata, "gitdir"))
		if err != nil {
			return "", errors.New("expected a registered Git worktree")
		}
		name := strings.TrimSuffix(string(back), "\n")
		if !filepath.IsAbs(name) {
			name = filepath.Join(metadata, name)
		}
		link, err := os.Lstat(name)
		if err != nil || !os.SameFile(info, link) {
			return "", errors.New("worktree registration mismatch")
		}
	}
	if commit == "" {
		at, err := s.Standing(ctx, dir)
		if err != nil {
			return "", err
		}
		changes, err := s.Uncommitted(ctx, dir)
		if err != nil {
			return "", err
		}
		if len(changes) != 0 {
			return "", errors.New("checkout has uncommitted changes")
		}
		commit = at.Revision
	}
	if err := s.CheckoutCommit(ctx, dest, dir, commit); err != nil {
		return "", err
	}
	sparse, err := trimmed(ctx, g, "config", "--type=bool", "--default=false", "core.sparseCheckout")
	if err != nil {
		return "", err
	}
	if sparse == "true" {
		cone, err := trimmed(ctx, g, "config", "--type=bool", "--default=false", "core.sparseCheckoutCone")
		if err != nil {
			return "", err
		}
		mode := "--no-cone"
		if cone == "true" {
			mode = "--cone"
		}
		rules, err := g.Run(ctx, "sparse-checkout", "list")
		if err != nil {
			return "", err
		}
		if _, err := in(ctx, dest).Given(ctx, []byte(rules), "sparse-checkout", "set", mode, "--stdin"); err != nil {
			return "", err
		}
	}
	return commit, nil
}
