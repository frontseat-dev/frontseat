package exec

import (
	"errors"
	"testing"
)

// unlooked is a directory staged by a digest, which may not be looked
// into: one that is fails the test's question.
type unlooked struct{ digest Digest }

func (u unlooked) Digest() (Digest, bool) { return u.digest, true }
func (unlooked) Lookup(string) (Thing, Staged, bool, error) {
	return Thing{}, nil, false, errors.New("looked into")
}
func (unlooked) Members() ([]Member, error) { return nil, errors.New("listed") }

// rootOf is a root that holds one directory, tools, staged by a digest.
type rootOf struct{ tools Staged }

func (rootOf) Digest() (Digest, bool) { return Digest{}, false }
func (r rootOf) Lookup(name string) (Thing, Staged, bool, error) {
	if name != "tools" {
		return Thing{}, nil, false, nil
	}
	return Thing{Kind: Directory}, r.tools, true, nil
}
func (rootOf) Members() ([]Member, error) { return []Member{{"tools", Directory}}, nil }

// stagedAs is a directory of a cone said to be staged by a digest.
type stagedAs struct {
	Staged
	digest Digest
}

func (s stagedAs) Digest() (Digest, bool) { return s.digest, true }

// A directory staged by a digest that what was seen was held to before is
// not looked into again, wherever the root around it changed, and holds
// as it did. The control is the same directory staged by another
// digest, which is looked into.
func TestADirectoryStagedAsItWasBeforeIsNotLookedIntoAgain(t *testing.T) {
	at := Digest{Hash: "tools", Size: 5}
	seen := Observation{Files: map[string]Entry{"tools/bin/dotnet": file("dotnet")}}.Seen()
	tools := Cone{Files: map[string]Entry{"bin/dotnet": file("dotnet")}}.Staged()
	if holds, err := seen.Holds(rootOf{stagedAs{tools, at}}); err != nil || !holds {
		t.Fatalf("held to the directory the first time: %v, %v", holds, err)
	}
	if holds, err := seen.Holds(rootOf{unlooked{at}}); err != nil || !holds {
		t.Errorf("a directory staged as it was before: holds %v, %v", holds, err)
	}
	if _, err := seen.Holds(rootOf{unlooked{Digest{Hash: "other", Size: 5}}}); err == nil {
		t.Error("the control: a directory staged otherwise was not looked into")
	}
}

// What was seen not to be there holds where nothing is there, beneath a
// directory that is not there either. The control is a file read
// beneath it, which does not.
func TestWhatWasNotThereHoldsBeneathADirectoryThatIsNot(t *testing.T) {
	cone := Cone{Files: map[string]Entry{"a": file("a")}}
	if !(Observation{Absent: []string{"gone/x"}}).Holds(cone) {
		t.Error("a name not there beneath a directory not there did not hold")
	}
	if (Observation{Files: map[string]Entry{"gone/x": file("x")}}).Holds(cone) {
		t.Error("the control: a file read beneath a directory not there held")
	}
}

// The weak key is Buildbarn's, computed as its document's example says
// (doc/input_root_access_recording.md, bb-remote-execution at
// frontseat/observe): its preimage's length, and its digest.
func TestTheWeakKeyIsBuildbarnsAsItsDocumentSays(t *testing.T) {
	action := Action{Platform: map[string]string{"observe": "v1", "OSFamily": "linux"}}
	got := weakKey("frontseat/b", "v1", "sha256", Digest{Hash: "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", Size: 142}, action.PlatformMessage())
	if want := (Digest{Hash: "8da61aaaceb030c16877602970f5959427291c165c87dae1a680b34c436b790c", Size: 154}); got != want {
		t.Errorf("the weak key of the document's example is %v, want %v", got, want)
	}
}
