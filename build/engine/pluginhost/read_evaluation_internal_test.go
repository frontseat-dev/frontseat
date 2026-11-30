package pluginhost

import (
	"bytes"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// left holds what evaluations left, by digest.
type left map[string][]byte

func (l left) Evaluation(sha256 string) ([]byte, bool) {
	content, found := l[sha256]
	return content, found
}

// What an evaluation left is read only while a plugin answers Plan, only
// of a digest its request names, and in runs of at most 4 MiB: a read
// outside Plan, of a digest not named and of a run longer than 4 MiB is
// refused by name. The controls are runs of what is named, which hold
// the file's bytes, fewer at its end and none past it.
func TestWhatAnEvaluationLeftIsReadInRunsOnlyWhileAPluginPlans(t *testing.T) {
	file := bytes.Repeat([]byte("0123456789"), 1<<20)
	held := left{"aa": file, "bb": []byte("other")}
	planning := &callState{named: map[string]bool{"aa": true}, left: held}
	for name, c := range map[string]struct {
		state *callState
		read  *pluginv1.ReadEvaluationRequest
		says  string
	}{
		"outside Plan":        {&callState{left: held}, &pluginv1.ReadEvaluationRequest{Sha256: "aa"}, "outside Plan"},
		"a digest not named":  {planning, &pluginv1.ReadEvaluationRequest{Sha256: "bb"}, "does not name"},
		"a run of over 4 MiB": {planning, &pluginv1.ReadEvaluationRequest{Sha256: "aa", Length: EvaluationReadAtMost + 1}, "4194304"},
	} {
		if _, err := readEvaluation(c.state, c.read); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it refused saying %q", name, err, c.says)
		}
	}
	for name, c := range map[string]struct {
		offset uint64
		length uint32
		want   []byte
	}{
		"the control: the first run, of 4 MiB": {0, 0, file[:EvaluationReadAtMost]},
		"the control: a run at the end":        {uint64(len(file)) - 3, 10, file[len(file)-3:]},
		"the control: past the end":            {uint64(len(file)) + 1, 10, nil},
		"the control: a run of the middle":     {5, 7, file[5:12]},
	} {
		got, err := readEvaluation(planning, &pluginv1.ReadEvaluationRequest{Sha256: "aa", Offset: c.offset, Length: c.length})
		if err != nil || !bytes.Equal(got.GetContent(), c.want) {
			t.Errorf("%s: %d bytes (%v), want %d", name, len(got.GetContent()), err, len(c.want))
		}
	}
}
