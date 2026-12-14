package given

import (
	"strings"
	"testing"
)

// The record is what its sections render as, so that what is measured
// anew and written is read back as it was; and the property's value is
// of the record's every line. The control is a record with one line
// more, whose value is another.
func TestTheRecordIsItsSectionsAndItsValueIsOfEveryLine(t *testing.T) {
	sections := Read(Record())
	for _, name := range Sections {
		if sections[name] == "" {
			t.Errorf("the record has no section %q", name)
		}
	}
	if len(sections) != len(Sections) {
		t.Errorf("the record has %d sections, want %d", len(sections), len(Sections))
	}
	if got := Rendered(sections); got != Record() {
		t.Errorf("the record's sections render as\n%s\nwant the record:\n%s", got, Record())
	}
	if len(Value()) != 64 || strings.Trim(Value(), "0123456789abcdef") != "" {
		t.Errorf("the property's value is %q, want a digest", Value())
	}
	sections[Sections[0]] += "ONE_MORE=1\n"
	if ValueOf(Rendered(sections)) == Value() {
		t.Error("the control: a record with one line more has the same value")
	}
}

// A runner whose kernel confines an action by another version of
// Landlock than the record was measured by advertises another value;
// one of the same version advertises the record's. The control is the
// record's own version, whose value is the record's.
func TestARunnerOfAnotherLandlockAdvertisesAnotherValue(t *testing.T) {
	recorded := Read(Record())[Landlock]
	same := -1
	for version := range 12 {
		if Confined(version) == recorded {
			same = version
			if Of(version) != Value() {
				t.Errorf("the control: the record's own version %d gives %s, not the record's value", version, Of(version))
			}
			continue
		}
		if Of(version) == Value() {
			t.Errorf("a runner confining by Landlock's version %d advertises the record's value, measured by another", version)
		}
	}
	if same < 0 && !strings.HasPrefix(recorded, Unmeasured) {
		t.Errorf("the record's section of Landlock says %q, which is no version", recorded)
	}
}

// What a step run through a grid's runner printed is held without where
// it ran: the root named as the record names it, wherever it was, and
// the slot said apart. The control is what a step that said neither
// printed, which is held as it is.
func TestWhatAStepPrintedThroughARunnerIsHeldWithoutWhereItRan(t *testing.T) {
	lines, slot := Through("ran at /slot/build/7/root\nran in slot-3\nPWD=/slot/build/7/root\nHOME=/slot/build/7/root/.frontseat/home\n")
	if want := "PWD={root}\nHOME={root}/.frontseat/home\n"; lines != want || slot != "slot-3" {
		t.Errorf("held as %q, of the slot %q, want %q of slot-3", lines, slot, want)
	}
	if lines, slot := Through("PWD=/x\n"); lines != "PWD=/x\n" || slot != "" {
		t.Errorf("the control: what said neither is held as %q, of the slot %q", lines, slot)
	}
}

// What a step printed is held without the number of its own temporary
// directory, which is another each run, nor the root it ran at. The
// control is a directory not named as the confiner names one, held as it
// was printed.
func TestWhatAStepPrintedIsHeldWithoutTheNumberOfItsOwnTemporaryDirectory(t *testing.T) {
	printed := "TMPDIR=/tmp/frontseat-confine-1708477009\nPWD=/given/root\nOTHER=/tmp/frontseat-cache-17\n"
	if got, want := Said(printed, "/given/root"), "TMPDIR=/tmp/frontseat-confine-{own}\nPWD={root}\nOTHER=/tmp/frontseat-cache-17\n"; got != want {
		t.Errorf("held as %q, want %q", got, want)
	}
}
