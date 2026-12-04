package source_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// A run passes over what is beneath a directory whose name begins with a
// dot, and selects there only what a pattern names by its literal part:
// ".yarn/patches/**" selects the patches, "**/*.patch" does not, and a
// directory whose name begins with a dot beneath what is named is passed
// over still. What an action's source_all input selects is all of it,
// at any depth, whether a part or a wildcard names it (".c*/*.json"),
// but what is closed, and a source pattern after it excludes from it. The plugin testkit (sdk/plugin-test) selects as a run does,
// by the same table (testdata/listed.json, its
// `selects_as_a_run_lists_every_case_of_the_shared_table`), each case its
// own control.
func TestARunSelectsBeneathADotDirectoryOnlyWhatAPatternNamesThere(t *testing.T) {
	raw, err := testmodule.Read("sdk/plugin-test/testdata/listed.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Files []string `json:"files"`
		Cases []struct {
			Directory string   `json:"directory"`
			All       []string `json:"all"`
			Patterns  []string `json:"patterns"`
			Selected  []string `json:"selected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 {
		t.Fatal("the table holds no case")
	}
	repository := t.TempDir()
	for _, file := range table.Files {
		write(t, filepath.Join(repository, filepath.FromSlash(file)), file)
	}
	for _, c := range table.Cases {
		// A run of its own for each, so that what one case listed is no
		// part of another's.
		run := taken(t, source.Tree{Root: repository, Paths: map[string]string{"": "."}})
		// What an action's source_all inputs select, before its source
		// inputs, which may exclude from them.
		patterns := make([]string, 0, len(c.All)+len(c.Patterns))
		for _, all := range c.All {
			patterns = append(patterns, pattern.All(all))
		}
		patterns = append(patterns, c.Patterns...)
		got, err := run.Within(t.Context(), "", c.Directory, patterns)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			got = []string{}
		}
		if !slices.Equal(got, c.Selected) {
			t.Errorf("%q beneath %q selects %q, the table says %q", patterns, c.Directory, got, c.Selected)
		}
		if c.Directory == "" {
			globbed, err := run.Glob(t.Context(), "", patterns)
			if err != nil {
				t.Fatal(err)
			}
			if globbed == nil {
				globbed = []string{}
			}
			if !slices.Equal(globbed, c.Selected) {
				t.Errorf("%q globs %q, the table says %q", patterns, globbed, c.Selected)
			}
		}
	}
}

// What a run selected beneath a directory whose name begins with a dot
// is waited on as what it listed is: a patch made there, or one changed,
// is answered. A file beneath a directory beside, which no pattern
// named, is not: the control.
func TestWhatARunSelectedBeneathADotDirectoryIsWaitedOn(t *testing.T) {
	for name, tc := range map[string]struct {
		written string
		want    []string
	}{
		"a patch changed":                       {".yarn/patches/a.patch", []string{".yarn/patches/a.patch"}},
		"a patch made":                          {".yarn/patches/b.patch", []string{".yarn/patches/b.patch"}},
		"the control: a file beside, not named": {".yarn/cache/c.zip", nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range []string{"package.json", ".yarn/patches/a.patch", ".yarn/cache/c.zip"} {
				write(t, filepath.Join(root, filepath.FromSlash(file)), "as it was")
			}
			time.Sleep(50 * time.Millisecond)
			run, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"": "."}})
			if err != nil {
				t.Fatal(err)
			}
			selected, err := run.Within(t.Context(), "", "", []string{".yarn/patches/**"})
			if err != nil || !slices.Equal(selected, []string{".yarn/patches/a.patch"}) {
				t.Fatalf("the run selected %q (%v)", selected, err)
			}
			looks := run.Looks()
			write(t, filepath.Join(root, filepath.FromSlash(tc.written)), "as it is now")
			answers(t, tc.written+" written", looks, map[bool]time.Duration{true: 500 * time.Millisecond, false: 5 * time.Second}[tc.want == nil], tc.want)
		})
	}
}
