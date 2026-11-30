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

// A directory staged by the digest it was seen at holds all that was
// seen beneath it, which is not looked at. The control is the same
// directory staged by another digest, which is looked into.
func TestADirectoryStagedAsItWasSeenIsNotLookedInto(t *testing.T) {
	at := Digest{Hash: "tools", Size: 5}
	seen := Observation{
		Files:       map[string]Entry{"tools/bin/dotnet": file("dotnet")},
		Directories: map[string]Digest{"tools": at},
	}.Seen()
	if holds, err := seen.Holds(rootOf{unlooked{at}}); err != nil || !holds {
		t.Errorf("a directory staged as it was seen: holds %v, %v", holds, err)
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
