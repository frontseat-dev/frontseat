package execution

import "testing"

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
	action := Action{Platform: map[string]string{"observe": "v1", "OSFamily": "linux"}}
	got := weakKey("frontseat/b", "v1", "sha256", Digest{Hash: "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", Size: 142}, action.PlatformMessage())
	if want := (Digest{Hash: "8da61aaaceb030c16877602970f5959427291c165c87dae1a680b34c436b790c", Size: 154}); got != want {
		t.Errorf("the weak key of the document's example is %v, want %v", got, want)
	}
}
