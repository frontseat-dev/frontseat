package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
)

// lockBeside is where the Yarn test pins keep the lock mise keeps of
// Yarn's packages, beside mise.lock, which names it by its digest.
const lockBeside = ".mise/locks/yarn/4.19.0/aube-lock.yaml"

// A tool from npm is installed by its pins and the lock mise keeps of its
// packages beside mise.lock: the lock is given with them, and what the
// install is done once for changes with it, so that a lock changed is
// installed anew. The control is a file beside it that mise.lock names
// for no tool, which changes nothing.
func TestALockBesideMiseLockIsGivenAndInstalledByWithItsPins(t *testing.T) {
	repository := t.TempDir()
	testpins.Yarn(t, repository)
	given, err := pinsFor(repository, nil, ".", []string{"yarn"})
	if err != nil {
		t.Fatal(err)
	}
	if _, there := given.written(".")[lockBeside]; !there {
		t.Fatalf("what an install of yarn is given holds no %s: %v", lockBeside, given.written("."))
	}
	before := given.key("npm:@yarnpkg/cli-dist@4.19.0")

	write := func(at, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repository, filepath.FromSlash(at)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".mise/locks/yarn/4.19.0/unnamed.yaml", "named by no tool")
	again, err := pinsFor(repository, nil, ".", []string{"yarn"})
	if err != nil {
		t.Fatal(err)
	}
	if after := again.key("npm:@yarnpkg/cli-dist@4.19.0"); after != before {
		t.Errorf("the control: a file beside the lock that mise.lock names for no tool changed the install's key")
	}

	write(lockBeside, "lockfileVersion: edited\n")
	edited, err := pinsFor(repository, nil, ".", []string{"yarn"})
	if err != nil {
		t.Fatal(err)
	}
	if after := edited.key("npm:@yarnpkg/cli-dist@4.19.0"); after == before {
		t.Error("the lock beside mise.lock changed, and yarn's install is done once for the same key")
	}
}

// An action that reads a repository's pins itself, given them whole, is
// given every lock mise keeps beside mise.lock too, which mise reads with
// it and which no input takes, beneath a directory of dots.
func TestAnActionGivenThePinsWholeIsGivenWhatMiseReadsBesideTheLock(t *testing.T) {
	repository := t.TempDir()
	testpins.Yarn(t, repository)
	beside, err := besideWhole(repository, nil, ".")
	if err != nil {
		t.Fatal(err)
	}
	if _, there := beside[lockBeside]; !there || len(beside) != 2 {
		t.Errorf("given beside the lock %v, want %s and the package.json beside it", beside, lockBeside)
	}
	plain := t.TempDir()
	testpins.Node(t, plain)
	if none, err := besideWhole(plain, nil, "."); err != nil || len(none) != 0 {
		t.Errorf("the control: a lock of no tool from npm is given %v beside it (%v), want nothing", none, err)
	}
}

// A tool is installed with mise held to its lock (MISE_LOCKED): only so
// does mise hold the lock it keeps of a tool from npm beside mise.lock to
// the digest mise.lock names, and refuse one that was edited, which it
// otherwise takes for what it says.
func TestAToolIsInstalledWithMiseHeldToItsLock(t *testing.T) {
	installingAction, err := confine.ReadAction(standardWorker.installing)
	if err != nil {
		t.Fatal(err)
	}
	for _, variable := range installingAction.Environment {
		if variable.Name == "MISE_LOCKED" && len(variable.Parts) == 1 && variable.Parts[0] == "1" {
			return
		}
	}
	t.Errorf("an install is told %v, which does not hold mise to its lock", installingAction.Environment)
}
