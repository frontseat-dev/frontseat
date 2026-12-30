package manifest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/common/record"
)

// CheckoutSystem supplies the repository operations for an isolated checkout.
type CheckoutSystem interface {
	Revision(string) error
	CheckoutRemote(string) error
	ResolveCheckout(context.Context, string, string, string) (string, map[string]string, error)
	CheckoutCommit(context.Context, string, string, string) error
}

// Checkout returns a new workspace under parent. The selected repository
// supplies only the reference. Remotes must come from authorized catalog
// locations, never from a release tag or historical checkout. Legacy
// release records describe a whole workspace without entity data. Leave
// Known empty so the catalog can be evaluated from those exact commits.
func (q Selection) Checkout(ctx context.Context, system CheckoutSystem, parent, source, ref string, history []Resolution, remotes map[string]string) (string, error) {
	return q.CheckoutFrom(ctx, system, parent, source, ref, func(Selection) ([]Resolution, error) { return history, nil }, remotes)
}

// CheckoutFrom consults the history only for references without release pins.
// The loader receives the exact commit and never needs to resolve the ref again.
func (q Selection) CheckoutFrom(ctx context.Context, system CheckoutSystem, parent, source, ref string, load func(Selection) ([]Resolution, error), remotes map[string]string) (string, error) {
	if err := q.Entity.Validate(); err != nil {
		return "", err
	}
	commit, pins, err := system.ResolveCheckout(ctx, source, q.Repository, ref)
	if err != nil {
		return "", err
	}
	if q.Commit != "" && q.Commit != commit {
		return "", errors.New("reference changed after selection")
	}
	q.Commit = commit
	if pins == nil {
		history, err := load(q)
		if err != nil {
			return "", err
		}
		m, err := q.Resolve(history, "", remotes, system.Revision)
		if err != nil {
			return "", err
		}
		return m.restore(ctx, system, parent)
	}
	return q.CheckoutRelease(ctx, system, parent, pins, remotes)
}

// CheckoutRelease restores every pinned repository using only catalog addresses.
func (q Selection) CheckoutRelease(ctx context.Context, system CheckoutSystem, parent string, pins, remotes map[string]string) (string, error) {
	if q.Commit == "" || pins[q.Repository] != q.Commit {
		return "", errors.New("release does not match selection")
	}
	var m Manifest
	for name, sha := range pins {
		m.Repositories = append(m.Repositories, record.Repository{Name: name, Commit: sha, Remote: remotes[name]})
	}
	slices.SortFunc(m.Repositories, func(a, b record.Repository) int { return strings.Compare(a.Name, b.Name) })
	return m.restore(ctx, system, parent)
}

// CheckoutBuild requests an immutable build identity without resolving a moving ref.
func (q Selection) CheckoutBuild(ctx context.Context, system CheckoutSystem, parent, build string, history []Resolution, remotes map[string]string) (string, error) {
	if build == "" {
		return "", errors.New("missing build identity")
	}
	m, err := q.Resolve(history, build, remotes, system.Revision)
	if err != nil {
		return "", err
	}
	return m.restore(ctx, system, parent)
}

// CheckoutStandalone is only for a repository known to have no companions.
func CheckoutStandalone(ctx context.Context, system CheckoutSystem, parent, source, ref, repository string, remotes map[string]string) (string, error) {
	commit, pins, err := system.ResolveCheckout(ctx, source, repository, ref)
	if err != nil {
		return "", err
	}
	if len(pins) > 1 {
		return "", errors.New("release requires a multi-repository checkout")
	}
	m := Manifest{Repositories: []record.Repository{{Name: repository, Remote: remotes[repository], Commit: commit}}}
	return m.restore(ctx, system, parent)
}

// restore writes the ready manifest only after all repositories are present.
// The temporary workspace is private and only this call's directory is removed on failure.
func (m Manifest) restore(ctx context.Context, system CheckoutSystem, parent string) (dir string, err error) {
	if err = m.Within(system.Revision); err != nil {
		return "", err
	}
	if len(m.Repositories) == 0 || m.State != "" {
		return "", errors.New("incomplete checkout plan")
	}
	for _, repo := range m.Repositories {
		if err := system.CheckoutRemote(repo.Remote); err != nil {
			return "", fmt.Errorf("repository %s: %w", repo.Name, err)
		}
		if strings.EqualFold(repo.Name, ".git") || len(repo.Roots) > 0 || repo.Ref != "" {
			return "", fmt.Errorf("repository %s requires an authorized whole checkout", repo.Name)
		}
	}
	root, err := os.MkdirTemp(parent, "checkout-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(root))
		}
	}()
	m.State = Filling
	if err = Write(root, m); err != nil {
		return "", err
	}
	for _, repo := range m.Repositories {
		if err = system.CheckoutCommit(ctx, filepath.Join(root, repo.Name), repo.Remote, repo.Commit); err != nil {
			return "", fmt.Errorf("checkout %s at %s: %w", repo.Name, repo.Commit, err)
		}
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	m.State = ""
	if err = Write(root, m); err != nil {
		return "", err
	}
	return root, nil
}
