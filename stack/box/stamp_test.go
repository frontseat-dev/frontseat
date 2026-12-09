package box

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/frontseat-dev/frontseat/testsupport/commits"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// A program of the box is of its source alone: built at one commit,
// then at another that changed no file of it, with a file beside it
// that is in no commit, it is the same program, byte for byte. So a
// commit, or an edit, that reaches no program builds the box there was.
// The program is a fixture's, in a repository of this test's own, where
// the box holds frontseat-confine. The control: the go command asked
// plainly builds another program at the second commit, since it stamps
// each with its commit and whether its checkout holds changes.
func TestAProgramOfTheBoxIsTheSameWhateverCommitItsCheckoutIsAt(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a program")
	}
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{
		"go.mod":                        "module example.com/probe\n\ngo 1.24\n",
		"cmd/frontseat-confine/main.go": "package main\n\nfunc main() { println(\"confined\") }\n",
		"README.md":                     "one\n",
	})
	// The fixture is a module alone, whatever workspace this test runs in.
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	commits.First(t, root)
	ctx := context.Background()
	ours := func() []byte {
		t.Helper()
		into := t.TempDir()
		if err := linux(ctx, tools{}, root, runtime.GOARCH, into, "frontseat-confine"); err != nil {
			t.Fatal(err)
		}
		return read(t, filepath.Join(into, "frontseat-confine"))
	}
	plain := func() []byte {
		t.Helper()
		out := filepath.Join(t.TempDir(), "frontseat-confine")
		build := exec.Command("go", "build", "-trimpath", "-o", out, "./cmd/frontseat-confine")
		build.Dir = root
		if said, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, said)
		}
		return read(t, out)
	}
	first, stamped := ours(), plain()
	testfiles.Tree(t, root, map[string]string{"README.md": "two\n"})
	commits.Git(t, root, "commit", "-q", "-am", "a change that reaches no program")
	testfiles.Tree(t, root, map[string]string{"in-no-commit": "\n"})
	if !bytes.Equal(ours(), first) {
		t.Error("a program of the box built at another commit, beside a file in none, is another program")
	}
	if bytes.Equal(plain(), stamped) {
		t.Error("the control: the go command asked plainly built the same program at another commit, so this test shows nothing")
	}
}

func read(t *testing.T, file string) []byte {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return content
}
