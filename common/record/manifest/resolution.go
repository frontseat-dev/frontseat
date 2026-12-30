package manifest

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Selection names a full build of an entity at one resolved revision.
// The caller scopes the history to one catalog before selecting.
type Selection struct {
	Entity                      entity.Ref
	Repository, Commit, Profile string
}

// Dependency is an entity as the selected build saw it.
type Dependency struct {
	Entity
	Commit   string
	Requires []entity.Ref
}

// Resolution is the verified graph of a successful full build. A producer
// must exclude partial, failed and unverified builds from this history.
type Resolution struct {
	Selection
	Build string
	Graph []Dependency
}

// Resolve selects a single graph from publication order, oldest first.
// An explicit build never falls back. Only today's authorized repository
// map can supply addresses. Historical paths are used for entity location,
// and whole repositories include inputs outside the component roots.
func (q Selection) Resolve(history []Resolution, build string, remotes map[string]string, revision func(string) error) (Manifest, error) {
	seen := make(map[string]int)
	var selected *Resolution
	for i := range history {
		r := &history[i]
		if r.Entity != q.Entity || r.Repository != q.Repository || r.Profile != q.Profile || r.Build == "" {
			continue
		}
		if prior, ok := seen[r.Build]; ok {
			if !reflect.DeepEqual(history[prior], *r) {
				return Manifest{}, errors.New("conflicting records for a build")
			}
			continue
		}
		seen[r.Build] = i
		if (build == "" || r.Build == build) && (q.Commit == r.Commit || build != "" && q.Commit == "") {
			selected = r
		}
	}
	if selected != nil {
		return selected.plan(remotes, revision)
	}
	return Manifest{}, errors.New("no verified build for this entity, commit and configuration")
}

func (r Resolution) plan(remotes map[string]string, revision func(string) error) (Manifest, error) {
	nodes := make(map[entity.Ref]Dependency, len(r.Graph))
	for _, d := range r.Graph {
		if _, ok := nodes[d.Ref]; ok {
			return Manifest{}, errors.New("duplicate entity in historical catalog")
		}
		nodes[d.Ref] = d
	}
	root, ok := nodes[r.Selection.Entity]
	if !ok || root.Repository != r.Repository || root.Commit != r.Commit {
		return Manifest{}, errors.New("build does not match the requested repository and commit")
	}
	var m Manifest
	seen := map[entity.Ref]bool{}
	pins := map[string]string{}
	queue := []entity.Ref{root.Ref}
	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if err := ref.Validate(); err != nil {
			return Manifest{}, err
		}
		d, found := nodes[ref]
		if !found {
			return Manifest{}, fmt.Errorf("missing historical dependency %s", ref)
		}
		if err := d.Entity.Within(); err != nil {
			return Manifest{}, err
		}
		if strings.EqualFold(d.Repository, ".git") {
			return Manifest{}, errors.New("invalid repository directory")
		}
		if prior, ok := pins[d.Repository]; ok {
			if prior != d.Commit {
				return Manifest{}, fmt.Errorf("conflicting commits for repository %s", d.Repository)
			}
		} else {
			remote := remotes[d.Repository]
			if remote == "" {
				return Manifest{}, fmt.Errorf("repository %s unavailable", d.Repository)
			}
			pins[d.Repository] = d.Commit
			m.Repositories = append(m.Repositories, record.Repository{Name: d.Repository, Remote: remote, Commit: d.Commit})
		}
		m.Known = append(m.Known, d.Entity)
		queue = append(queue, d.Requires...)
	}
	if err := m.Within(revision); err != nil {
		return Manifest{}, err
	}
	return m, nil
}
