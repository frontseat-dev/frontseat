package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/internal/testing/testforge"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// asking is an executor that asks, as a grid does, what each input of
// an action held, and runs nothing where it is not told. Where edit is
// set, the first action of the build it is given, past the evaluations
// that plan it, has one of its inputs written to before it asks: a file
// changed while the run was under way.
type asking struct {
	scripted
	edit   bool
	edited *sync.Once
	// ran, if set, is told of each action it is asked to run.
	ran *ran
}

// ran is the actions an executor was asked to run, by label.
type ran struct {
	mu     sync.Mutex
	labels []string
}

func (r *ran) note(label string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.labels = append(r.labels, label)
}

// since returns the actions run since it was last asked, sorted.
func (r *ran) since() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.labels
	r.labels = nil
	sort.Strings(out)
	return out
}

// askedOfEachBuild serves the workspace over a grid that notes what it
// is asked to run, and returns what builds it once, successfully, and says
// what the grid was asked to run since the last time.
func askedOfEachBuild(t *testing.T, workspace string) func() []string {
	t.Helper()
	asked := &ran{}
	c := serve(t, asking{edited: &sync.Once{}, ran: asked}, workspace, true)
	return func() []string {
		t.Helper()
		succeeded(t, c, create(t, c.builds))
		return asked.since()
	}
}

// Prepare implements execution.Preparing.
func (a asking) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	return keyed(ctx, a, a.Key, action)
}

// Key says what an action is as a grid does: by what it runs, where, and
// what each of its inputs held. Each part is written with its length
// before it, so no two actions are written alike.
func (a asking) Key(_ context.Context, action execution.Action) (string, error) {
	k := keying{sum: sha256.New()}
	k.strings(action.Arguments...)
	k.strings(action.WorkingDirectory)
	k.mapped(action.Environment)
	k.strings(action.Outputs...)
	k.mapped(action.Platform)
	if len(action.Held) > 0 || len(action.Copies) > 0 {
		// Rare, and written as fmt writes them: its maps sorted.
		k.strings(fmt.Sprint(action.Held, action.Copies))
	}
	// What is written for it is by its content's digest, as a grid has it.
	written := make([]string, 0, len(action.Written))
	for at := range action.Written {
		written = append(written, at)
	}
	sort.Strings(written)
	for _, at := range written {
		digest := sha256.Sum256(action.Written[at].Content)
		k.strings(at, string(digest[:]))
		k.flag(action.Written[at].Executable)
	}
	if action.Files == nil && (len(action.Inputs) > 0 || len(action.Copies) > 0) {
		return "", errors.New("the action was sent without what its files held")
	}
	// What is copied for it is by what each file held too.
	copies := make([]string, 0, len(action.Copies))
	for at := range action.Copies {
		copies = append(copies, at)
	}
	sort.Strings(copies)
	for _, at := range copies {
		for _, file := range action.Copies[at].Files {
			hash, _, executable, err := action.Files.File(filepath.Join(action.Copies[at].From, filepath.FromSlash(file)))
			if err != nil {
				return "", err
			}
			k.strings(at, file, hash)
			k.flag(executable)
		}
	}
	for _, input := range action.Inputs {
		hash, size, executable, err := action.Files.File(filepath.Join(action.Root, filepath.FromSlash(input)))
		if err != nil {
			return "", err
		}
		k.strings(input, hash)
		k.number(size)
		k.flag(executable)
	}
	return hex.EncodeToString(k.sum.Sum(nil)), nil
}

// keying writes the parts of an action's key, each after its length,
// through one buffer.
type keying struct {
	sum hash.Hash
	buf []byte
}

func (k *keying) strings(values ...string) {
	k.number(int64(len(values)))
	for _, value := range values {
		k.buf = strconv.AppendInt(k.buf[:0], int64(len(value)), 10)
		k.buf = append(append(k.buf, ':'), value...)
		k.sum.Write(k.buf)
	}
}

func (k *keying) number(n int64) {
	k.buf = append(strconv.AppendInt(k.buf[:0], n, 10), ';')
	k.sum.Write(k.buf)
}

func (k *keying) flag(b bool) {
	k.buf = append(strconv.AppendBool(k.buf[:0], b), ';')
	k.sum.Write(k.buf)
}

// mapped writes a map by its keys, sorted.
func (k *keying) mapped(values map[string]string) {
	k.number(int64(len(values)))
	if len(values) == 0 {
		return
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		k.strings(key, values[key])
	}
}

func (a asking) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if installs(action) {
		return a.scripted.Execute(ctx, action)
	}
	if action.Files == nil {
		return execution.Result{}, errors.New("the action was sent without what its files held")
	}
	if a.ran != nil {
		a.ran.note(action.Label)
	}
	// What is edited is an input of an action of the build, past the
	// evaluations that plan it.
	if a.edit && len(action.Inputs) > 0 && !listing(action) {
		var failed error
		a.edited.Do(func() {
			file, err := os.OpenFile(filepath.Join(action.Root, filepath.FromSlash(action.Inputs[0])), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				failed = err
				return
			}
			defer file.Close()
			_, failed = file.WriteString("\n// written while the run was under way\n")
		})
		if failed != nil {
			return execution.Result{}, failed
		}
	}
	for _, input := range action.Inputs {
		if _, _, _, err := action.Files.File(filepath.Join(action.Root, filepath.FromSlash(input))); err != nil {
			return execution.Result{}, err
		}
	}
	return a.scripted.Execute(ctx, action)
}

// A run is of the files as they were when it began. An action is sent
// what they held then; one whose file has changed since is not sent as
// something else, and says which file it was.
func TestARunIsOfTheFilesAsTheyWereWhenItBegan(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]bool{"the control, nothing changes": false, "a file changes": true} {
		t.Run(name, func(t *testing.T) {
			forge := testforge.Make(t)
			c := serve(t, asking{edit: edit, edited: &sync.Once{}}, t.TempDir(), false)
			run := ranGateway(t, c, forge)

			changed := 0
			for label, action := range actions(t, c, run) {
				switch {
				case strings.Contains(action.GetMessage(), "changed while the run was under way"):
					changed++
					if action.GetOutcome() != buildv1.Outcome_OUTCOME_ERRORED || action.GetProvenance() != buildv1.Provenance_PROVENANCE_UNSPECIFIED {
						t.Errorf("%s ended %s, from %s; want an error no worker had part in", label, action.GetOutcome(), action.GetProvenance())
					}
				case action.GetOutcome() == buildv1.Outcome_OUTCOME_ERRORED:
					t.Errorf("%s: %s", label, action.GetMessage())
				}
			}
			if edit && changed == 0 {
				t.Errorf("no action said a file had changed; the run ended %s", run.GetExitCode())
			}
			if !edit && (changed != 0 || run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS) {
				t.Errorf("%d actions said a file had changed and the run ended %s; want it to pass", changed, run.GetExitCode())
			}
			if edit && run.GetExitCode() == buildv1.ExitCode_EXIT_CODE_SUCCESS {
				t.Error("the run passed; want it to fail")
			}
		})
	}
}
