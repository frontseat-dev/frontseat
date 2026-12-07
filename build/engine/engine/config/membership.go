package config

import (
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/engine/catalog"
	"maps"
	"path"

	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// The path locates the project owner. Only the owner's catalog relationships
// supply inherited settings, including when a parent lives in another repository.
func (r *Repository) members(directory string) [3]*scope {
	var members [3]*scope
	for {
		if owner, found := r.owners[directory]; found {
			if owner == nil {
				return members
			}
			members[0] = owner
			if system := r.groups[owner.parent]; system != nil {
				members[1] = system
				members[2] = r.groups[system.parent]
			}
			return members
		}
		if directory == "" || directory == "." {
			return members
		}
		next := path.Dir(directory)
		if next == directory {
			return members
		}
		directory = next
		if directory == "." {
			directory = ""
		}
	}
}

// Workspace resolves groups against every repository. Copies keep settings
// cached by an earlier evaluation independent of this workspace's membership.
func Workspace(repositories []*Repository, nodes []catalog.Node, providers map[string]bool) ([]*Repository, []MissingParent, error) {
	groups := make(map[entity.Ref]*scope)
	copies := make(map[string]*Repository)
	declared := make(map[string]map[entity.Ref]*scope)
	joined := make([]*Repository, len(repositories))
	for i, r := range repositories {
		copy := *r
		if providers[r.name] {
			copy.owners = map[string]*scope{}
		} else {
			if r.ownershipError != nil {
				return nil, nil, r.ownershipError
			}
			copy.owners = maps.Clone(r.owners)
		}
		copy.groups = groups
		joined[i] = &copy
		copies[r.name] = &copy
		declared[r.name] = make(map[entity.Ref]*scope)
		for _, local := range r.scopes {
			if other := declared[r.name][local.ref]; other != nil {
				return nil, nil, duplicate(local, other)
			}
			settings := *local
			declared[r.name][settings.ref] = &settings
		}
	}
	var missing map[entity.Ref]MissingParent
	for _, node := range nodes {
		kind := node.Ref.Kind
		r := copies[node.Repository]
		if r == nil {
			continue
		}
		if kind != entity.KindComponent {
			for _, root := range node.Roots {
				r.owners[root] = nil
			}
			if kind != KindSystem && kind != KindDomain {
				continue
			}
		}
		settings := declared[node.Repository][node.Ref]
		if settings == nil {
			settings = &scope{ref: node.Ref, file: r.origin(node.Manifest)}
		}
		if kind == entity.KindComponent {
			for _, root := range node.Roots {
				r.owners[root] = settings
			}
		} else {
			groups[node.Ref] = settings
		}
		for _, relation := range node.Relations {
			if relation.Type != "partOf" || !(kind == entity.KindComponent && relation.Target.Kind == KindSystem || kind == KindSystem && relation.Target.Kind == KindDomain) {
				continue
			}
			if settings.parent != (entity.Ref{}) && settings.parent != relation.Target {
				return nil, nil, settings.file.at(0, "%s has multiple %s parents", node.Ref, relation.Target.Kind)
			}
			settings.parent = relation.Target
			if !relation.TargetPresent {
				if missing == nil {
					missing = map[entity.Ref]MissingParent{}
				}
				missing[node.Ref] = MissingParent{Member: node.Ref, Declaring: node.Ref, Parent: relation.Target, Repository: node.Repository, File: node.Manifest}
			}
		}
	}
	if len(missing) == 0 {
		return joined, nil, nil
	}
	var problems []MissingParent
	for _, node := range nodes {
		if problem, found := missing[node.Ref]; found {
			problems = append(problems, problem)
			continue
		}
		if node.Ref.Kind == entity.KindComponent {
			for _, relation := range node.Relations {
				if problem, found := missing[relation.Target]; found && relation.Type == "partOf" && relation.Target.Kind == KindSystem {
					problem.Member = node.Ref
					problems = append(problems, problem)
				}
			}
		}
	}
	return joined, problems, nil
}

func duplicate(s, other *scope) error {
	return &catalog.Conflict{Repository: s.file.repository, Manifest: s.file.file, Duplicate: true, Message: fmt.Sprintf("duplicate entity %s is described twice, also described in %s", s.ref, other.file)}
}

// MissingParent identifies the member whose inherited settings cannot be
// resolved and the declaration that names the absent System or Domain.
type MissingParent struct {
	Member, Declaring, Parent entity.Ref
	Repository, File          string
}
