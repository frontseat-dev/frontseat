package pluginhost_test

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// A module's frontseat_alloc may itself read while the host gives it
// the answer of another read. Each read is given its own answer: the
// module that reads a, and reads b as a's answer is given, is answered
// a's file for a, as it would be were b never read.
func TestAReadAskedWhileAnotherIsAnsweredLeavesThatAnswerItsOwn(t *testing.T) {
	if reason := readingA(t, true); reason != "A" {
		t.Fatalf("the read of a was answered %q, want a's file", reason)
	}
}

// The control: a module that reads a alone is answered a's file.
func TestAReadIsAnsweredItsOwnFile(t *testing.T) {
	if reason := readingA(t, false); reason != "A" {
		t.Fatalf("the read of a was answered %q, want a's file", reason)
	}
}

// readingA asks Report of a module that reads a and gives what it was
// answered as its reply, its frontseat_alloc reading b the first time
// it is asked for room, where alsoB says so. Each file holds a failure
// of its own reason, so the reply says which file the module was given.
func readingA(t *testing.T, alsoB bool) string {
	t.Helper()
	held := func(reason string) string {
		b, err := proto.Marshal(failure(t, codes.FailedPrecondition, reason))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	asked := func(path string) []byte {
		b, err := proto.Marshal(&pluginv1.ReadRequest{Path: path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a, b := asked("a"), asked("b")
	// flag is a word of memory: 1 once the module has asked for a, 2 once
	// its frontseat_alloc has asked for b.
	const flag = 0x700
	var alloc []byte
	if alsoB {
		// if flag == 1 { flag = 2; drop(read(b)) }
		alloc = append(alloc, constant(flag)...)
		alloc = append(alloc, 0x28, 0x02, 0x00) // i32.load
		alloc = append(alloc, constant(1)...)
		alloc = append(alloc, 0x46, 0x04, 0x40) // i32.eq; if
		alloc = append(alloc, constant(flag)...)
		alloc = append(alloc, constant(2)...)
		alloc = append(alloc, 0x36, 0x02, 0x00) // i32.store
		alloc = append(alloc, constant(printedAt)...)
		alloc = append(alloc, constant(int32(len(b)))...)
		alloc = append(alloc, calling(hostRead)...)
		alloc = append(alloc, drop...)
		alloc = append(alloc, 0x0b) // end
	}
	alloc = append(alloc, constant(givenAt)...)
	// flag = 1; return read(a)
	otherwise := append([]byte{}, constant(flag)...)
	otherwise = append(otherwise, constant(1)...)
	otherwise = append(otherwise, 0x36, 0x02, 0x00) // i32.store
	otherwise = append(otherwise, constant(askedAt)...)
	otherwise = append(otherwise, constant(int32(len(a)))...)
	otherwise = append(otherwise, calling(hostRead)...)
	plugin, err := loadModule(t, moduleGiving(t, alloc, otherwise, string(b), a))
	if err != nil {
		t.Fatal(err)
	}
	_, err = plugin.Call(t.Context(), pluginhosttest.Files{"a": held("A"), "b": held("B")}, "Report", &pluginv1.ReportRequest{}, &pluginv1.ReportResponse{})
	var failed *pluginhost.Error
	if !errors.As(err, &failed) {
		t.Fatalf("the module's reply is no failure of a file's: %v", err)
	}
	return failed.Reason
}
