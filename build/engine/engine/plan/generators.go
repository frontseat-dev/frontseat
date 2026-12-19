package plan

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// Found is a generator configuration a plugin's patterns select
// (generator_configurations): a file a generator reads, with the
// actions that generate from it, or, for one that takes no part, the
// line that would enable it.
type Found struct {
	// Repository is the repository it is in; File the file, relative to
	// it.
	Repository, File string
	// Plugin is the plugin whose patterns select it.
	Plugin string
	// Producers are the actions that generate from it; none, where it
	// takes no part.
	Producers []model.Label
	// Enable is, for one that takes no part, the entry that makes it take
	// part, and where it is written: under spec.frontseat.generators of
	// the catalog file of the Component that owns its directory.
	Enable string
}

// CloneFound copies found configurations, with their producers.
func CloneFound(found []Found) []Found {
	out := slices.Clone(found)
	for i := range out {
		out[i].Producers = slices.Clone(out[i].Producers)
	}
	return out
}

// Within reports whether the configuration is at or beneath a directory
// of the workspace, "" being all of it.
func (f Found) Within(directory string) bool {
	at := path.Join(f.Repository, f.File)
	return directory == "" || at == directory || strings.HasPrefix(at, directory+"/")
}

// NoGenerators is what a build that generates is refused with where
// what it was pointed at holds no action that generates source: it is
// `frontseat generate` of nothing, as NoTests is `frontseat test` of
// nothing, and ends EXIT_CODE_NO_GENERATORS_FOUND.
type NoGenerators struct {
	// Targets are what the build was pointed at; none is the workspace.
	Targets []string
	// Ungenerated are the generator configurations found there that take
	// no part, each with the line that would enable it.
	Ungenerated []Found
}

func (n *NoGenerators) Error() string {
	said := "nothing the build was asked for generates source: no action of it is a producer of generated source"
	if len(n.Targets) > 0 {
		said = "nothing " + strings.Join(n.Targets, ", ") + " points at generates source: no action of it is a producer of generated source"
	}
	if len(n.Ungenerated) > 0 {
		said += fmt.Sprintf(", and %d generator configurations are found there that take no part, each said with the line that would enable it", len(n.Ungenerated))
	}
	return said
}

// Producers are the labels of the actions that generate source, of
// every claim the actions hold, and of each action that generates source
// in place.
func Producers(actions []Action) map[model.Label]bool {
	out := map[model.Label]bool{}
	for _, action := range actions {
		for _, claim := range action.GeneratedSources {
			out[claim.Producer] = true
		}
		if action.InPlace() {
			out[action.Label] = true
		}
	}
	return out
}

// Generators keeps, of what a build was asked, the actions that generate
// source, whatever they are named and whichever plugin declared them,
// or an entity's own action that says it generates; and of what it
// needed, what those need: what `frontseat generate` builds. Of those
// that generate source in place, two that could change one path are each
// refused (Overlapping), which fails this build and no other. needed
// holds all that asked needs. Where asked holds no producer, it is
// *NoGenerators, with ungenerated, the configurations found and not
// generated in what was pointed at.
func Generators(needed, asked []Action, targets []string, ungenerated []Found) (runs, producers []Action, err error) {
	producing := Producers(needed)
	for _, action := range asked {
		if producing[action.Label] {
			producers = append(producers, action)
		}
	}
	// What a path points at is what generates source there too, wherever
	// its producer is: the producer of a directory beneath the path, where
	// the build needs it.
	destinations := map[model.Label]bool{}
	for _, target := range targets {
		at, ok := Directory(target)
		if !ok {
			continue
		}
		// Every action holds every claim of the workspace (BindGenerated).
		for _, action := range needed {
			if len(action.GeneratedSources) == 0 {
				continue
			}
			for _, claim := range action.GeneratedSources {
				where := path.Join(claim.Repository, claim.Directory)
				if at == "" || where == at || strings.HasPrefix(where, at+"/") {
					destinations[claim.Producer] = true
				}
			}
			break
		}
	}
	for _, action := range needed {
		if destinations[action.Label] && !slices.ContainsFunc(producers, func(p Action) bool { return p.Label == action.Label }) {
			producers = append(producers, action)
		}
	}
	if len(producers) == 0 {
		return nil, nil, &NoGenerators{Targets: slices.Clone(targets), Ungenerated: ungenerated}
	}
	// What it runs, each in-place producer refused where another it runs
	// could change a path it could, and the producers kept as it runs them.
	runs = Overlapping(With(needed, producers))
	ran := make(map[model.Label]Action, len(runs))
	for _, action := range runs {
		ran[action.Label] = action
	}
	for i := range producers {
		producers[i] = ran[producers[i].Label]
	}
	return runs, producers, nil
}
