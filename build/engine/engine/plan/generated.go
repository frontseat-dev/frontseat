package plan

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// GeneratedSource is authoritative source contributed by a producing action.
// Directory is repository-relative; Output is relative to ProjectRoot.
// Configuration is the generator configuration it is generated from,
// relative to the repository; empty where it is generated from none.
type GeneratedSource struct {
	Repository, ProjectRoot, Directory, Output string
	Producer                                   model.Label
	Patterns                                   []string
	Configuration                              string
	// Kept is whether the checkout keeps a copy of it, as its owner said
	// (checked-in); unsaid, its version control says.
	Kept Kept
}

// Kept is what the Component that owns a generated directory says of
// whether the checkout keeps a copy of it (spec.frontseat.generated,
// checked-in).
type Kept uint8

const (
	// KeptAsTracked: nothing is said, and the checkout keeps a copy where
	// its version control tracks a file of the directory or the working
	// tree holds one.
	KeptAsTracked Kept = iota
	// KeptAlways: the copy is always compared, whatever is tracked or
	// there (checked-in: true): the first copy, or a checkout with no
	// version control.
	KeptAlways
	// KeptNever: what the checkout holds there is not held to what is
	// generated (checked-in: false).
	KeptNever
)

// Covers reports whether a checkout file belongs to generated authority.
func (g GeneratedSource) Covers(repository, file string) bool {
	return repository == g.Repository && pattern.Within(g.Directory, path.Clean(file), g.Patterns)
}

// AllowsOutput holds worker-produced file names to their declared authority.
func (g GeneratedSource) AllowsOutput(file string) bool { return pattern.Select(g.Patterns, file) }

// ArtifactInput binds one producer output to a consumer's input selection.
// Into is relative to the consumer project; source and destination roots need
// not coincide, as when a dependent receives another module's composed source.
// Within is where the claim is beneath the root it is bound at, empty where
// it is that root: Patterns and Generated select files relative to the root,
// and the producer's files are placed at Into/Within.
type ArtifactInput struct {
	Source    GeneratedSource
	Into      string
	Within    string
	Patterns  []string
	Generated []pattern.Selection
}

// AcceptsSnapshot applies generated authority before source is read or copied.
func (a Action) AcceptsSnapshot(repository, file string) bool {
	for _, claim := range a.GeneratedSources {
		if claim.Covers(repository, file) {
			return false
		}
	}
	return true
}

// Accepts applies both the input set's generated selection and all exclusions
// in the final action/provider selection. Producer ownership is checked first.
// The file is relative to the root the claim is bound at (Within joined).
func (a ArtifactInput) Accepts(file string) bool {
	if !pattern.Select(a.Patterns, file) {
		return false
	}
	for _, selection := range a.Generated {
		if selection.Accepts(file) {
			return true
		}
	}
	return false
}

// BindGenerated adds inferred producer edges and selective content bindings.
// A claim binds to each source root that holds it, at it or beneath it (a
// directory inside a module), whose selection accepting generated source
// may select something of it: a root that holds a nested project leaves
// it out of what it selects ("!lib/**", as the Go plugin leaves out a
// nested module), and is not bound, while a TypeScript configuration
// that includes its workspace's packages is bound with each package.
// Overlapping authoritative
// directories are refused before any action runs. A claim no action
// holds binds nothing: its producer still holds the checkout's copy of
// it to what it generated, which a run asked to fix writes (ABI.md,
// Generated source).
func BindGenerated(actions []Action, generated []GeneratedSource) error {
	if len(generated) == 0 {
		return nil
	}
	for i, claim := range generated {
		for _, before := range generated[:i] {
			if claim.Repository == before.Repository && Meet(claim.Directory, before.Directory) {
				return &model.Mistake{Message: fmt.Sprintf("%s and %s claim overlapping generated source directories %s and %s", before.Producer, claim.Producer, before.Directory, claim.Directory)}
			}
		}
		if _, err := bindClaim(actions, claim); err != nil {
			return err
		}
	}
	for i := range actions {
		actions[i].GeneratedSources = generated
	}
	return Check(actions)
}

// Meet says whether two generated directories of one repository meet:
// one is the other, or within it, the repository's root holding every
// other.
func Meet(one, other string) bool {
	return path.Clean(one) == "." || path.Clean(other) == "." || one == other || strings.HasPrefix(one+"/", other+"/") || strings.HasPrefix(other+"/", one+"/")
}

// takenAt says whether a root takes a claim, and where the claim is
// beneath it: the root holds the claim's directory, and what it
// selects, and each selection of it that accepts generated source, may
// select something beneath it.
func takenAt(claim GeneratedSource, repository, root string, patterns []string, selected []pattern.Selection) (string, bool) {
	if repository != claim.Repository || len(selected) == 0 {
		return "", false
	}
	within, beneath := holds(path.Clean(root), claim.Directory)
	if !beneath {
		return "", false
	}
	if within == "" {
		return within, true
	}
	if pattern.Excludes(patterns, within) {
		return "", false
	}
	for _, selection := range selected {
		if !slices.ContainsFunc(selection, func(scope []string) bool { return pattern.Excludes(scope, within) }) {
			return within, true
		}
	}
	return "", false
}

// Takes says whether an action would be given what a claim generates,
// by what it reads of its own project or is handed of another
// (BindGenerated).
func Takes(action Action, claim GeneratedSource) bool {
	for _, group := range action.Sources {
		if _, taken := takenAt(claim, action.Repository, group.Directory, group.Patterns, group.Generated); taken {
			return true
		}
	}
	for _, handed := range action.Handed {
		if _, taken := takenAt(claim, handed.Repository, handed.Root, handed.Patterns, handed.Generated); taken {
			return true
		}
	}
	return false
}

// bindClaim binds a claim into each action that reads a root that takes
// it (BindGenerated), and says whether any does.
func bindClaim(actions []Action, claim GeneratedSource) (bool, error) {
	takes := func(repository, root string, patterns []string, selected []pattern.Selection) (string, bool) {
		return takenAt(claim, repository, root, patterns, selected)
	}
	bound := false
	for i := range actions {
		action := &actions[i]
		bind := func(into, within string, patterns []string, selections []pattern.Selection) {
			bound = true
			action.Artifacts = append(action.Artifacts, ArtifactInput{Source: claim, Into: into, Within: within, Patterns: patterns, Generated: selections})
			if !slices.Contains(action.Needs, claim.Producer) {
				action.Needs = append(action.Needs, claim.Producer)
				action.ArtifactOnly = append(action.ArtifactOnly, claim.Producer)
			}
		}
		for _, group := range action.Sources {
			within, taken := takes(action.Repository, group.Directory, group.Patterns, group.Generated)
			if !taken {
				continue
			}
			into, err := filepath.Rel(filepath.FromSlash("/"+action.ProjectRoot), filepath.FromSlash("/"+group.Directory))
			if err != nil {
				return false, err
			}
			bind(filepath.ToSlash(into), within, group.Patterns, group.Generated)
		}
		for _, handed := range action.Handed {
			if within, taken := takes(handed.Repository, handed.Root, handed.Patterns, handed.Generated); taken {
				bind(handed.Into, within, handed.Patterns, handed.Generated)
			}
		}
	}
	return bound, nil
}

// BindEvaluations binds into evaluations what each claim generates
// where an input set they read accepts it, as BindGenerated binds it
// into actions: each then needs the claim's producer, which runs before
// the workspace is planned (Evaluate). A claim no evaluation reads binds
// nothing.
func BindEvaluations(evaluations []Action, generated []GeneratedSource) error {
	for _, claim := range generated {
		if _, err := bindClaim(evaluations, claim); err != nil {
			return err
		}
	}
	return nil
}

// holds reports whether a root holds a directory, at it or beneath it, and
// where the directory is relative to the root: empty where it is the root.
// A root of "." holds every directory of its repository.
func holds(root, directory string) (string, bool) {
	directory = path.Clean(directory)
	switch {
	case root == directory:
		return "", true
	case root == ".":
		return directory, true
	case strings.HasPrefix(directory, root) && len(directory) > len(root) && directory[len(root)] == '/':
		return directory[len(root)+1:], true
	}
	return "", false
}
