// Package pattern is the patterns the contracts name files by: what a
// plugin's interests, an action's inputs and a glob through the host are
// written in, in the language the plugin contract says (host.proto). One
// pattern is matched as doublestar matches it, which is what Gazelle
// globs with, once it is held to that language (Spelled); that a pattern
// can exclude, and that the last to match decides, is said here.
package pattern

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

// IsReference reports whether an input of an action is no pattern of
// source but names what another action left: it starts with ":" or
// "//". What follows is read where a workspace's actions are known.
func IsReference(input string) bool {
	return strings.HasPrefix(input, ":") || strings.HasPrefix(input, "//")
}

// allPrefix is how the host carries a pattern that selects beneath a
// directory whose name begins with a dot too (Input.source_all) among
// the source patterns it carries: written before the pattern, it is
// nothing a pattern of the contract's language begins with, since
// Spelled refuses a leading "/". Only All writes it.
const allPrefix = "/all:"

// All is a pattern, as an action's source_all input writes it, carried
// among source patterns: it selects what the pattern selects, and its
// place (Opened) is listed with every directory beneath it whose name
// begins with a dot.
func All(p string) string { return allPrefix + p }

// IsAll returns the pattern All carried, and whether it was carried so;
// any other pattern is itself.
func IsAll(p string) (string, bool) {
	if !strings.HasPrefix(p, allPrefix) {
		return p, false
	}
	return p[len(allPrefix):], true
}

// Escaped is a path written as a pattern that selects it alone: each
// character that stands for more than itself escaped.
func Escaped(at string) string {
	if !strings.ContainsAny(at, `*?[]{}\!`) {
		return at
	}
	var b strings.Builder
	for _, c := range at {
		if strings.ContainsRune(`*?[]{}\!`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// Local reports whether a path stays where it is relative to: it is
// there, it is no full path, and no step of it leads up and out.
func Local(at string) bool {
	return at != "" && !strings.HasPrefix(at, "/") && filepath.IsLocal(filepath.FromSlash(at))
}

// Valid reports whether a pattern is one an action's inputs take: one
// of the contract's language (Spelled), with "!" before it or without,
// of files beneath where it is written.
func Valid(p string) bool {
	plain := strings.TrimPrefix(p, "!")
	return Spelled(plain) && Local(plain)
}

// Spelled reports whether a pattern is written in the language the
// plugin contract says (host.proto): one doublestar reads, with none of
// what the contract leaves out of it, where what doublestar makes of a
// pattern is no rule a reader could write down: an empty part (a "/" at
// either end, or two together), a run of three stars or more, a "/" in
// a class, in braces or escaped, and braces with nothing in them. A
// pattern that is not one selects nothing.
func Spelled(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "//") || strings.Contains(p, "***") || !doublestar.ValidatePattern(p) {
		return false
	}
	class, braces := false, 0
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '\\':
			if i+1 < len(p) && p[i+1] == '/' {
				return false
			}
			i++
		case class:
			if c == '/' {
				return false
			}
			class = c != ']'
		case c == '[':
			class = true
		case c == '{':
			if i+1 < len(p) && p[i+1] == '}' {
				return false
			}
			braces++
		case c == '}' && braces > 0:
			braces--
		case c == '/' && braces > 0:
			return false
		}
	}
	return true
}

// Spelling keeps of patterns those that are Spelled, in their order: as
// a list, they select what they selected, since one that is not selects
// nothing and decides nothing.
// Where every pattern is Spelled, the list itself is returned; where
// there is none, an empty list, never nil.
func Spelling(patterns []string) []string {
	if patterns == nil {
		return []string{}
	}
	for i, p := range patterns {
		if Spelled(strings.TrimPrefix(p, "!")) {
			continue
		}
		kept := append(make([]string, 0, len(patterns)-1), patterns[:i]...)
		for _, p := range patterns[i+1:] {
			if Spelled(strings.TrimPrefix(p, "!")) {
				kept = append(kept, p)
			}
		}
		return kept
	}
	return patterns
}

// Select reports whether patterns select a path. A pattern that starts
// with "!" excludes what it matches, and the last pattern to match
// decides. "*" stands for any run of characters within a name, and "**"
// for any directories, none included.
func Select(patterns []string, p string) bool {
	keep := false
	for _, pattern := range patterns {
		pattern, _ = IsAll(pattern)
		negated := strings.HasPrefix(pattern, "!")
		if matches(strings.TrimPrefix(pattern, "!"), p) {
			keep = !negated
		}
	}
	return keep
}

// SelectAll reports whether patterns select a path beneath a directory
// whose name begins with a dot that no pattern names but by a wildcard
// or within a place All listed: as Select does, of the patterns All
// carried and those that exclude, the rest selecting nothing there.
func SelectAll(patterns []string, p string) bool {
	keep := false
	for _, pattern := range patterns {
		inner, all := IsAll(pattern)
		negated := strings.HasPrefix(inner, "!")
		if !all && !negated {
			continue
		}
		if matches(strings.TrimPrefix(inner, "!"), p) {
			keep = !negated
		}
	}
	return keep
}

// WithinAll is Within, as SelectAll selects.
func WithinAll(directory, file string, patterns []string) bool {
	if directory = path.Clean(directory); directory != "." {
		var inside bool
		file, inside = strings.CutPrefix(file, directory+"/")
		if !inside {
			return false
		}
	}
	return SelectAll(patterns, file)
}

// Selection intersects nested input-set scopes. A generated file must match
// every scope that contains the set accepting it; a sibling cannot reopen a
// path one of those scopes excluded.
type Selection [][]string

// Group selects source within one literal repository-relative directory.
// Patterns are ordered within the group; groups are unioned, so an exclusion
// in one declaration cannot remove an input declared by another. Generated
// retains only this group's explicitly accepting input-set selections.
// Committed is whether what it selects is read as the repository holds it
// at its commit, generated source included as committed, in place of
// what the build generates: what a catalog file names from the
// repository's root, as the repository's own rules read it. Takings say
// how each selection the group was made of takes what it selects, where
// one needs an excerpt or placeholder (ContentOf). Omitted where
// none does, and the group takes everything whole.
type Group struct {
	Directory string
	Patterns  []string
	Generated []Selection
	Committed bool
	Takings   []Taking
}

// Taking describes one selection within its group. Files matching neither
// reduction are given whole. All patterns are relative to the group.
type Taking struct {
	Within       Selection
	Excerpted    []string
	Placeholders []string
}

// Content determines what an action receives at a selected path.
type Content uint8

const (
	Full Content = iota
	Excerpt
	Placeholder
)

// ContentOf keeps the strongest requirement across all matching groups.
// A selection without a reduction always needs the original file.
func ContentOf(groups []Group, file string) Content {
	content := Placeholder
	selected := false
	for _, group := range groups {
		if !group.Accepts(file) {
			continue
		}
		if len(group.Takings) == 0 {
			return Full
		}
		rel := file
		if directory := path.Clean(group.Directory); directory != "." && len(file) > len(directory) && file[len(directory)] == '/' {
			rel = file[len(directory)+1:]
		}
		took := false
		for _, taking := range group.Takings {
			if !taking.Within.Accepts(rel) {
				continue
			}
			took = true
			selected = true
			switch {
			case Select(taking.Excerpted, rel):
				content = Excerpt
			case !Select(taking.Placeholders, rel):
				return Full
			}
		}
		if !took {
			return Full
		}
	}
	if !selected {
		return Full
	}
	return content
}

// AnyReduced reports whether any group uses excerpts or placeholders.
func AnyReduced(groups []Group) bool {
	for _, group := range groups {
		for _, taking := range group.Takings {
			if len(taking.Excerpted)+len(taking.Placeholders) > 0 {
				return true
			}
		}
	}
	return false
}

// Accepts reports whether this group selects a repository-relative file.
func (g Group) Accepts(file string) bool { return Within(g.Directory, file, g.Patterns) }

// Accepts reports whether all the scopes accept a relative path.
func (s Selection) Accepts(file string) bool {
	if len(s) == 0 {
		return false
	}
	for _, scope := range s {
		if !Select(scope, file) {
			return false
		}
	}
	return true
}

// Within matches a repository path beneath a literal directory. A directory
// name never becomes part of a glob, including names containing '[' or '*'.
func Within(directory, file string, patterns []string) bool {
	// One directory, however it is spelled: "app/.", "./app" and "app/"
	// are app, as the snapshot selects by. One that leaves the
	// repository stays as it is, and holds no file of it.
	if directory = path.Clean(directory); directory != "." {
		var inside bool
		file, inside = strings.CutPrefix(file, directory+"/")
		if !inside {
			return false
		}
	}
	return Select(patterns, file)
}

// InputPrefix bounds one positive input by its exact path or a literal
// directory. An empty prefix can match anywhere. Exclusions add no readers.
func InputPrefix(raw string) (prefix string, include bool) {
	p, _ := IsAll(raw)
	if strings.HasPrefix(p, "!") {
		return "", false
	}
	if at, _, ok := names(p); ok && !strings.ContainsRune(at, utf8.RuneError) {
		return at, true
	}
	return directoryPrefix(p), true
}

func directoryPrefix(p string) string {
	// Escapes change spelling. Doublestar decodes malformed bytes as
	// RuneError while prefix lookups compare bytes.
	if strings.Contains(p, `\`) {
		return ""
	}
	base, _ := doublestar.SplitPattern(p)
	if base == "." || base == "/" || strings.ContainsRune(base, utf8.RuneError) {
		return ""
	}
	return base
}

// Under returns the directories a path is, or is beneath, if patterns
// select it, sorted, or says that it may be anywhere: "a/**" selects
// what is beneath a, and a itself. Whoever holds many paths looks at
// those and no others; what it finds there is still to be asked of
// Select, which this is never narrower than. Patterns that select
// nothing are under no directory.
//
// A pattern is under the directories it names before its first "*" or
// other character that stands for more than itself, as doublestar
// splits it. What a pattern leaves out narrows nothing.
func Under(patterns []string) (directories []string, anywhere bool) {
	seen := map[string]bool{}
	for _, pattern := range patterns {
		pattern, _ = IsAll(pattern)
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		base := directoryPrefix(pattern)
		if base == "" {
			return nil, true
		}
		if !seen[base] {
			seen[base] = true
			directories = append(directories, base)
		}
	}
	sort.Strings(directories)
	return directories, false
}

// Literal returns what a pattern names before its first character that
// stands for more than itself ("*", "?", "[", "{"), to the last "/"
// before that, with what is escaped written as itself: the directory
// the pattern selects beneath, ".yarn/patches" of ".yarn/patches/**".
// A pattern with no such character names one path, and is the whole of
// it; one with such a character in its first part names nothing, "".
func Literal(p string) string {
	written, slash, plain := literalOf(p)
	switch {
	case plain:
		return written
	case slash < 0:
		return ""
	}
	return written[:slash]
}

// Directory is the directory a pattern selects beneath, "." where it may
// select anything: what it names before its first character that stands
// for more than itself (Literal), all: and ! taken off, cleaned, or the
// whole of it where it names one path.
func Directory(p string) string {
	p, _ = IsAll(strings.TrimPrefix(p, "!"))
	literal := Literal(p)
	if literal == "" {
		return "."
	}
	return path.Clean(literal)
}

// literalOf is what a pattern names before its first character that
// stands for more than itself, with what is escaped written as itself,
// where the last "/" of that is (-1 where there is none), and whether
// there is no such character, so that it names one path, the whole of
// what was written.
func literalOf(p string) (written string, slash int, plain bool) {
	out := make([]byte, 0, len(p))
	slash = -1
	for i := 0; i < len(p); i++ {
		switch c := p[i]; c {
		case '\\':
			if i+1 < len(p) {
				i++
				out = append(out, p[i])
			}
			continue
		case '*', '?', '[', '{':
			return string(out), slash, false
		case '/':
			slash = len(out)
		}
		out = append(out, p[i])
	}
	return string(out), slash, true
}

// Hidden reports whether a path has a part whose name begins with a dot
// (".yarn", ".cargo"), "." and ".." aside: what a listing of a
// repository passes over, where the part is a directory.
func Hidden(at string) bool {
	for at != "" {
		var part string
		part, at, _ = strings.Cut(at, "/")
		if len(part) > 1 && part[0] == '.' && part != ".." {
			return true
		}
	}
	return false
}

// Closed reports whether a path is, or is beneath, a place no run
// lists, reads or writes whatever names it: a repository's version
// control (".git", a directory or a worktree's or a submodule's file),
// which holds what was never committed and may hold a credential, and
// the host's own places in an action's root (".frontseat"), where
// nothing of the repository may land. A name is compared in any case,
// as a file system that does not tell cases apart finds ".GIT" at
// ".git".
func Closed(at string) bool {
	for at != "" {
		var part string
		part, at, _ = strings.Cut(at, "/")
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".frontseat") {
			return true
		}
	}
	return false
}

// Opened returns, sorted and each once, the paths beneath which patterns
// written from a directory select what a listing of the repository
// passes over: where a pattern's literal part (Literal), from the
// directory, is a directory whose name begins with a dot, or beneath
// one, or such a file, as ".yarn/patches/**", "\\.yarn/patches/**" and
// ".cargo/config.toml" are, and is not Closed. What is beneath each is
// selected as a listing selects, but for that: a directory beneath it
// whose name begins with a dot is passed over still.
// "**/.cargo/config.toml" names nothing literally, and opens nothing. A
// pattern that excludes opens nothing.
//
// A pattern All carried opens its literal part, from the directory,
// whatever it is named, and is said as All says it (Place): what is
// beneath it is listed with every directory whose name begins with a
// dot, at any depth, so that ".c*/a.json" and "static" (of "all:static")
// select there what the go command embeds.
func Opened(directory string, patterns []string) []string {
	asked := Hidden(directory)
	for _, p := range patterns {
		_, all := IsAll(p)
		asked = asked || all || !strings.HasPrefix(p, "!") && dotted(p)
	}
	if !asked {
		return nil
	}
	var out []string
	for _, p := range patterns {
		inner, all := IsAll(p)
		if strings.HasPrefix(inner, "!") || !Spelled(inner) {
			continue
		}
		// The repository's root, however it was written ("" or ".").
		at := path.Clean(path.Join(directory, Literal(inner)))
		switch {
		case Closed(at) || at != "." && !Local(at):
		case all:
			out = append(out, All(at))
		case Hidden(at):
			out = append(out, at)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// Place returns a path Opened returned, and whether it is one All's
// pattern opened: listed with every directory beneath it whose name
// begins with a dot.
func Place(at string) (string, bool) { return IsAll(at) }

// dotted reports whether a pattern may name a part that begins with a
// dot, written as itself or escaped (".yarn", "\\.yarn"): what Opened
// looks at further, so that a pattern that cannot is passed by without
// anything made of it.
func dotted(p string) bool {
	return strings.HasPrefix(p, ".") || strings.HasPrefix(p, `\.`) || strings.Contains(p, "/.") || strings.Contains(p, `/\.`)
}

// Reaches reports whether what a run lists of a place it opened
// (Opened) holds a path: the place itself, what is beneath it with no
// directory whose name begins with a dot between (with any, where All's
// pattern opened it, but what is Closed), or, where the path is a
// directory, one that holds the place.
func Reaches(at, name string, isDir bool) bool {
	at, all := Place(at)
	if name == at || isDir && strings.HasPrefix(at, name+"/") {
		return true
	}
	rest, beneath := strings.CutPrefix(name, at+"/")
	if at == "." {
		rest, beneath = name, true
	}
	if !beneath {
		return false
	}
	if all {
		return !Closed(rest)
	}
	if isDir {
		return !Hidden(rest)
	}
	return !Hidden(path.Dir(rest))
}

// Excludes reports whether patterns select nothing beneath a directory
// (relative to where they are written), whatever it comes to hold: the
// last of them that may select a path beneath it leaves out the whole of
// it or of a directory above it ("!inner/**"), or none may select one.
// A pattern that is not Spelled selects nothing and decides nothing.
func Excludes(patterns []string, directory string) bool {
	for i := len(patterns) - 1; i >= 0; i-- {
		inner, _ := IsAll(patterns[i])
		p, excluding := strings.CutPrefix(inner, "!")
		if !Spelled(p) {
			continue
		}
		if excluding {
			// A later positive pattern that could reach this directory
			// would already have returned false.
			if p == "**" {
				return true
			}
			if above, whole := strings.CutSuffix(p, "/**"); whole {
				if at, _, plain := literalOf(above); plain && (directory == at || strings.HasPrefix(directory, at+"/")) {
					return true
				}
			}
			continue
		}
		if mayReach(p, directory) {
			return false
		}
	}
	return true
}

// mayReach reports whether a Spelled pattern may match a path beneath a
// directory: one that begins with the directory's parts and has one more
// at least. Each part of the pattern is matched with the part of the
// directory it would meet, as doublestar matches it; "**" meets any.
func mayReach(p, directory string) bool {
	parts, at := strings.Split(p, "/"), strings.Split(directory, "/")
	for i, part := range parts {
		switch {
		case part == "**", i >= len(at):
			return true
		}
		if !matches(part, at[i]) {
			return false
		}
	}
	return false
}

// matches reports whether one pattern, with no "!" before it, matches a
// path, as doublestar's Match does where it returns no error: a pattern
// doublestar refuses matches nothing. Whether a pattern is one doublestar
// reads is asked once (validOnce), and a valid one is matched without
// being validated again, which Match does each time a path does not
// match, almost every path of a repository given whole: what it says is
// the same, since Match differs from MatchUnvalidated only by validating.
func matches(pattern, name string) bool {
	if validOnce(pattern) {
		return doublestar.MatchUnvalidated(pattern, name)
	}
	matched, err := doublestar.Match(pattern, name)
	return err == nil && matched
}

// validated is whether each pattern asked of matches is one doublestar
// reads, by the pattern, and remembered how many are kept: patterns are
// what plugins and the host write of a workspace, and a daemon that
// meets more than validatedAtMost validates the rest each time, as
// Match does.
var (
	validated       sync.Map
	validatedKept   atomic.Int64
	validatedAtMost = int64(1 << 16)
)

// validOnce reports whether doublestar reads a pattern, validating it
// once for the process.
func validOnce(pattern string) bool {
	if valid, known := validated.Load(pattern); known {
		return valid.(bool)
	}
	valid := doublestar.ValidatePattern(pattern)
	if validatedKept.Load() < validatedAtMost {
		if _, had := validated.LoadOrStore(pattern, valid); !had {
			validatedKept.Add(1)
		}
	}
	return valid
}
