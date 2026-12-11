package evaluate

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An answer nothing asks for any more is let go, so that a daemon keeps
// no more than its evaluations use; one that is asked for is kept,
// however many evaluations there are.
func TestAnAnswerNothingAsksForIsLetGo(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	answers := &Answers{now: func() time.Time { return now }}
	answers.kept = map[string]*answer{"asked for": {last: now}, "not asked for": {last: now}}
	answers.repositories = map[string]*saying{"asked for": {last: now}, "not asked for": {last: now}}

	// Many evaluations in a short while let go of nothing.
	for range 50 {
		answers.begin()
	}
	if len(answers.kept) != 2 || len(answers.repositories) != 2 {
		t.Fatalf("fifty evaluations in no time left %d answers and %d repositories; want both of each", len(answers.kept), len(answers.repositories))
	}

	for range 4 {
		now = now.Add(time.Hour)
		answers.begin()
		answers.kept["asked for"].last = now
		answers.repositories["asked for"].last = now
	}

	for name, kept := range map[string]bool{"asked for": true, "not asked for": false} {
		if _, there := answers.kept[name]; there != kept {
			t.Errorf("the answer %s: kept %v after four hours, want %v", name, there, kept)
		}
		if _, there := answers.repositories[name]; there != kept {
			t.Errorf("what the repository %s said: kept %v after four hours, want %v", name, there, kept)
		}
	}
}

// A Plan request is kept, and its answer known, by the digests of the
// files evaluations left and not by the files, which a Plan is given
// whole: what is kept of a request of a MiB is a few hundred bytes, and
// the request the plugin is asked keeps its files; a file of an
// evaluation's directory is kept by its path as well as its digest. The
// control is a request of another method, kept as it is.
func TestAPlanRequestIsKeptByItsDigestsAndNotItsFiles(t *testing.T) {
	left := bytes.Repeat([]byte("x"), 1<<20)
	request := &pluginv1.PlanRequest{Root: "app", Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: strings.Repeat("a", 64), Size: uint64(len(left)), Content: left}}}
	kept, err := proto.Marshal(keyOf(request))
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) > 1<<10 {
		t.Errorf("a Plan request is kept as %d bytes, want its digests alone", len(kept))
	}
	if len(request.GetEvaluations()[0].GetContent()) != len(left) {
		t.Errorf("keeping a Plan request took its files from what the plugin is asked")
	}
	// A file of an evaluation's directory is kept by its path too: the
	// same bytes at another path are another request.
	file := func(at string) []byte {
		key, err := proto.Marshal(keyOf(&pluginv1.PlanRequest{Root: "app", Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: strings.Repeat("b", 64), Size: 1, Content: []byte("x"), Path: at}}}))
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	if bytes.Equal(file("_evaluated/a-d"), file("_evaluated/b-d")) {
		t.Errorf("files of an evaluation's directory at two paths are kept as one request")
	}
	if !bytes.Equal(file("_evaluated/a-d"), file("_evaluated/a-d")) {
		t.Errorf("the control: one file at one path is not kept as one request")
	}
	analyze := &pluginv1.AnalyzeRequest{Roots: []string{"app"}}
	if keyOf(analyze) != proto.Message(analyze) {
		t.Errorf("the control: a request of another method is not kept as it is")
	}
}
