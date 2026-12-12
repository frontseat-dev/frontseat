package pattern

import (
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

// Selector is patterns made ready to be asked of many paths: it selects
// exactly what Select selects of each. A pattern that names one path
// (a/b), or everything beneath one and the path itself (a/b/**), as an
// action given the whole repository is given a place an action leaves,
// is looked up and not matched; and a run of such patterns one after
// another that all select, or all exclude, is looked up at once, since
// which of them matched last decides nothing. So a path is asked of a
// thousand places left out by as many lookups as it has directories.
// Patterns that name fewer paths than are worth a lookup (looksUp) are
// matched as Select matches them, and made ready at no cost.
type Selector struct {
	patterns []string
	steps    []step
}

// looksUp is how many patterns that name paths make it worth looking
// paths up, and not matching each pattern.
const looksUp = 8

// step is one pattern doublestar matches (glob), checked once where it
// is valid, or a run of patterns that each name a path (exact) or a path
// and everything beneath it (under), which select, or exclude where
// negated.
type step struct {
	negated      bool
	glob         string
	valid        bool
	looked       bool
	exact, under map[string]bool
}

// NewSelector makes patterns ready to be asked of many paths.
func NewSelector(patterns []string) Selector {
	s := Selector{patterns: patterns}
	named := 0
	for _, pattern := range patterns {
		pattern, _ = IsAll(pattern)
		if _, _, is := names(strings.TrimPrefix(pattern, "!")); is {
			named++
		}
	}
	if named < looksUp {
		return s
	}
	s.steps = make([]step, 0, len(patterns)-named+1)
	for _, pattern := range patterns {
		pattern, _ = IsAll(pattern)
		negated := strings.HasPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "!")
		at, beneath, named := names(pattern)
		if !named {
			s.steps = append(s.steps, step{negated: negated, glob: pattern, valid: doublestar.ValidatePattern(pattern)})
			continue
		}
		if n := len(s.steps); n == 0 || !s.steps[n-1].looked || s.steps[n-1].negated != negated {
			s.steps = append(s.steps, step{negated: negated, looked: true, exact: map[string]bool{}, under: map[string]bool{}})
		}
		last := &s.steps[len(s.steps)-1]
		if beneath {
			last.under[at] = true
		} else {
			last.exact[at] = true
		}
	}
	return s
}

// names says whether a pattern names a path (at) and nothing else, or
// that path and everything beneath it (beneath): one of parts that are
// each a name, with nothing doublestar reads as more than itself.
func names(pattern string) (at string, beneath, named bool) {
	at, beneath = strings.CutSuffix(pattern, "/**")
	if at == "" || strings.ContainsAny(at, `*?[]{}\`) || !utf8.ValidString(at) {
		return "", false, false
	}
	for part := range strings.SplitSeq(at, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false, false
		}
	}
	return at, beneath, true
}

// Select reports whether the patterns select a path, as Select does.
func (s Selector) Select(p string) bool {
	// A path that is no UTF-8 is matched as doublestar reads it, a rune
	// at a time, and never looked up by its bytes.
	if s.steps == nil || !utf8.ValidString(p) {
		return Select(s.patterns, p)
	}
	keep := false
	for i := range s.steps {
		if s.steps[i].matches(p) {
			keep = !s.steps[i].negated
		}
	}
	return keep
}

// matches reports whether a step matches a path.
func (st *step) matches(p string) bool {
	if !st.looked {
		if st.valid {
			return doublestar.MatchUnvalidated(st.glob, p)
		}
		matched, err := doublestar.Match(st.glob, p)
		return err == nil && matched
	}
	if st.exact[p] || st.under[p] {
		return true
	}
	if len(st.under) == 0 {
		return false
	}
	for i := range len(p) {
		if p[i] == '/' && st.under[p[:i]] {
			return true
		}
	}
	return false
}
