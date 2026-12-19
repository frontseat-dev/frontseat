package pattern

import (
	"testing"

	"github.com/bmatcuk/doublestar/v4"
)

// A pattern matches what doublestar's Match says it matches, whether
// doublestar reads it or refuses it, the first time it is asked and
// after, and so where a process has remembered as many patterns as it
// keeps and validates the rest each time. The control is Match itself,
// asked of each pattern and path.
func TestAPatternValidatedOnceMatchesWhatMatchSays(t *testing.T) {
	patterns := []string{"**", "a/**", "*.go", "**/*.go", "a/{b,c}/*", "a\\*b", "c[d]", "[!a]*", "a[", "a/{b", "z/{w", "{a,b", "a/[", "\\", "a/**/b", "", "�", "a/\xff"}
	paths := []string{"", "a", "a/b", "a/b/c", "a/c/d", "x.go", "a/x.go", "a*b", "aXb", "cd", "b", "a[", "a/{b", "{a,b", "\\", "\xff", "a/\xff", "�"}
	held := func(name string) {
		for _, p := range patterns {
			for _, at := range paths {
				matched, err := doublestar.Match(p, at)
				if got, want := matches(p, at), err == nil && matched; got != want {
					t.Errorf("%s: %q of %q matches %v; Match says %v (%v)", name, at, p, got, matched, err)
				}
			}
		}
	}
	held("asked first")
	held("asked again")
	was := validatedAtMost
	t.Cleanup(func() { validatedAtMost = was })
	validatedAtMost = 0
	validated.Clear()
	validatedKept.Store(0)
	held("kept no more")
	if validatedKept.Load() != 0 {
		t.Errorf("%d patterns were kept beyond the most", validatedKept.Load())
	}
}
