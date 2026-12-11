package graph

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/record"
)

// Graph is a workspace's projects and what provides what each requires.
type Graph struct {
	projects []Project
	// provider is the first project that provides a coordinate, by its
	// place among projects.
	provider map[model.Coordinate]int
	// elsewhere are the other projects that provide a coordinate, each of
	// a repository of its own: nil where no coordinate has more than one.
	elsewhere map[model.Coordinate][]int
}

// Resolve finds, for everything the projects require, the project that
// provides it: the one of the requiring project's own repository where
// there is one, and otherwise the one of the workspace. What no project
// provides is left to come from outside the workspace. A coordinate two
// projects of one repository provide is a model.Mistake that names both,
// and so is one a project requires that its own repository does not
// provide and two others do: nothing could say which was meant.
func Resolve(projects []Project) (*Graph, error) {
	g := &Graph{projects: projects, provider: map[model.Coordinate]int{}}
	seen := make(map[model.ProjectRef]bool, len(projects))
	for i, project := range projects {
		ref := project.Ref()
		if seen[ref] {
			return nil, &model.Mistake{Message: fmt.Sprintf("project %s was declared twice", ref)}
		}
		seen[ref] = true
		for _, provide := range project.Provides {
			if _, taken := g.provider[provide.Coordinate]; !taken {
				g.provider[provide.Coordinate] = i
				continue
			}
			if other, held := g.providerTo(project.Repository, provide.Coordinate); held && projects[other].Repository == project.Repository {
				return nil, &model.Mistake{Message: fmt.Sprintf("%s is provided by %s and %s", provide.Coordinate, projects[other].Ref(), ref)}
			}
			if g.elsewhere == nil {
				g.elsewhere = map[model.Coordinate][]int{}
			}
			g.elsewhere[provide.Coordinate] = append(g.elsewhere[provide.Coordinate], i)
		}
	}
	if g.elsewhere == nil {
		return g, nil
	}
	for _, project := range projects {
		for _, requirement := range project.Requires {
			others, several := g.elsewhere[requirement.Coordinate]
			if !several || requirement.Outside {
				continue
			}
			if _, held := g.providerTo(project.Repository, requirement.Coordinate); held {
				continue
			}
			names := []string{projects[g.provider[requirement.Coordinate]].Ref().String()}
			for _, other := range others {
				names = append(names, projects[other].Ref().String())
			}
			slices.Sort(names)
			return nil, &model.Mistake{Repository: project.Repository, File: requirement.File, Line: int(requirement.Line),
				Message: fmt.Sprintf("%s, which %s requires, is provided by %s and %s and by no project of its own repository",
					requirement.Coordinate, project.Ref(), strings.Join(names[:len(names)-1], ", "), names[len(names)-1])}
		}
	}
	return g, nil
}

// ProvidedBy returns the project of the workspace that provides a
// coordinate to a project of a repository: its own repository's where
// there is one, and otherwise the one project of the workspace that does.
func (g *Graph) ProvidedBy(repository string, coordinate model.Coordinate) (Project, bool) {
	i, held := g.providerTo(repository, coordinate)
	if !held {
		return Project{}, false
	}
	return g.projects[i], true
}

// providerTo is ProvidedBy, by the provider's place among the projects.
func (g *Graph) providerTo(repository string, coordinate model.Coordinate) (int, bool) {
	first, held := g.provider[coordinate]
	if !held {
		return 0, false
	}
	others := g.elsewhere[coordinate]
	if len(others) == 0 {
		return first, true
	}
	if g.projects[first].Repository == repository {
		return first, true
	}
	for _, other := range others {
		if g.projects[other].Repository == repository {
			return other, true
		}
	}
	// Several repositories provide it and its own does not: Resolve
	// refused whatever requires it so.
	return 0, false
}

// Handover is something a project is handed: what a project it requires
// provides.
type Handover struct {
	// From is the project that hands it.
	From Project
	// Provide is what it hands.
	Provide Provide
	// By is the project whose requirement brings it, the project handed
	// it or one that project is handed, and Requirement that requirement.
	By          model.ProjectRef
	Requirement Requirement
}

// Handed returns what a project is handed: what each project that
// provides something it requires hands, and what the projects those
// require hand in turn, each once, the nearest first, and each provided
// to the project that requires it as ProvidedBy says. A
// tool that is given a project it requires needs what that one requires
// too. What a project's tool resolved from outside is handed by no
// project, and what a project requires as its Plan says (Closed) is the
// whole of what it needs: what those projects require is not followed
// for it.
func (g *Graph) Handed(project Project) []Handover {
	// What is handed is a coordinate of a provider: a project of
	// another repository may be answered otherwise for one coordinate.
	type handed struct {
		coordinate model.Coordinate
		from       int
	}
	seen := map[handed]bool{}
	var out []Handover
	var follow func(of Project)
	follow = func(of Project) {
		var next []Project
		for _, requirement := range of.Requires {
			if requirement.Outside {
				continue
			}
			i, held := g.providerTo(of.Repository, requirement.Coordinate)
			if !held || seen[handed{requirement.Coordinate, i}] {
				continue
			}
			seen[handed{requirement.Coordinate, i}] = true
			from := g.projects[i]
			if from.Ref() == project.Ref() {
				continue
			}
			for _, provide := range from.Provides {
				if provide.Coordinate == requirement.Coordinate {
					out = append(out, Handover{From: from, Provide: provide, By: of.Ref(), Requirement: requirement})
				}
			}
			next = append(next, from)
		}
		if of.Closed {
			return
		}
		for _, from := range next {
			follow(from)
		}
	}
	follow(project)
	return out
}

// Owners are the entities of a workspace by their directories, to say
// which owns what is at a path: made once and asked for many paths
// (Owning).
type Owners struct {
	// at is each directory an entity is in, cleaned, with the first
	// entity there.
	at map[string]record.Located
}

// Owning indexes entities by their directories.
func Owning(entities []record.Located) Owners {
	at := make(map[string]record.Located, len(entities))
	for _, entity := range entities {
		root := path.Clean(entity.Path())
		if _, taken := at[root]; !taken {
			at[root] = entity
		}
	}
	return Owners{at: at}
}

// Of returns the entity that owns what is at a path of the workspace:
// the one whose directory it is in, the deepest where one entity's
// directory is in another's, and the first of the entities where two
// are in one directory.
func (o Owners) Of(at string) (record.Located, bool) {
	at = path.Clean(at)
	if !filepath.IsLocal(filepath.FromSlash(at)) {
		return record.Located{}, false
	}
	for {
		if owner, found := o.at[at]; found {
			return owner, true
		}
		if at == "." {
			return record.Located{}, false
		}
		at = path.Dir(at)
	}
}

// Owner returns the entity that owns what is at a path of the workspace,
// as Owners.Of does, for one path: where many are asked of the same
// entities, index them once (Owning).
func Owner(entities []record.Located, at string) (record.Located, bool) {
	return Owning(entities).Of(at)
}
