package pattern

import "testing"

func TestAPatternSelectsPaths(t *testing.T) {
	cases := []struct {
		patterns []string
		path     string
		want     bool
	}{
		{[]string{"go.mod"}, "go.mod", true},
		{[]string{"go.mod"}, "a/go.mod", false},
		{[]string{"**/go.mod"}, "go.mod", true},
		{[]string{"**/go.mod"}, "a/b/go.mod", true},
		{[]string{"**/*.go"}, "a/b/main.go", true},
		{[]string{"**/*.go"}, "a/b/main.rs", false},
		{[]string{"src/**/*.go"}, "src/a/b/main.go", true},
		{[]string{"src/**/*.go"}, "lib/a/main.go", false},
		{[]string{"**/*.go", "!**/testdata/**"}, "a/testdata/x/main.go", false},
		{[]string{"**/*.go", "!**/testdata/**"}, "a/main.go", true},
	}
	for _, c := range cases {
		if got := Select(c.patterns, c.path); got != c.want {
			t.Errorf("Select(%v, %q) = %v, want %v", c.patterns, c.path, got, c.want)
		}
	}
}

// An input that starts with ":" or "//" names what another action left;
// anything else is a pattern, an input set or an exclusion.
func TestAReferenceIsToldFromAPattern(t *testing.T) {
	for input, is := range map[string]bool{":x": true, ":": true, "//a:x": true, "//": true, "x": false, "=x": false, "!x": false, "a:b": false, "/x": false, "": false} {
		if IsReference(input) != is {
			t.Errorf("IsReference(%q) = %v", input, !is)
		}
	}
}

// What the contract's language spells of no patterns is an empty list,
// as it is of patterns none of which it spells: a list, never nil.
func TestTheSpellingOfNoPatternsIsAnEmptyList(t *testing.T) {
	for _, patterns := range [][]string{nil, {}, {"a/[b"}} {
		if got := Spelling(patterns); got == nil || len(got) != 0 {
			t.Errorf("the spelling of %q is %#v, want an empty list", patterns, got)
		}
	}
	if got := Spelling([]string{"**/*.go"}); len(got) != 1 {
		t.Errorf("the spelling of a pattern it spells is %#v", got)
	}
}

// What only the host carries of an action's source_all input is no
// pattern a plugin writes: a plugin's glob that names it is read without
// it, and lists nothing beneath a directory whose name begins with a dot
// that way. The control is the same pattern as a plugin writes it.
func TestAPluginWritesNoPatternOfEveryFile(t *testing.T) {
	if got := Spelling([]string{All("**"), "**"}); len(got) != 1 || got[0] != "**" {
		t.Errorf("a plugin's patterns are read as %q, want the one it can write", got)
	}
	if Valid(All("**")) {
		t.Errorf("%q is taken for a pattern of an action's inputs", All("**"))
	}
	if !Valid("**") {
		t.Error("the control: ** is no pattern")
	}
}
