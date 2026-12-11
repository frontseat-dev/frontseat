package evaluate

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

func missingParent(problem config.MissingParent) error {
	return &model.Mistake{Repository: problem.Repository, File: problem.File, Message: fmt.Sprintf("%s names %s as its parent, but the workspace contains no such entity", problem.Declaring, problem.Parent)}
}

// checkMemberTarget also covers an explicitly named group without source roots.
func (e Evaluation) checkMemberTarget(target string) error {
	if at, directory := plan.Directory(target); directory {
		for _, located := range e.Entities {
			root := located.Path()
			if at == "" || root == at || strings.HasPrefix(root, at+"/") {
				if err := e.checkMember(located.Ref); err != nil {
					return err
				}
			}
		}
		return nil
	}
	pattern, err := entity.ParsePattern(target)
	if err != nil {
		return nil
	}
	var refs []entity.Ref
	for _, node := range e.Catalog.Entities() {
		refs = append(refs, node.Ref)
	}
	ref, found, err := pattern.Find(refs)
	if err == nil && found {
		return e.checkMember(ref)
	}
	return nil
}

func (e Evaluation) checkMember(ref entity.Ref) error {
	for _, problem := range e.missingParents {
		if ref == problem.Member {
			return missingParent(problem)
		}
	}
	return nil
}

func (e Evaluation) checkOwner(owners graph.Owners, at string) error {
	if owner, found := owners.Of(at); found {
		return e.checkMember(owner.Ref)
	}
	return nil
}

func (e Evaluation) checkActionMembership(owners graph.Owners, action plan.Action) error {
	if err := e.checkOwner(owners, action.Label.Path); err != nil {
		return err
	}
	for _, files := range action.Handed {
		if err := e.checkOwner(owners, path.Join(files.Repository, files.Root)); err != nil {
			return err
		}
	}
	if action.Beside != nil {
		for _, name := range slices.Sorted(maps.Keys(action.Beside.Programs)) {
			if err := e.checkActionMembership(owners, action.Beside.Programs[name]); err != nil {
				return err
			}
		}
	}
	if action.InStep != nil {
		for _, described := range action.InStep.Entities {
			if err := e.checkMember(described.Entity); err != nil {
				return err
			}
		}
	}
	return nil
}
