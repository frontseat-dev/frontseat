package pattern

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
)

// A Selector selects exactly what Select selects, whatever the patterns:
// places named and left out, as an action given the whole repository is
// given them, one after another and among globs that decide after them,
// escaped names, names doublestar reads otherwise than as a name, and
// every case the Rust plugin testkit holds the host to.
func TestASelectorSelectsWhatSelectSelects(t *testing.T) {
	patterns := [][]string{
		{"**", "!.frontseat/**", "!.frontseat", "!cli/_compiled", "!cli/_compiled/**", "!cli/a/b", "!cli/a/b/**"},
		{"**", "!cli/_compiled/**", "cli/_compiled/keep.go", "!cli/x"},
		{"cli/**", "!cli/**/*_test.go", "cli/a/**", "!cli/a/b"},
		{"a", "a/**", "!a/b", "**/*.go", "!a/b/**"},
		{"**", "!a\\*b", "!a\\*b/**", "!c[d]", "!e/./f", "!g/../h", "!./i", "!j//k", "!l/", "!/m"},
		{"!a/**", "a/b"},
		{"\uFFFD", "!a/\uFFFD/**", "a/\uFFFD"},
		{"**", "!a[", "a/b[c", "!z/{w"},
		{"*.go", "!x.go", "!y.go", "z/**", "!z/w/**", "!z/w"},
		{"/all:**", "!/all:a/**", "/all:a/b/**"},
		{},
	}
	paths := []string{"", "a", "a/", "a/b", "a/b/", "a/b/c", "a/bc", "ab", "a//b", "x.go", "y.go", "w.go", "z", "z/w", "z/w/v", "z/v",
		".frontseat", ".frontseat/home/f", ".frontseatx", "cli", "cli/_compiled", "cli/_compiled/keep.go", "cli/_compiled/x/y", "cli/_compiledx",
		"cli/a/b", "cli/a/b/c_test.go", "cli/a/c_test.go", "cli/a/b2", "cli/x", "a*b", "a*b/c", "aXb", "cd", "c[d]", "e/./f", "e/f", "g/../h", "h",
		"./i", "i", "j//k", "j/k", "l", "l/", "m", "/m", "é/ü", "\xff", "a/\xff", "\uFFFD"}
	// Each list as it is, and with as many places named beside it as make
	// the selector look paths up, before it and after it.
	var named []string
	for i := range looksUp {
		named = append(named, fmt.Sprintf("!zz/%d", i), fmt.Sprintf("!a/b/%d/**", i))
	}
	for _, each := range patterns {
		for _, list := range [][]string{each, append(append([]string{}, named...), each...), append(append([]string{}, each...), named...)} {
			selector := NewSelector(list)
			for _, p := range paths {
				if got, want := selector.Select(p), Select(list, p); got != want {
					t.Errorf("%q of %q: the selector selects %v, Select %v", p, list, got, want)
				}
			}
		}
	}
	if NewSelector(append([]string{"**"}, named...)).steps == nil {
		t.Error("as many places named as make it worth it are not looked up")
	}
	// The testkit's cases, of Select.
	raw, err := testmodule.Read("sdk/plugin-test/testdata/select.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Patterns []string `json:"patterns"`
		Path     string   `json:"path"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		for _, list := range [][]string{c.Patterns, append(append([]string{}, named...), c.Patterns...), append(append([]string{}, c.Patterns...), named...)} {
			if got, want := NewSelector(list).Select(c.Path), Select(list, c.Path); got != want {
				t.Errorf("case %d, %q of %q: the selector selects %v, Select %v", i, c.Path, list, got, want)
			}
		}
	}
	if len(cases) == 0 {
		t.Fatal("the testkit holds no case")
	}
}
