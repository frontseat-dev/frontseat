// Package config reads repository settings and the catalog entities that configure a build.
// An entity may also have actions of its own, under
// spec.frontseat.actions: the one place a person writes a command. What
// an action reads of other actions is among its inputs, as ":what" or
// "//path:what", and is resolved among the workspace's actions.
//
// All of it is read strictly. A key that is not known, an option a plugin
// does not take, a value of the wrong kind: each is a model.Mistake that names
// the file and what is wrong in it, and nothing is built.
package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/frontseat-dev/frontseat/build/engine/catalog"
	"github.com/frontseat-dev/frontseat/build/engine/internal/yamlnode"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"github.com/frontseat-dev/frontseat/sdk/go/rules"
)

// File is the file a repository says how it is built in, at its root.
const File = "frontseat.yaml"

// Reader reads the files of one repository.
type Reader interface {
	Read(ctx context.Context, path string) ([]byte, bool, error)
	Glob(ctx context.Context, directory string, patterns []string) ([]string, error)
}

// Repository is what one repository says of how it is built.
type Repository struct {
	Rules map[string]buildv1.RulePolicy
	// name is the workspace's name for the repository.
	name string
	// listed are the plugins it lists, in the file's order.
	listed []string
	// repository is what frontseat.yaml sets, by plugin and option.
	repository map[string]map[string]*yaml.Node
	// scopes contains the declarations of plugin settings and target platforms.
	scopes         []*scope
	owners         map[string]*scope
	ownershipError error
	groups         map[entity.Ref]*scope
	// actions are the actions entities have of their own, in the order
	// their files and the files' documents give them.
	actions []Action
	// services are how the repository's entities are started for tests,
	// in the order their files give them.
	services []Service
	// releases are what entities say of how they are released.
	releases []Release
	// tests are the runtime data declared for inferred tests of Components.
	tests []TestRuntime
	// generated are what Components say of their generated directories.
	generated []Generated
}

// platform is what a platform is written as: an operating system and
// an architecture, as the tools that build for one name them.
var platform = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)

// readPlatforms reads spec.frontseat.platforms of one document: a list
// of platforms, each once.
func readPlatforms(file place, node *yaml.Node) ([]string, error) {
	mistake := func(line int, format string, a ...any) ([]string, error) {
		return nil, file.at(line, format, a...)
	}
	if node.Kind != yaml.SequenceNode {
		return mistake(node.Line, "spec.frontseat.platforms is a list of the platforms the entity ships for, each <os>/<arch>, as linux/amd64")
	}
	// A list of none is said too: what is beneath ships for no platform,
	// whatever an entity above it says.
	out := []string{}
	for _, item := range node.Content {
		switch {
		case item.Kind != yaml.ScalarNode || item.ShortTag() != "!!str" || !platform.MatchString(item.Value):
			return mistake(item.Line, "spec.frontseat.platforms holds what is no platform: one is written <os>/<arch>, in small letters and digits, as linux/amd64")
		case slices.Contains(out, item.Value):
			return mistake(item.Line, "spec.frontseat.platforms names a platform twice: each is said once")
		}
		out = append(out, item.Value)
	}
	return out, nil
}

// Platforms returns the first explicit list in the owning Component's membership chain.
func (r *Repository) Platforms(directory string) []string {
	for _, setting := range r.members(directory) {
		if setting != nil && setting.platforms != nil {
			return setting.platforms
		}
	}
	return nil
}

// Releases returns what the repository's entities say of how they are
// released, in the order their files give them.
func (r *Repository) Releases() []Release { return r.releases }

// Services returns how the repository's entities are started for tests.
func (r *Repository) Services() []Service { return r.services }

// TestRuntimes returns Component runtime declarations in file/document order.
func (r *Repository) TestRuntimes() []TestRuntime { return r.tests }

// Action is an action of an entity's own, as its catalog file writes it.
type Action struct {
	// Repository is the repository it is written in; File the catalog
	// file, relative to it.
	Repository, File string
	// Directory is the entity's directory in the repository; empty for
	// the repository's root.
	Directory string
	// Name is its name: lower-case letters, digits and dashes.
	Name string
	// Command is the program it runs and its arguments.
	Command []string
	// Tools are the tools it runs with, each pinned by the repository.
	Tools []string
	// Inputs are what it reads: patterns relative to Directory, and
	// what other actions left, as ":what" or "//path:what".
	Inputs []string
	// Kind is what it is to a build: KindBuild where nothing is
	// written, or KindCheck, KindProgram, KindPackage or KindPublish.
	Kind string
	// Fix is the command that puts right what the check finds, run where
	// the checkout is; nothing, where the check has no fix.
	Fix []string
	// Rewrites are patterns, relative to Directory, of the inputs its
	// command may change.
	Rewrites []string
	// Outputs are what it writes, relative to Directory; a directory's
	// ends in a slash.
	Outputs []string
	// Versioned says it is given the version of the release it is built
	// for, where its command names it.
	Versioned bool
	// InheritEnvironment names the variables of where the daemon runs
	// that an action of KindPublish is given (inherit-environment).
	InheritEnvironment []string
	// Generates are the directories of its outputs that go into the
	// source (generates): what it generates.
	Generates []Generates
	// Changes are patterns, relative to Directory, of what it changes in
	// place (changes): an action that generates source among the files
	// of its directory, whose result is what it changed.
	Changes []string
}

// Generates is a directory an action leaves that goes into the source,
// one entry of its generates:
//
//	generates:
//	  - output: .gen/            # a directory output of the action
//	    into: internal/db        # where it goes, from the catalog file
//	    files: ["*.sql.go"]      # which files there are the generator's
//
// What it leaves there is given to whatever reads that directory in
// place of the checkout's copy, which is held to it, as a plugin's
// generated source is.
type Generates struct {
	// Line is the entry's line in the catalog file.
	Line int
	// Output is the directory output, as the action's outputs write it,
	// ending in a slash.
	Output string
	// Into is where it goes, relative to the entity's directory: "." or
	// a directory beneath it.
	Into string
	// Files are patterns, relative to Into, of the files there that are
	// the generator's.
	Files []string
}

// The kinds of an action an entity writes, as its kind says each: the
// words the plugin contract's Action.kind names them by.
const (
	// KindBuild is an ordinary step of a build: it makes what other
	// actions read.
	KindBuild = "build"
	// KindCheck checks the source, and may have a fix.
	KindCheck = "check"
	// KindProgram is a program that keeps running, started by
	// frontseat run, and no step of a build.
	KindProgram = "program"
	// KindPackage makes what the entity ships: each file it leaves is
	// an artifact of a release.
	KindPackage = "package"
	// KindPublish publishes what a release shipped, where the daemon is.
	KindPublish = "publish"
)

// kinds is what kind takes, in the order a refusal says them.
var kinds = []string{KindBuild, KindCheck, KindProgram, KindPackage, KindPublish}

// onlyOf is each key of an action that only actions of some kinds take,
// with those kinds, as a refusal says them.
var onlyOf = map[string][]string{
	"fix":                 {KindCheck},
	"rewrites":            {KindCheck},
	"inherit-environment": {KindPublish},
	"versioned":           {KindBuild, KindPackage},
	"generates":           {KindBuild},
	"changes":             {KindBuild},
}

// scope holds the settings and membership of one catalog entity.
type scope struct {
	file        place
	ref, parent entity.Ref
	plugins     map[string]map[string]*yaml.Node
	platforms   []string
}

// place is a file of a repository: where what is read of it is written,
// and where a mistake in it is.
type place struct{ repository, file string }

// String is the file as the workspace names it.
func (p place) String() string { return path.Join(p.repository, p.file) }

// at is a mistake at a line of the file.
func (p place) at(line int, format string, a ...any) error {
	return &model.Mistake{Repository: p.repository, File: p.file, Line: line, Message: fmt.Sprintf(format, a...)}
}

// in is the mistake err says, in the file: at the line it says, if it
// says one.
func (p place) in(err error) error {
	var said *model.Mistake
	if errors.As(err, &said) {
		in := *said
		in.Repository, in.File = p.repository, p.file
		return &in
	}
	return &model.Mistake{Repository: p.repository, File: p.file, Message: err.Error()}
}

// Read reads a repository's configuration. A repository with no
// frontseat.yaml does not say how it is built, which is a model.Mistake.
func Read(ctx context.Context, name string, files Reader) (*Repository, error) {
	r := &Repository{
		name: name, owners: map[string]*scope{}, groups: map[entity.Ref]*scope{},
		repository: map[string]map[string]*yaml.Node{},
	}
	raw, found, err := files.Read(ctx, File)
	if err != nil {
		return nil, err
	}
	if !found {
		subject := name
		if subject == "" {
			subject = "the checkout"
		}
		return nil, &model.Mistake{Message: fmt.Sprintf("%s has no %s, which says which plugins build a repository", subject, File)}
	}
	documents, err := parse(r.origin(File), raw, true)
	if err != nil {
		return nil, err
	}
	if len(documents) > 1 {
		return nil, r.origin(File).in(errors.New("it holds more than one document"))
	}
	if len(documents) == 1 {
		root := documents[0]
		for i := 0; i+1 < len(root.Content); i += 2 {
			key, value := root.Content[i], root.Content[i+1]
			if key.Value == "rules" {
				if r.Rules, err = policies(r.origin(File), value); err != nil {
					return nil, err
				}
				continue
			}
			if key.Value != "plugins" {
				return nil, &model.Mistake{Repository: r.name, File: File, Line: key.Line, Message: fmt.Sprintf("it takes no key %s", key.Value), Help: "a repository lists its plugins under plugins and its policies under rules"}
			}
			if r.listed, r.repository, err = plugins(r.origin(File), value); err != nil {
				return nil, err
			}
		}
	}

	// A testdata directory holds fixtures, to every plugin and here: a
	// catalog file in one is no part of the repository's configuration.
	catalogs, err := files.Glob(ctx, "", []string{catalog.File, "**/" + catalog.File, "!**/testdata/**"})
	if err != nil {
		return nil, err
	}
	for _, file := range catalogs {
		raw, _, err := files.Read(ctx, file)
		if err != nil {
			return nil, err
		}
		written := r.origin(file)
		documents, err := parse(written, raw, false)
		if err != nil {
			return nil, err
		}
		directory := path.Dir(file)
		if directory == "." {
			directory = ""
		}
		for _, document := range documents {
			frontseat := yamlnode.Child(yamlnode.Child(document, "spec"), "frontseat")
			spec, err := yamlnode.ResolvedChild(document, "spec")
			if err != nil {
				return nil, written.in(err)
			}
			if spec != nil {
				resolved, err := yamlnode.ResolvedChild(spec, "frontseat")
				if err != nil {
					return nil, written.in(err)
				}
				if resolved != nil && frontseat == nil {
					return nil, written.in(errors.New("spec.frontseat must be written directly, not inherited through an alias or merge"))
				}
			}
			if frontseat != nil {
				if frontseat.Kind != yaml.MappingNode {
					return nil, written.in(errors.New("spec.frontseat must be a map"))
				}
				if err := strict(frontseat, true); err != nil {
					return nil, written.in(err)
				}
			}
			// What is under spec.frontseat is frontseat's to read, all of
			// it: a key it does not read is a mistake, where a key beside
			// it is Backstage's and none of its business.
			if frontseat != nil && frontseat.Kind == yaml.MappingNode {
				for i := 0; i+1 < len(frontseat.Content); i += 2 {
					key := frontseat.Content[i]
					if key.Value != "actions" && key.Value != "plugins" && key.Value != "service" && key.Value != "release" && key.Value != "test" && key.Value != "generated" && key.Value != "platforms" {
						return nil, &model.Mistake{Repository: r.name, File: file, Line: key.Line, Message: fmt.Sprintf("spec.frontseat takes no key %s", key.Value), Help: "it takes actions, generated, platforms, plugins, release, service and test"}
					}
				}
			}
			// A Component with no settings still owns its projects and can inherit.
			at := frontseat
			if at == nil {
				at = document
			}
			ref, err := entityOf(document, at)
			if err != nil {
				if frontseat == nil {
					continue
				}
				return nil, written.in(err)
			}
			var settings *scope
			switch ref.Kind {
			case entity.KindComponent, KindSystem, KindDomain:
				settings = &scope{ref: ref, file: written}
				if ref.Kind == entity.KindComponent {
					if other := r.owners[directory]; other != nil && r.ownershipError == nil && (other.plugins != nil || other.platforms != nil || yamlnode.Child(frontseat, "plugins") != nil || yamlnode.Child(frontseat, "platforms") != nil) {
						r.ownershipError = &catalog.Conflict{Repository: name, Manifest: file, Message: fmt.Sprintf("entities %s and %s both govern %s", other.ref, ref, path.Join(name, directory))}
					}
					r.owners[directory] = settings
				}
				if yamlnode.Child(frontseat, "plugins") != nil || yamlnode.Child(frontseat, "platforms") != nil {
					r.scopes = append(r.scopes, settings)
				}
			}
			if frontseat == nil {
				continue
			}
			if node := yamlnode.Child(frontseat, "test"); node != nil {
				read, err := readTestRuntime(written, directory, ref, node)
				if err != nil {
					return nil, err
				}
				for _, before := range r.tests {
					if before.Entity == read.Entity {
						return nil, written.in(fmt.Errorf("%s declares test runtime data twice, here and in %s", read.Entity, path.Join(before.Repository, before.File)))
					}
				}
				r.tests = append(r.tests, read)
			}
			if node := yamlnode.Child(frontseat, "generated"); node != nil {
				read, err := readGenerated(written, directory, ref, node)
				if err != nil {
					return nil, err
				}
				for _, said := range read {
					for _, before := range r.generated {
						if before.Directory == said.Directory {
							return nil, written.in(fmt.Errorf("%s is said to be generated twice: here and in %s", said.Directory, path.Join(before.Repository, before.File)))
						}
					}
					r.generated = append(r.generated, said)
				}
			}
			if node := yamlnode.Child(frontseat, "platforms"); node != nil {
				if settings == nil {
					return nil, written.at(node.Line, "spec.frontseat.platforms belongs to a Component, System or Domain")
				}
				settings.platforms, err = readPlatforms(written, node)
				if err != nil {
					return nil, err
				}
			}
			if node := yamlnode.Child(frontseat, "service"); node != nil {
				service, err := readService(written, directory, ref, node)
				if err != nil {
					return nil, err
				}
				r.services = append(r.services, service)
			}
			if node := yamlnode.Child(frontseat, "release"); node != nil {
				release, err := readRelease(written, ref, node)
				if err != nil {
					return nil, err
				}
				r.releases = append(r.releases, release)
			}
			if own := yamlnode.Child(frontseat, "actions"); own != nil {
				read, err := actions(written, directory, own)
				if err != nil {
					return nil, err
				}
				r.actions = append(r.actions, read...)
			}
			set := yamlnode.Child(frontseat, "plugins")
			if set == nil {
				continue
			}
			if settings == nil {
				return nil, written.at(set.Line, "spec.frontseat.plugins belongs to a Component, System or Domain")
			}
			_, settings.plugins, err = plugins(written, set)
			if err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

// origin is a file of the repository.
func (r *Repository) origin(file string) place { return place{r.name, file} }

// Plugins returns the plugins the repository lists, in its order.
func (r *Repository) Plugins() []string { return r.listed }

// Actions returns the actions entities of the repository have of their
// own.
func (r *Repository) Actions() []Action { return r.actions }

// named is what an action's name is made of.
var named = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// actions reads a mapping of an entity's own actions.
func actions(file place, directory string, node *yaml.Node) ([]Action, error) {
	if node.Kind != yaml.MappingNode {
		return nil, file.at(node.Line, "actions is a map of actions, each by its name")
	}
	var out []Action
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, body := node.Content[i], node.Content[i+1]
		if !named.MatchString(name.Value) {
			return nil, file.at(name.Line, "an action's name is lower-case letters, digits and dashes, beginning with a letter or a digit")
		}
		if body.Kind != yaml.MappingNode {
			return nil, file.at(body.Line, "the action %s is a map: its command, and what it reads and writes", name.Value)
		}
		action := Action{Repository: file.repository, File: file.file, Directory: directory, Name: name.Value, Kind: KindBuild}
		// said is where each key is written, for a refusal by its kind.
		said := map[string]int{}
		for j := 0; j+1 < len(body.Content); j += 2 {
			key, value := body.Content[j], body.Content[j+1]
			said[key.Value] = key.Line
			var list *[]string
			switch key.Value {
			case "description":
				// What it does, said for whoever reads the file.
				if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" {
					return nil, file.at(value.Line, "description is text")
				}
				continue
			case "command":
				list = &action.Command
			case "tools":
				list = &action.Tools
			case "inputs":
				list = &action.Inputs
			case "outputs":
				list = &action.Outputs
			case "rewrites":
				list = &action.Rewrites
			case "changes":
				list = &action.Changes
			case "fix":
				list = &action.Fix
			case "inherit-environment":
				list = &action.InheritEnvironment
			case "kind":
				kind, ok := text(value)
				if !ok || !slices.Contains(kinds, kind) {
					return nil, file.at(value.Line, "kind is one of %s and %s", strings.Join(kinds[:len(kinds)-1], ", "), kinds[len(kinds)-1])
				}
				action.Kind = kind
				continue
			case "versioned":
				if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!bool" || value.Decode(&action.Versioned) != nil {
					return nil, file.at(value.Line, "versioned is true or false")
				}
				continue
			case "generates":
				read, err := generates(file, value)
				if err != nil {
					return nil, err
				}
				action.Generates = read
				continue
			default:
				return nil, &model.Mistake{Repository: file.repository, File: file.file, Line: key.Line, Message: "an action takes no key " + key.Value, Help: "it takes changes, command, description, fix, generates, inherit-environment, inputs, kind, outputs, rewrites, tools, versioned"}
			}
			read, wrong := textList(value)
			switch {
			case wrong == value:
				return nil, file.at(value.Line, "%s is a list", key.Value)
			case wrong != nil:
				return nil, file.at(wrong.Line, "%s is a list of text", key.Value)
			}
			*list = read
		}
		if len(action.Command) == 0 {
			return nil, file.at(name.Line, "the action %s says no command", name.Value)
		}
		// What only some kinds take is refused, where it is written, by
		// an action of another.
		for _, key := range slices.Sorted(maps.Keys(onlyOf)) {
			if line, written := said[key]; written && !slices.Contains(onlyOf[key], action.Kind) {
				return nil, file.at(line, "the action %s says %s, which only an action of kind %s takes", name.Value, key, strings.Join(onlyOf[key], " or "))
			}
		}
		if action.Kind == KindPackage && len(action.Outputs) == 0 {
			return nil, file.at(said["kind"], "the action %s is of kind package and says no outputs: what it leaves is what is shipped", name.Value)
		}
		out = append(out, action)
	}
	return out, nil
}

// generates reads what an action says it generates: a list of maps of
// output, into and files.
func generates(file place, node *yaml.Node) ([]Generates, error) {
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
		return nil, file.at(node.Line, "generates is a list, each entry a directory output of the action (output), where it goes (into) and which files there are the generator's (files)")
	}
	out := make([]Generates, 0, len(node.Content))
	for _, entry := range node.Content {
		if entry.Kind != yaml.MappingNode {
			return nil, file.at(entry.Line, "an entry of generates is a map of output, into and files")
		}
		said := Generates{Line: entry.Line}
		var files *yaml.Node
		for i := 0; i+1 < len(entry.Content); i += 2 {
			key, value := entry.Content[i], entry.Content[i+1]
			switch key.Value {
			case "output", "into":
				written, ok := text(value)
				if !ok {
					return nil, file.at(value.Line, "generates %s is text", key.Value)
				}
				if key.Value == "output" {
					said.Output = written
				} else {
					said.Into = written
				}
			case "files":
				files = value
			default:
				return nil, &model.Mistake{Repository: file.repository, File: file.file, Line: key.Line, Message: "an entry of generates takes no key " + key.Value, Help: "it takes output, into and files"}
			}
		}
		if said.Output == "" || said.Into == "" {
			return nil, file.at(entry.Line, "an entry of generates says the directory output it is (output) and where it goes (into)")
		}
		if said.Into != "." && !plainBeneath(said.Into) {
			return nil, file.at(entry.Line, "generates into is not \".\" or a directory beneath this catalog file, written plainly")
		}
		if files == nil {
			return nil, file.at(entry.Line, "an entry of generates says which files of where it goes are the generator's (files): what is hidden, compared, written and deleted there")
		}
		read, bad := textList(files)
		if bad != nil || len(read) == 0 {
			return nil, file.at(files.Line, "generates files is a list of patterns, relative to where it goes, of the files there that are the generator's")
		}
		said.Files = read
		out = append(out, said)
	}
	return out, nil
}

// Option is an option as it holds for one directory.
type Option struct {
	// Name is the option's name.
	Name string
	// Value is its value there.
	Value *typev1.OptionValue
	// Repository and File identify the declaration; File is empty for a plugin default.
	Repository, File string
}

// Check holds everything set of a plugin, anywhere in the repository, to
// the options the plugin declared.
func (r *Repository) Check(plugin string, declared []*pluginv1.OptionDeclaration) error {
	if _, err := r.settle(plugin, declared, nil); err != nil {
		return err
	}
	for _, entity := range r.scopes {
		if _, err := r.settle(plugin, declared, entity); err != nil {
			return err
		}
	}
	return nil
}

// CheckScopes validates entity declarations even when this repository has no projects using the plugin.
func (r *Repository) CheckScopes(installed map[string][]*pluginv1.OptionDeclaration) error {
	for _, setting := range r.scopes {
		for _, name := range slices.Sorted(maps.Keys(setting.plugins)) {
			if setting.ref.Kind == entity.KindComponent && !slices.Contains(r.listed, name) {
				return setting.file.in(fmt.Errorf("it sets options of the %s plugin, which the repository does not list in %s", name, File))
			}
			declarations, ok := installed[name]
			if !ok {
				return setting.file.in(fmt.Errorf("there is no plugin %s", name))
			}
			if _, err := r.settle(name, declarations, setting); err != nil {
				return err
			}
		}
	}
	return nil
}

// Options returns every option a plugin declared, each as it holds for a
// directory of the repository, sorted by name.
func (r *Repository) Options(plugin string, declared []*pluginv1.OptionDeclaration, directory string) ([]Option, error) {
	held := map[string]Option{}
	for _, option := range declared {
		held[option.GetName()] = Option{Name: option.GetName(), Value: option.GetDefault()}
	}
	set, err := r.settle(plugin, declared, nil)
	if err != nil {
		return nil, err
	}
	for name, option := range set {
		held[name] = option
	}
	members := r.members(directory)
	for _, entity := range slices.Backward(members[:]) {
		if entity == nil {
			continue
		}
		set, err := r.settle(plugin, declared, entity)
		if err != nil {
			return nil, err
		}
		for name, option := range set {
			held[name] = option
		}
	}
	out := make([]Option, 0, len(held))
	for _, option := range held {
		out = append(out, option)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// settle reads what one place sets of a plugin, the repository's file or
// an entity's, against what the plugin declared.
func (r *Repository) settle(plugin string, declared []*pluginv1.OptionDeclaration, entity *scope) (map[string]Option, error) {
	file, set := r.origin(File), r.repository[plugin]
	if entity != nil {
		file, set = entity.file, entity.plugins[plugin]
	}
	out := map[string]Option{}
	// The first by name is the one refused, whenever it is read.
	for _, name := range slices.Sorted(maps.Keys(set)) {
		node := set[name]
		var option *pluginv1.OptionDeclaration
		for _, d := range declared {
			if d.GetName() == name {
				option = d
			}
		}
		if option == nil {
			return nil, &model.Mistake{Repository: file.repository, File: file.file, Line: node.Line, Message: fmt.Sprintf("the %s plugin takes no option %s", plugin, name), Help: taken(declared)}
		}
		if entity != nil && !option.GetEntitySettable() {
			return nil, file.at(node.Line, "%s is set for a repository, in %s, and not by a Component", name, File)
		}
		value, err := valueOf(option, node)
		if err != nil {
			return nil, file.at(node.Line, "%s", err)
		}
		out[name] = Option{Name: name, Value: value, Repository: file.repository, File: file.file}
	}
	return out, nil
}

// taken says which options a plugin takes, for whoever misspelt one.
func taken(declared []*pluginv1.OptionDeclaration) string {
	if len(declared) == 0 {
		return "it takes none"
	}
	names := make([]string, 0, len(declared))
	for _, option := range declared {
		names = append(names, option.GetName())
	}
	sort.Strings(names)
	return "it takes " + strings.Join(names, ", ")
}

// valueOf reads a value as the kind its option takes, which its default
// says.
func valueOf(option *pluginv1.OptionDeclaration, node *yaml.Node) (*typev1.OptionValue, error) {
	name := option.GetName()
	scalar := func(tag string) bool { return node.Kind == yaml.ScalarNode && node.ShortTag() == tag }
	switch option.GetDefault().GetValue().(type) {
	case *typev1.OptionValue_StringValue:
		value, ok := text(node)
		if !ok {
			return nil, fmt.Errorf("%s is text", name)
		}
		return &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: value}}, nil
	case *typev1.OptionValue_BoolValue:
		// YAML writes true as true, True or TRUE: what was meant is read
		// from the value, not from how it was spelt.
		var on bool
		if !scalar("!!bool") || node.Decode(&on) != nil {
			return nil, fmt.Errorf("%s is true or false", name)
		}
		return &typev1.OptionValue{Value: &typev1.OptionValue_BoolValue{BoolValue: on}}, nil
	case *typev1.OptionValue_IntValue:
		number, ok := whole[int64](node)
		if !ok {
			return nil, fmt.Errorf("%s is a whole number", name)
		}
		return &typev1.OptionValue{Value: &typev1.OptionValue_IntValue{IntValue: number}}, nil
	case *typev1.OptionValue_StringListValue:
		items, wrong := textList(node)
		switch {
		case wrong == node:
			return nil, fmt.Errorf("%s is a list", name)
		case wrong != nil:
			return nil, fmt.Errorf("%s is a list of text", name)
		}
		return &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{Values: items}}}, nil
	}
	return nil, fmt.Errorf("the plugin does not say what kind of value %s takes", name)
}

// plugins reads a mapping of plugins to what is set of each.
func plugins(file place, node *yaml.Node) ([]string, map[string]map[string]*yaml.Node, error) {
	if node.Kind != yaml.MappingNode {
		return nil, nil, file.at(node.Line, "plugins is a map of plugins, each to what it sets")
	}
	var names []string
	set := map[string]map[string]*yaml.Node{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, options := node.Content[i], node.Content[i+1]
		names = append(names, name.Value)
		set[name.Value] = map[string]*yaml.Node{}
		switch {
		case options.Kind == yaml.ScalarNode && options.ShortTag() == "!!null":
		case options.Kind == yaml.MappingNode:
			for j := 0; j+1 < len(options.Content); j += 2 {
				set[name.Value][options.Content[j].Value] = options.Content[j+1]
			}
		default:
			return nil, nil, file.at(options.Line, "what is set of the %s plugin is a map of its options", name.Value)
		}
	}
	return names, set, nil
}

// parse rejects duplicate keys throughout. Aliases are forbidden in Frontseat
// configuration; catalog-owned fields follow their ecosystem's YAML semantics.
func parse(file place, raw []byte, noAliases bool) ([]*yaml.Node, error) {
	if len(raw) > yamlnode.MaxDocumentBytes {
		return nil, file.in(errors.New("configuration exceeds 4 MiB"))
	}
	var documents []*yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var document yaml.Node
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			return documents, nil
		}
		if err != nil {
			return nil, file.in(err)
		}
		if len(document.Content) == 0 {
			continue
		}
		root := document.Content[0]
		if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
			continue
		}
		if root.Kind != yaml.MappingNode {
			return nil, file.at(root.Line, "a document is a map")
		}
		if err := strict(root, noAliases); err != nil {
			return nil, file.in(err)
		}
		documents = append(documents, root)
	}
}

func strict(node *yaml.Node, noAliases bool) error {
	if noAliases && (node.Kind == yaml.AliasNode || node.Anchor != "") {
		return &model.Mistake{Line: node.Line, Message: "anchors and aliases are not read", Help: "write the value out"}
	}
	if node.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			if seen[key.Value] {
				return &model.Mistake{Line: key.Line, Message: key.Value + " is set twice"}
			}
			seen[key.Value] = true
		}
	}
	for _, each := range node.Content {
		if err := strict(each, noAliases); err != nil {
			return err
		}
	}
	return nil
}

func policies(file place, node *yaml.Node) (map[string]buildv1.RulePolicy, error) {
	if node.Kind != yaml.MappingNode {
		return nil, file.at(node.Line, "rules must map rule IDs to policies")
	}
	out := map[string]buildv1.RulePolicy{}
	for i := 0; i < len(node.Content); i += 2 {
		k, v := node.Content[i], node.Content[i+1]
		plugin, name, ok := strings.Cut(k.Value, "/")
		if !ok || plugin == "" || name == "" || path.Clean(k.Value) != k.Value || strings.ContainsAny(k.Value, " \t\n") || v.Kind != yaml.MappingNode || len(v.Content) != 2 {
			return nil, file.at(k.Line, "rule %q must name plugin/check and have exactly one conformance or compliance policy", k.Value)
		}
		class, value := v.Content[0].Value, v.Content[1].Value
		policy, ok := rules.Parse(class, value)
		if !ok {
			return nil, file.at(k.Line, "rule %s requires conformance (bronze, silver, gold) or compliance (announce, warn, fail)", k.Value)
		}
		out[k.Value] = policy
	}
	return out, nil
}
