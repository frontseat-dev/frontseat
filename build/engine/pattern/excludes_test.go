package pattern_test

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// Patterns exclude a directory where they select nothing beneath it,
// whatever it comes to hold: the last of them that may select a path
// beneath it leaves it out whole ("!inner/**", or a directory above it).
// Each case is held to what Select makes of paths beneath the directory
// too, where it says one is selected.
func TestPatternsThatExcludeADirectorySelectNothingBeneathIt(t *testing.T) {
	for name, c := range map[string]struct {
		patterns []string
		excludes bool
		// selected is a path beneath inner they select, where they do.
		selected string
	}{
		"everything":                              {[]string{"**"}, false, "inner/go.mod"},
		"everything but it":                       {[]string{"**", "!inner/**"}, true, ""},
		"everything but a directory above it":     {[]string{"**", "!a/**"}, true, ""},
		"everything but it, then all of it again": {[]string{"**", "!inner/**", "inner/**"}, false, "inner/go.mod"},
		"everything but it, then its files":       {[]string{"**", "!inner/**", "**/*.go"}, false, "inner/main.go"},
		"everything but it, then the top's files": {[]string{"**", "!inner/**", "*.go"}, true, ""},
		"everything but its top":                  {[]string{"**", "!inner/*"}, false, "inner/pkg/main.go"},
		"everything but its files":                {[]string{"**", "!inner/**/*.go"}, false, "inner/go.mod"},
		"the files at the top":                    {[]string{"*.go", "go.mod"}, true, ""},
		"a file of it named":                      {[]string{"go.mod", "inner/go.mod"}, false, "inner/go.mod"},
		"a sibling":                               {[]string{"other/**", "inner2/**"}, true, ""},
		"a pattern of its name":                   {[]string{"inn*/**"}, false, "inner/go.mod"},
		"a pattern of another name":               {[]string{"out*/**"}, true, ""},
		"what is not spelled":                     {[]string{"inner//x"}, true, ""},
		"none":                                    {nil, true, ""},
	} {
		directory := "inner"
		if name == "everything but a directory above it" {
			directory = "a/inner"
		}
		if got := pattern.Excludes(c.patterns, directory); got != c.excludes {
			t.Errorf("%s: %v excludes %s: %v, want %v", name, c.patterns, directory, got, c.excludes)
		}
		for _, beneath := range []string{directory + "/go.mod", directory + "/main.go", directory + "/pkg/main.go"} {
			if c.excludes && pattern.Select(c.patterns, beneath) {
				t.Errorf("%s: %v selects %s, beneath what it is said to exclude", name, c.patterns, beneath)
			}
		}
		if c.selected != "" && !pattern.Select(c.patterns, c.selected) {
			t.Errorf("%s: %v does not select %s, which the case says it does", name, c.patterns, c.selected)
		}
	}
}
