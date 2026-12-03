package plan

import (
	"maps"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// What actions open beneath a directory whose name begins with a dot is
// said by the repository of each place: what their own sources open, in
// theirs; what they are handed of another project opens, in that
// project's repository, from its root; and each file above their
// project they name that is beneath such a directory. The controls:
// what names no such place, and what is in a repository's version
// control or the host's own place, open nothing.
func TestWhatActionsOpenIsSaidByTheRepositoryOfEachPlace(t *testing.T) {
	got := Opened([]Action{{
		Repository:     "app",
		Sources:        []pattern.Group{{Directory: "web", Patterns: []string{".yarn/patches/**", "**"}}},
		Handed:         []Handed{{Repository: "lib", Root: "crates/greet", Patterns: []string{".cargo/config.toml", "src/**"}}, {Repository: "lib", Root: "crates/other", Patterns: []string{"**", ".git/**"}}},
		WorkspaceFiles: []string{".npmrc", "package.json", ".git/config", ".frontseat/home/.npmrc"},
	}})
	want := map[string][]string{"app": {"web/.yarn/patches", ".npmrc"}, "lib": {"crates/greet/.cargo/config.toml"}}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("actions open %q, want %q", got, want)
	}
}
