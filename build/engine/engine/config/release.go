package config

import (
	"errors"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"go.yaml.in/yaml/v4"

	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Release is what one entity's catalog file says of how it is released:
// spec.frontseat.release. A setting it does not say is inherited, or is
// the default; which is for whoever resolves it to say.
type Release struct {
	// Repository is the repository it is written in; File the catalog
	// file, relative to it.
	Repository, File string
	// Entity is the entity that says it.
	Entity entity.Ref
	// Settings are the settings it says, by key, each as it is written;
	// history is said by its key, with nothing, and is read into History.
	Settings map[string]string
	// History are the writings its releases were tagged in before, as
	// spec.frontseat.release.history lists them.
	History []Writing
}

// Writing is how a unit's releases are tagged: the pattern of their
// tags, the scheme their versions are written in and the marker a
// release ends with. What an entry of history leaves out is the unit's
// own tag and scheme, and no marker.
type Writing struct {
	Tag, Scheme, Marker string
}

// The settings of spec.frontseat.release that are read.
const (
	ReleaseGrouping   = "grouping"
	ReleaseTag        = "tag"
	ReleaseInitial    = "initial"
	ReleaseVersioning = "versioning"
	ReleaseBranching  = "branching"
	// ReleasePrerelease is how a prerelease is spelled after the
	// version's dash, and ReleasePrereleaseTag whether one is tagged.
	ReleasePrerelease    = "prerelease"
	ReleasePrereleaseTag = "prerelease-tag"
	// ReleaseScheme is how a unit's versions are written and moved,
	// ReleaseMarker what its releases end with, ReleaseFlavour what one
	// entity's own version ends with, and ReleaseHistory the writings its
	// releases were tagged in before.
	ReleaseScheme  = "scheme"
	ReleaseMarker  = "marker"
	ReleaseFlavour = "flavour"
	ReleaseHistory = "history"
)

// The schemes a unit's versions are written in.
const (
	SchemeSemver     = "semver"
	SchemeMajorMinor = "major-minor"
	SchemeNumber     = "number"
	SchemeCalendar   = "calendar"
)

// Schemes are the schemes, in the order they are said.
var Schemes = []string{SchemeSemver, SchemeMajorMinor, SchemeNumber, SchemeCalendar}

// Widths are how many numbers a scheme writes a version with: semver
// and calendar three, major-minor two and, on a maintenance line, three,
// number one.
func Widths(scheme string) []int {
	switch scheme {
	case SchemeMajorMinor:
		return []int{2, 3}
	case SchemeNumber:
		return []int{1}
	}
	return []int{3}
}

var (
	markerForm  = regexp.MustCompile(`^\.[A-Za-z][A-Za-z0-9]*$`)
	flavourForm = regexp.MustCompile(`^-[A-Za-z][A-Za-z0-9]*$`)
)

// GroupingSynced and GroupingIndependent are what grouping may say.
const (
	GroupingSynced      = "synced"
	GroupingIndependent = "independent"
)

// KindDomain and KindSystem are the kinds of the groups a Component is
// released with, as a reference writes a kind.
const (
	KindDomain = "domain"
	KindSystem = "system"
)

// releaseKeys are the settings read; any other is refused, with
// releaseSettings, which names them.
var (
	releaseKeys     = map[string]bool{ReleaseGrouping: true, ReleaseTag: true, ReleaseInitial: true, ReleaseVersioning: true, ReleaseBranching: true, ReleasePrerelease: true, ReleasePrereleaseTag: true, ReleaseScheme: true, ReleaseMarker: true, ReleaseFlavour: true, ReleaseHistory: true}
	releaseSettings = strings.Join(slices.Sorted(maps.Keys(releaseKeys)), ", ")
	strategy        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*:[a-z0-9][a-z0-9-]*$`)
	placeholder     = regexp.MustCompile(`\{[^{}]*\}`)
)

// readRelease reads spec.frontseat.release of one document of a catalog
// file. Each setting is text, written directly, and is checked as far as
// it can be alone: what it means beside other entities' is for whoever
// resolves them.
func readRelease(file place, ref entity.Ref, node *yaml.Node) (Release, error) {
	mistake := func(line int, format string, a ...any) (Release, error) {
		return Release{}, file.at(line, format, a...)
	}
	if node.Kind != yaml.MappingNode {
		return mistake(node.Line, "spec.frontseat.release is a map of settings: %s", releaseSettings)
	}
	// What is released is a Component, alone or with its group, and a
	// group is a System or a Domain: on any other kind a setting would
	// be read and never used.
	if !slices.Contains([]string{KindDomain, KindSystem, entity.KindComponent}, ref.Kind) {
		return mistake(node.Line, "spec.frontseat.release is said by a Domain, a System or a Component")
	}
	out := Release{Repository: file.repository, File: file.file, Entity: ref, Settings: map[string]string{}}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, said := node.Content[i], node.Content[i+1]
		switch {
		case !releaseKeys[key.Value]:
			return Release{}, &model.Mistake{Repository: file.repository, File: file.file, Line: key.Line, Message: fmt.Sprintf("spec.frontseat.release.%s is no release setting", key.Value), Help: "it takes " + releaseSettings}
		case key.Value == ReleasePrereleaseTag && said.Kind == yaml.ScalarNode && said.ShortTag() == "!!bool":
			// Whether a prerelease is tagged is true or false, as the
			// YAML reader reads them, and is kept as it reads it.
			var tagged bool
			if err := said.Decode(&tagged); err != nil {
				return mistake(said.Line, "spec.frontseat.release.prerelease-tag is true or false")
			}
			out.Settings[key.Value] = strconv.FormatBool(tagged)
			continue
		case key.Value == ReleasePrereleaseTag:
			return mistake(said.Line, "spec.frontseat.release.prerelease-tag is true or false")
		case key.Value == ReleaseHistory:
			history, err := readHistory(file, said)
			if err != nil {
				return Release{}, err
			}
			out.Settings[key.Value], out.History = "", history
			continue
		case said.Kind != yaml.ScalarNode || said.ShortTag() != "!!str":
			return mistake(said.Line, "spec.frontseat.release.%s is text", key.Value)
		}
		value := said.Value
		switch key.Value {
		case ReleaseGrouping:
			if value != GroupingSynced && value != GroupingIndependent {
				return mistake(said.Line, "spec.frontseat.release.grouping must be synced or independent")
			}
		case ReleaseTag:
			if err := Tag(value); err != nil {
				return mistake(said.Line, "spec.frontseat.release.tag %v", err)
			}
		case ReleaseInitial:
			if strings.ContainsAny(value, "-+") {
				return mistake(said.Line, "spec.frontseat.release.initial is numbers as its scheme writes them, and nothing after them")
			}
			if !Numbers(value, []int{1, 2, 3}) {
				return mistake(said.Line, "spec.frontseat.release.initial is no version: it is numbers joined by dots as its scheme writes them, 0.1.0, 0.1 or 1")
			}
		case ReleaseScheme:
			if !slices.Contains(Schemes, value) {
				return mistake(said.Line, "spec.frontseat.release.scheme is one of %s", strings.Join(Schemes, ", "))
			}
		case ReleaseMarker:
			if !markerForm.MatchString(value) {
				return mistake(said.Line, "spec.frontseat.release.marker is a dot, a letter, then letters and digits, as .Final")
			}
		case ReleaseFlavour:
			if !flavourForm.MatchString(value) {
				return mistake(said.Line, "spec.frontseat.release.flavour is a dash, a letter, then letters and digits, as -jre")
			}
		case ReleaseVersioning, ReleaseBranching:
			if !strategy.MatchString(value) {
				return mistake(said.Line, "spec.frontseat.release.%s must be <plugin>:<name>", key.Value)
			}
		case ReleasePrerelease:
			// Read as far as it can be before there is a branch and a
			// commit: what it names is filled, and what it spells of an
			// ordinary branch at an ordinary commit is a prerelease.
			// A branch and a commit may each be written in digits alone,
			// and begin with a zero: a form that makes either a part of
			// its own is no prerelease for those, and is refused for all.
			if _, err := Prerelease(value, "main", "0123abcdef0123abcdef0123abcdef0123abcdef", 1795256100); err != nil {
				return mistake(said.Line, "spec.frontseat.release.prerelease %v", err)
			}
			if _, err := Prerelease(value, "007", "0123456789012345678901234567890123456789", 1795256100); err != nil {
				return mistake(said.Line, "spec.frontseat.release.prerelease %v: a branch or a commit written in digits is a number, which begins with no zero; join it to another part with a dash", err)
			}
		}
		out.Settings[key.Value] = value
	}
	// What one document says of both is held together where it is said;
	// what is inherited is held when a release is planned.
	if initial, said := out.Settings[ReleaseInitial]; said {
		if scheme, says := out.Settings[ReleaseScheme]; says {
			line := lineOf(node, ReleaseInitial)
			if scheme == SchemeCalendar {
				return mistake(line, "spec.frontseat.release.initial is not said under the scheme calendar: its first release is of its year")
			}
			if !Numbers(initial, Widths(scheme)[:1]) {
				return mistake(line, "spec.frontseat.release.initial is no version the scheme %s writes", scheme)
			}
		}
	}
	return out, nil
}

// lineOf is the line a key of a map is said on.
func lineOf(node *yaml.Node, key string) int {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1].Line
		}
	}
	return node.Line
}

// readHistory reads spec.frontseat.release.history: a list of writings,
// each a map of tag, scheme and marker, any left out.
func readHistory(file place, node *yaml.Node) ([]Writing, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, file.at(node.Line, "spec.frontseat.release.history is a list of writings, each of tag, scheme and marker")
	}
	out := []Writing{}
	for _, entry := range node.Content {
		if entry.Kind != yaml.MappingNode {
			return nil, file.at(entry.Line, "spec.frontseat.release.history is a list of writings, each of tag, scheme and marker")
		}
		// A key said twice the reader refuses before this is read.
		var w Writing
		for i := 0; i+1 < len(entry.Content); i += 2 {
			key, said := entry.Content[i], entry.Content[i+1]
			if key.Value != ReleaseTag && key.Value != ReleaseScheme && key.Value != ReleaseMarker {
				return nil, &model.Mistake{Repository: file.repository, File: file.file, Line: key.Line, Message: fmt.Sprintf("spec.frontseat.release.history.%s is no part of a writing", key.Value), Help: "a writing takes marker, scheme and tag"}
			}
			if said.Kind != yaml.ScalarNode || said.ShortTag() != "!!str" {
				return nil, file.at(said.Line, "spec.frontseat.release.history.%s is text", key.Value)
			}
			switch key.Value {
			case ReleaseTag:
				if err := Tag(said.Value); err != nil {
					return nil, file.at(said.Line, "spec.frontseat.release.history.tag %v", err)
				}
				w.Tag = said.Value
			case ReleaseScheme:
				if !slices.Contains(Schemes, said.Value) {
					return nil, file.at(said.Line, "spec.frontseat.release.history.scheme is one of %s", strings.Join(Schemes, ", "))
				}
				w.Scheme = said.Value
			case ReleaseMarker:
				if !markerForm.MatchString(said.Value) {
					return nil, file.at(said.Line, "spec.frontseat.release.history.marker is a dot, a letter, then letters and digits, as .Final")
				}
				w.Marker = said.Value
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// Numbers says whether a text is numbers joined by dots, as many as one
// of the widths, each with no sign and no zero before it, and each
// fitting 64 bits.
func Numbers(text string, widths []int) bool {
	parts := strings.Split(text, ".")
	if !slices.Contains(widths, len(parts)) {
		return false
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') || strings.Trim(part, "0123456789") != "" {
			return false
		}
		if _, err := strconv.ParseUint(part, 10, 64); err != nil {
			return false
		}
	}
	return true
}

// Tag holds a tag pattern to what a tag is spelled from: {version}
// once, and nothing named beside it but {unit}. Whether what it spells
// is a name the version control system takes is that system's to say,
// of the tag itself, when a release is planned.
func Tag(pattern string) error {
	if strings.Count(pattern, "{version}") != 1 {
		return errors.New("must hold {version} once")
	}
	for _, named := range placeholder.FindAllString(pattern, -1) {
		if named != "{version}" && named != "{unit}" {
			return errors.New("names something other than {unit} and {version}, which are all a tag names")
		}
	}
	return nil
}

// branchAtMost is how much of a branch's name a prerelease is spelled
// with.
const branchAtMost = 64

// prereleaseFilled is what a prerelease's form names to be filled.
var prereleaseFilled = []string{"{branch}", "{timestamp}", "{epoch}", "{sha}"}

// Prerelease spells a prerelease, what follows a version's dash, as a
// form says it of a branch and the commit a release is planned at:
//
//   - {branch} is the branch, every character a semantic version does
//     not take in a prerelease made a dash, as far as its sixty-fourth:
//     feat/greet is feat-greet;
//   - {timestamp} is when the commit was made, in UTC, as
//     20261121101500: always as long, so that by its letters is by its
//     time;
//   - {epoch} is the same time in seconds;
//   - {sha} is the commit, as far as its seventh character.
//
// The time is the commit's and never the clock's: a commit has one
// prerelease wherever it is planned. What the form names beside these,
// and what it spells that is no prerelease of a semantic version, is
// refused, by what a form takes and never by what was written.
func Prerelease(form, branch, revision string, committed int64) (string, error) {
	for _, named := range placeholder.FindAllString(form, -1) {
		known := false
		for _, each := range prereleaseFilled {
			known = known || each == named
		}
		if !known {
			return "", fmt.Errorf("names what is not filled: it takes %s", strings.Join(prereleaseFilled, ", "))
		}
	}
	cleaned := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '-' {
			return r
		}
		return '-'
	}, branch)
	// A branch's name may be longer than a tag's may: as far as its
	// sixty-fourth character says which branch well enough, beside a
	// time, and leaves a tag spelled from it one a repository takes.
	if len(cleaned) > branchAtMost {
		cleaned = cleaned[:branchAtMost]
	}
	sha := revision
	if len(sha) > 7 {
		sha = sha[:7]
	}
	spelled := strings.NewReplacer(
		"{branch}", cleaned,
		"{timestamp}", time.Unix(committed, 0).UTC().Format("20060102150405"),
		"{epoch}", strconv.FormatInt(committed, 10),
		"{sha}", sha,
	).Replace(form)
	// A semantic version's own reader says whether it is a prerelease:
	// parts between dots, each letters, digits and dashes, a number
	// with no zero before it, and nothing after a plus.
	version, err := semver.StrictNewVersion("0.0.0-" + spelled)
	if err != nil || version.Prerelease() != spelled || version.Metadata() != "" {
		return "", errors.New("spells what is no prerelease of a semantic version, whose parts are letters, digits and dashes joined by dots, a part of digits alone beginning with no zero")
	}
	return spelled, nil
}
