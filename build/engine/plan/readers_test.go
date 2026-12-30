package plan

import (
	"maps"
	"strconv"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

func TestInputIndexAgreesWithScanningDefinitions(t *testing.T) {
	actions := []Action{
		{Repository: "app", Sources: []pattern.Group{{Patterns: []string{"\ufffd/**"}}}},
		{Repository: "app", Sources: []pattern.Group{{Directory: "./pkg/.", Patterns: []string{"**/*.go", "!vendor/**", "vendor/kept.go"}}}},
		{Repository: "app", Sources: []pattern.Group{{Patterns: []string{"pkg/**", "!pkg/skip/**"}}, {Directory: "extra", Patterns: []string{"a/**"}}}},
		{Repository: "app", WorkspaceFiles: []string{"./root.cfg", "dir/../config/one"}},
		{Repository: "app", Handed: []Handed{{Repository: "other", Root: "./pkg", Patterns: []string{"src/**", "!src/skip.go"}}}},
		{Repository: "app", Sources: []pattern.Group{{Directory: "pkg[1]", Patterns: []string{"**"}}}},
		{Repository: "app", Sources: []pattern.Group{{Patterns: []string{"**"}}}},
		{Repository: "other", Sources: []pattern.Group{{Patterns: []string{"**/*.go"}}}},
		{Repository: "app", Sources: []pattern.Group{{Patterns: []string{"!**"}}}},
	}
	index := IndexInputs(actions)
	check := func(files Changes) {
		t.Helper()
		want := map[int]bool{}
		for i, a := range actions {
			if files.Reads(a) {
				want[i] = true
			}
		}
		if got := index.Readers(actions, files); !maps.Equal(got, want) {
			t.Fatalf("%v: readers %v, scan %v", files, got, want)
		}
	}
	for _, repo := range []string{"app", "other", "outside"} {
		for _, name := range []string{"\xff/a.go", "pkg", "pkg/a.go", "pkg/vendor/a.go", "pkg/vendor/kept.go", "pkg/skip/x", "pkg[1]/file", "root.cfg", "config/one", "extra/a", "extra/a/file", "pkg/src", "pkg/src/x.go", "pkg/src/skip.go", ".hidden/a", "pkg2/other.go"} {
			check(Changes{repo: {name}})
		}
	}
	check(Changes{"app": {"pkg/vendor/ignored.go", "pkg/vendor/kept.go", "root.cfg"}, "other": {"pkg/src/x.go"}})
	check(nil)
}

func TestContentEditsSkipOnlyPlaceholderReaders(t *testing.T) {
	all := []string{"**"}
	placeholder := pattern.Group{Patterns: all, Takings: []pattern.Taking{{Within: pattern.Selection{all}, Placeholders: all}}}
	excerpt := pattern.Group{Patterns: all, Takings: []pattern.Taking{{Within: pattern.Selection{all}, Excerpted: all}}}
	actions := []Action{
		{Sources: []pattern.Group{placeholder}},
		{Sources: []pattern.Group{placeholder, {Patterns: all}}},
		{Sources: []pattern.Group{placeholder, excerpt}},
		{Sources: []pattern.Group{placeholder}, WorkspaceFiles: []string{"file"}},
		{Sources: []pattern.Group{placeholder}, Handed: []Handed{{Patterns: all}}},
	}
	files := Changes{"": {"file"}}
	if !Selects(actions[0], "", files[""]) {
		t.Fatal("placeholder still requires the path")
	}
	if got := IndexInputs(actions).Readers(actions, files); !maps.Equal(got, map[int]bool{1: true, 2: true, 3: true, 4: true}) {
		t.Fatalf("content readers %v", got)
	}
}

func BenchmarkActionReaders(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		actions := make([]Action, n)
		for i := range actions {
			actions[i].Sources = []pattern.Group{{Directory: "m" + strconv.Itoa(i), Patterns: []string{"**/*.go"}}}
		}
		files := Changes{"": {"m0/code.go"}}
		index := IndexInputs(actions)
		b.Run("index/"+strconv.Itoa(n), func(b *testing.B) {
			for b.Loop() {
				if got := index.Readers(actions, files); len(got) != 1 || !got[0] {
					b.Fatal(got)
				}
			}
		})
		b.Run("scan/"+strconv.Itoa(n), func(b *testing.B) {
			for b.Loop() {
				matches := 0
				for _, action := range actions {
					if files.Reads(action) {
						matches++
					}
				}
				if matches != 1 {
					b.Fatal(matches)
				}
			}
		})
	}
}

func TestSelectionReadersMapEditsToTheCurrentSchedule(t *testing.T) {
	a, b := model.Label{Name: "a"}, model.Label{Name: "b"}
	checked, err := NewCheckedActions([]Action{{Label: a, WorkspaceFiles: []string{"a.cfg"}}, {Label: b, WorkspaceFiles: []string{"b.cfg"}}})
	if err != nil {
		t.Fatal(err)
	}
	first, second := checked.Selection(), checked.Selection()
	selectB := func(label model.Label) (int, bool) { return 0, label == b }
	if got := first.Readers(Changes{"": {"a.cfg"}}, selectB, ReaderChecks{}); len(got) != 0 {
		t.Fatal(got)
	}
	original := first.Inputs().index
	reverse := func(label model.Label) (int, bool) {
		if label == a {
			return 1, true
		}
		return 0, true
	}
	if got := second.Readers(Changes{"": {"a.cfg"}}, reverse, ReaderChecks{}); len(got) != 1 || !got[1] {
		t.Fatal(got)
	}
	if got := second.Readers(Changes{"": {"b.cfg"}}, selectB, ReaderChecks{}); len(got) != 1 || !got[0] {
		t.Fatal(got)
	}
	if original == nil || original != second.Inputs().index {
		t.Fatal("index rebuilt")
	}
}

// Count candidates before the final matcher. Reading the correct file
// must not require consulting every sibling in the same project.
func TestReaderIndexNarrowsSharedDirectories(t *testing.T) {
	actions := []Action{
		{Sources: []pattern.Group{{Directory: "app", Patterns: []string{"src/a.go"}}}},
		{Sources: []pattern.Group{{Directory: "app", Patterns: []string{"src/b.go"}}}},
		{Sources: []pattern.Group{{Directory: "app", Patterns: []string{"src/**/*.go", "!src/a.go"}}}},
		{Sources: []pattern.Group{{Directory: "app", Patterns: []string{"docs/**"}}}},
		{Handed: []Handed{{Root: "app", Patterns: []string{"lib/**"}}}},
		{Handed: []Handed{{Root: "app", Patterns: []string{"src/**"}}}},
		{Sources: []pattern.Group{{Patterns: []string{"go.mod"}}}},
		{Sources: []pattern.Group{{Directory: "app", Patterns: []string{"**/*.go"}}}},
	}
	index := IndexInputs(actions)
	candidates := map[int]bool{}
	got := index.readers(declarations{roots: actions}, Changes{"": {"app/src/a.go"}}, func(i int) (int, bool) { candidates[i] = true; return i, true }, ReaderChecks{})
	if !maps.Equal(got, map[int]bool{0: true, 5: true, 7: true}) {
		t.Fatal("readers", got)
	}
	if !maps.Equal(candidates, map[int]bool{0: true, 2: true, 5: true, 7: true}) {
		t.Fatal("candidates", candidates)
	}
}

func BenchmarkSharedDirectoryReaders(b *testing.B) {
	actions := make([]Action, 1000)
	for i := range actions {
		actions[i].Sources = []pattern.Group{{Directory: "app", Patterns: []string{"src/" + strconv.Itoa(i) + ".go"}}}
	}
	files := Changes{"": {"app/src/0.go"}}
	for _, mode := range []string{"first", "repeat"} {
		b.Run(mode, func(b *testing.B) {
			index := IndexInputs(actions)
			b.ReportAllocs()
			for b.Loop() {
				if mode == "first" {
					index = IndexInputs(actions)
				}
				if got := index.Readers(actions, files); len(got) != 1 || !got[0] {
					b.Fatal(got)
				}
			}
		})
	}
}

func TestInputIndexNestedBoundsMatchFullSelection(t *testing.T) {
	const dir = "project[0]"
	var actions []Action
	for _, patterns := range [][]string{
		{"file"}, {pattern.All(".hidden")}, {"src/**"}, {"src/*.go", "!src/b.go", "src/b.go"},
		{"!src/**"}, {"src/{a,b}.go"}, {"*/a.go"}, {"src/**/a.go"},
		{"lib/x", "**/*.go"}, {"lib/**", "lib/nested/**"}, {`src/\*.go`},
		{"src/\ufffd"}, {"\ufffd/file"}, {"src/*", "!**"},
	} {
		actions = append(actions, Action{Repository: "app", Sources: []pattern.Group{{Directory: "./" + dir + "/.", Patterns: patterns}}},
			Action{Repository: "app", Handed: []Handed{{Repository: "lib", Root: dir, Patterns: patterns}}})
	}
	index := IndexInputs(actions)
	for _, repo := range []string{"app", "lib"} {
		for _, file := range []string{"file", ".hidden", "src", "src/a.go", "src/b.go", "lib/nested/file", "src/*.go", "src/\xff", "\xff/file", "src/inner/a.go", "lib/x"} {
			files := Changes{repo: {dir + "/" + file}}
			got := index.Readers(actions, files)
			for i, action := range actions {
				if got[i] != files.Reads(action) {
					t.Fatalf("%q: action %d index %v, scan %v", files, i, got[i], files.Reads(action))
				}
			}
		}
	}
}

func TestOverlappingReaderPrefixesVisitEachEditedFileOnce(t *testing.T) {
	actions := []Action{{Sources: []pattern.Group{
		{Directory: "app", Patterns: []string{"src/a", "src/b", "**"}},
		{Directory: "app", Patterns: []string{"src/**"}},
	}}}
	index := IndexInputs(actions)
	if _, ok := index.byPath[inputPath{"", "app/src/a"}]; ok {
		t.Error("indexed a file already covered by its group")
	}
	visits := map[string]int{}
	changed := index.readers(declarations{roots: actions}, Changes{"": {"app/src/a", "app/src/b"}}, nil, ReaderChecks{Changed: func(_ int, _, file string) bool {
		visits[file]++
		return file == "app/src/b"
	}})
	if !changed[0] || !maps.Equal(visits, map[string]int{"app/src/a": 1, "app/src/b": 1}) {
		t.Fatalf("changed %v visits %v", changed, visits)
	}
}

func TestConfirmedFullInputsSkipPatternAndProjectionChecks(t *testing.T) {
	actions := []Action{{Sources: []pattern.Group{{Patterns: []string{"**"}}}}}
	index := IndexInputs(actions)
	for _, name := range []string{"reported", "other"} {
		calls := 0
		got := index.readers(declarations{roots: actions}, Changes{"": {name}}, nil, ReaderChecks{
			Confirmed: func(_ int, _, file string) bool { return file == "reported" },
			Changed:   func(int, string, string) bool { calls++; return true },
		})
		if !got[0] || (calls == 0) != (name == "reported") {
			t.Fatalf("%s: %v checks=%d", name, got, calls)
		}
	}
}
