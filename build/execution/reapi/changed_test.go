package reapi_test

import (
	"strings"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/recordapi/buildbarn/inputrootaccess"
)

// What a worker kept of what an action changed is read strictly: each
// path once, in order, plain, a file by its digest, and each change
// saying what it is; anything else is not believed. The control is a
// record of each kind of change, read as it was written.
func TestWhatAWorkerKeptOfWhatAnActionChangedIsReadStrictly(t *testing.T) {
	file := &repb.Digest{Hash: strings.Repeat("a", 64), SizeBytes: 3}
	written := func(at string) *inputrootaccess.Change {
		return &inputrootaccess.Change{Path: at, Change: &inputrootaccess.Change_Written_{Written: &inputrootaccess.Change_Written{Digest: file, IsExecutable: true}}}
	}
	sound := &inputrootaccess.Changes{Changes: []*inputrootaccess.Change{
		written("a/gen.go"),
		{Path: "a/latest", Change: &inputrootaccess.Change_Symlink_{Symlink: &inputrootaccess.Change_Symlink{Target: "gen.go"}}},
		{Path: "a/old", Change: &inputrootaccess.Change_Removed{Removed: &emptypb.Empty{}}},
	}}
	changes, err := reapi.Changed(sound)
	want := []execution.Change{
		{Path: "a/gen.go", Effect: execution.FileWritten, File: execution.Entry{Digest: execution.Digest{Hash: file.Hash, Size: 3}, Executable: true}},
		{Path: "a/latest", Effect: execution.LinkMade, Target: "gen.go"},
		{Path: "a/old", Effect: execution.PathRemoved},
	}
	if err != nil || len(changes) != len(want) {
		t.Fatalf("a sound record: %v, %v", changes, err)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Errorf("change %d: %+v; want %+v", i, changes[i], want[i])
		}
	}
	for name, record := range map[string]*inputrootaccess.Changes{
		"leaves the root": {Changes: []*inputrootaccess.Change{written("../x")}},
		"said twice":      {Changes: []*inputrootaccess.Change{written("a"), written("a")}},
		"out of order":    {Changes: []*inputrootaccess.Change{written("b"), written("a")}},
		"no digest":       {Changes: []*inputrootaccess.Change{{Path: "a", Change: &inputrootaccess.Change_Written_{Written: &inputrootaccess.Change_Written{}}}}},
		"says nothing":    {Changes: []*inputrootaccess.Change{{Path: "a"}}},
		"the root itself": {Changes: []*inputrootaccess.Change{written("")}},
	} {
		if _, err := reapi.Changed(record); err == nil {
			t.Errorf("a record whose change %s was believed", name)
		}
	}
}
