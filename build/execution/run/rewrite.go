package run

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// inStep ends the host's action over an entity's catalog file, which the
// daemon does itself: its result says so, and no worker's time is
// counted for it. A file that does not say what the source says is out
// of step: the action ends as a rewrite, which fails the run, and says
// what the file should say.
// A run asked to fix writes it.
func (runner Runner) inStep(events Events, snapshot *source.Snapshot, action plan.Action) buildv1.Outcome {
	started := time.Now()
	step := action.InStep
	shown := path.Join(action.Repository, step.File)
	result := events.byDaemon(action, started)
	result.Outcome = buildv1.Outcome_OUTCOME_PASSED
	// What the file says and should say of each entity that is out of
	// step. A file of one entity says "it"; one of several names each.
	var says, wrote []string
	for _, each := range step.Entities {
		if slices.Equal(each.Says, each.Should) {
			continue
		}
		subject := "it"
		if len(step.Entities) > 1 {
			subject = each.Entity.String()
		}
		relation := "depends on"
		if each.Inverse {
			relation = "is a dependency of"
		}
		says = append(says, fmt.Sprintf("%s says %s %s %s; it should say it %s %s", shown, subject, relation, listed(each.Says), relation, listed(each.Should)))
		wrote = append(wrote, fmt.Sprintf("%s %s %s", subject, relation, listed(each.Should)))
	}
	switch {
	case step.Fixed == nil:
	case !runner.Fix:
		result.Outcome = buildv1.Outcome_OUTCOME_REWRITTEN
		result.Message = strings.Join(says, "; ") + ", which is what the source says: frontseat build --fix writes it"
	default:
		// What is written was worked out from what the run read of the
		// file, and is written over that and nothing else.
		// A file that already says it is what this run wrote before it
		// started over (Run), the same action ended again over the
		// snapshot it changed: it is not written again, as a fix or a
		// drift worked out anew from the file finds nothing to write.
		now, _, executable, err := snapshot.File(filepath.Join(snapshot.Root, filepath.FromSlash(snapshot.Paths[action.Repository]), filepath.FromSlash(step.File)))
		written := err == nil && now != step.From && now == hashOf(step.Fixed)
		if err == nil && !written {
			err = snapshot.Apply(action.Repository, source.Change{Path: step.File, Kind: source.Replace, Content: step.Fixed, From: step.From, Executable: executable})
		}
		if err != nil {
			result.Outcome, result.Message = buildv1.Outcome_OUTCOME_ERRORED, err.Error()
			break
		}
		result.Message = fmt.Sprintf("wrote %s: %s", shown, strings.Join(wrote, "; "))
		if !written {
			events.Patched(action.Repository, []string{step.File})
		}
	}
	result.Duration = durationpb.New(time.Since(started))
	applyRule(result, action.Rule(), result.Outcome == buildv1.Outcome_OUTCOME_REWRITTEN)
	events.Finished(result)
	return result.GetOutcome()
}

// hashOf is the hash a snapshot holds content by.
func hashOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// listed is components as a sentence names them.
func listed(components []entity.Ref) string {
	if len(components) == 0 {
		return "no component"
	}
	written := make([]string, 0, len(components))
	for _, component := range components {
		written = append(written, component.String())
	}
	return strings.Join(written, ", ")
}

// byDaemon is the result of an action the daemon ends itself, running
// nothing on a worker, begun at started: how it ended is for the caller
// to say.
func (e Events) byDaemon(action plan.Action, started time.Time) *buildv1.ActionResult {
	return &buildv1.ActionResult{
		Label:      action.Label.String(),
		Entity:     e.owner(action),
		Name:       action.Name(),
		Provenance: buildv1.Provenance_PROVENANCE_DAEMON,
		StartTime:  timestamppb.New(started),
	}
}
