package execution

import "testing"

func TestMetadataLookupChecksSizeModeAndKind(t *testing.T) {
	before := map[string]Entry{"input": file("abc")}
	metadata := Observation{Metadata: before}
	edited := Cone{Files: map[string]Entry{"input": file("xyz")}}
	if !metadata.Holds(edited) || (Observation{Files: before}).Holds(edited) {
		t.Fatal("only a metadata lookup should survive a same-size content edit")
	}
	mode := file("abc")
	mode.Executable = true
	for _, changed := range []Cone{
		{}, {Files: map[string]Entry{"input": file("abcd")}},
		{Files: map[string]Entry{"input": mode}},
		{Links: map[string]string{"input": "abc"}},
	} {
		if metadata.Holds(changed) {
			t.Fatalf("metadata lookup accepted %+v", changed)
		}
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
// frontseat/recording): its preimage's length, and its digest.
func TestTheWeakKeyIsBuildbarnsAsItsDocumentSays(t *testing.T) {
	action := Action{Platform: map[string]string{"observe": "v2", "OSFamily": "linux"}}
	got := weakKey("frontseat/b", "v2", "sha256", Digest{Hash: "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", Size: 142}, action.PlatformMessage())
	if want := (Digest{Hash: "72a7273908d4a1e21ec8d88bf1b48652d6c777e714765b8f833f5c9f70beef8a", Size: 154}); got != want {
		t.Errorf("the weak key of the document's example is %v, want %v", got, want)
	}
}
