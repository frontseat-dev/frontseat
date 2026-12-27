package architecture

import (
	"bufio"
	"bytes"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/specs/internal/reach"
)

// rootReaders are, by the directory of a package a build spec runs, the
// functions of it that read the repository's root beside the spec's
// program, each of which the gate keys (gate chosen, specs/cmd/gate/chosen.go):
// reach.WholeTree by every file of the repository, for the specs that
// reach it; the rest by what they read (everyRead there), for every spec.
var rootReaders = map[string][]string{
	"specs/build":                {"fixtureWorkspace"},
	"specs/checkout":             {reach.WholeTree},
	"internal/testing/testpins":  {"Go", "Own"},
	"internal/testing/testforge": {"generatedModule"},
}

// readsTheRoot is what names the repository's root to a test: the
// variable that tells it is named by its constant alone
// (TestWhatATestIsToldOfItsRepositoryIsSaidByOneName).
var readsTheRoot = []string{"testmodule.Root", "testmodule.Read", "testmodule.SourceVariable"}

// unkeyed is each function of a package that reads the repository's
// root and is not one of the readers allowed it.
func unkeyed(read reach.Package, allowed []string) []string {
	var out []string
	for _, name := range read.Naming(readsTheRoot...) {
		if !slices.Contains(allowed, name) {
			out = append(out, name)
		}
	}
	return out
}

// A build spec is chosen by a key of what it is given, and what it reads
// of the repository beside its program is part of that key only where
// the gate knows it reads it: nothing of specs/build, or of the test
// support its program links (its own tests left out, which it does not),
// reads the repository's root but the functions the gate keys
// (rootReaders); package testmodule, which says where the root is, is the
// root's to read. A reader added elsewhere is found
// (TestAReaderOfTheRootTheGateDoesNotKeyIsFound).
func TestOnlyWhatTheGateKeysReadsTheRepositoryBesideASpec(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	list := exec.Command("go", "list", "-deps", "-test", "-f", "{{.ImportPath}} {{.Dir}}", "./specs/build", "./specs/checkout")
	list.Dir = root
	listed, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for lines := bufio.NewScanner(bytes.NewReader(listed)); lines.Scan(); {
		path, dir, _ := strings.Cut(lines.Text(), " ")
		rel, err := filepath.Rel(root, dir)
		if !strings.HasPrefix(path, module+"/") || err != nil || seen[rel] {
			continue
		}
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		if rel == "internal/testing/testmodule" || (rel != "specs/build" && rel != "specs/checkout" && !testSupport(rel)) {
			continue
		}
		read, err := reach.Read(dir, rel == "specs/build" || rel == "specs/checkout")
		if err != nil {
			t.Fatal(err)
		}
		if found := unkeyed(read, rootReaders[rel]); len(found) > 0 {
			t.Errorf("%s reads the repository's root by %q, which the gate does not key a spec by: read it through a reader rootReaders names, or have the gate key it", rel, found)
		}
	}
	if !seen["specs/checkout"] || !seen["specs/build"] || !seen["internal/testing/testpins"] {
		t.Errorf("go list named no build spec or test support: %s", listed)
	}
	for dir, allowed := range rootReaders {
		read, err := reach.Read(filepath.Join(root, dir), dir == "specs/build" || dir == "specs/checkout")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range allowed {
			if !slices.Contains(read.Naming(readsTheRoot...), name) {
				t.Errorf("rootReaders names %s of %s, which reads no root", name, dir)
			}
		}
	}
}

// The controls: a function the gate keys reads the root; another that
// reads it by any way of naming it is found.
func TestAReaderOfTheRootTheGateDoesNotKeyIsFound(t *testing.T) {
	t.Parallel()
	read, err := reach.Source(map[string]string{"a_test.go": `package build_test

func ownCheckout() { root, _ := testmodule.Root(); _ = root }
func byRoot() { testmodule.Root() }
func byRead() { testmodule.Read("mise.lock") }
func byVariable() { os.Getenv(testmodule.SourceVariable) }
func byNothing() { testmodule.Plugin("go") }
`})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := unkeyed(read, []string{reach.WholeTree}), []string{"byRead", "byRoot", "byVariable"}; !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}
