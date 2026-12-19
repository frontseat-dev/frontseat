package plan

import (
	"fmt"
	"path"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// Overlapping is, of the actions one build that generates runs, each that
// generates source in place refused where another of them could change a
// path it could change, naming the other and the path: each would change
// what the other was worked out from, and a refused action fails that
// build alone. Every other action is as it was, and one of a pair that
// the build does not run refuses nothing. Could is said of what the
// patterns name before their first wildcard: two that name one
// directory, or one within the other, could, unless what one names is
// left out of the other by a pattern of it ("!dir/**") or is a directory
// it changes nothing of (Unchangeable); where one of them names a path
// whole, it could only where the other's patterns select that path.
func Overlapping(actions []Action) []Action {
	var changing []int
	for i := range actions {
		if actions[i].InPlace() {
			changing = append(changing, i)
		}
	}
	refused := map[int][]string{}
	for n, i := range changing {
		for _, j := range changing[n+1:] {
			one, other := actions[i], actions[j]
			if one.Repository != other.Repository {
				continue
			}
			if at, could := couldChangeOne(one, other); could {
				first, second := one.Label.String(), other.Label.String()
				if second < first {
					first, second = second, first
				}
				why := fmt.Sprintf("%s and %s could each change %s in place: one action changes a path in place, so that neither changes what the other was worked out from", first, second, path.Join(one.Repository, at))
				refused[i] = append(refused[i], why)
				refused[j] = append(refused[j], why)
			}
		}
	}
	if len(refused) == 0 {
		return actions
	}
	out := make([]Action, len(actions))
	copy(out, actions)
	for i, why := range refused {
		declared := proto.CloneOf(out[i].Declared)
		declared.Refusal = &status.Status{Code: int32(codes.FailedPrecondition), Message: strings.Join(why, "; ")}
		out[i].Declared = declared
	}
	return out
}

// couldChangeOne says whether two actions of a repository that generate
// source in place could each change one path, and where.
func couldChangeOne(one, other Action) (string, bool) {
	for _, mine := range one.Declared.GetChanges().GetPatterns() {
		if strings.HasPrefix(mine, "!") {
			continue
		}
		for _, theirs := range other.Declared.GetChanges().GetPatterns() {
			if strings.HasPrefix(theirs, "!") {
				continue
			}
			if at, could := couldMeet(one, mine, other, theirs); could {
				return at, true
			}
		}
	}
	return "", false
}

// couldMeet says whether a pattern of one action and one of another
// could select one path, and where.
func couldMeet(one Action, mine string, other Action, theirs string) (string, bool) {
	here := path.Join(path.Clean(one.ProjectRoot), pattern.Directory(mine))
	there := path.Join(path.Clean(other.ProjectRoot), pattern.Directory(theirs))
	// A pattern that names one path whole could meet another only where
	// the other's patterns select it.
	if namesOne(mine) {
		return here, selects(other, here)
	}
	if namesOne(theirs) {
		return there, selects(one, there)
	}
	switch {
	case Beneath(here, there):
		return here, !unchanged(other, here)
	case Beneath(there, here):
		return there, !unchanged(one, there)
	}
	return "", false
}

// namesOne says whether a pattern names one path, with no wildcard.
func namesOne(selection string) bool {
	selection, _ = pattern.IsAll(selection)
	return pattern.Literal(selection) == selection && !strings.ContainsAny(selection, `*?[{\`)
}

// selects says whether an action's patterns of changes select a path of
// its repository, and it may change it.
func selects(action Action, at string) bool {
	return action.Changes(at) && !unchanged(action, at)
}

// unchanged says whether an action that generates source in place changes
// nothing at or beneath a directory of its repository: one it changes
// nothing of (Unchangeable), or one a pattern of it leaves out whole
// ("!dir/**").
func unchanged(action Action, at string) bool {
	for _, unchangeable := range action.Unchangeable {
		if Beneath(at, unchangeable) {
			return true
		}
	}
	// The last pattern that speaks of the directory decides, as the last
	// to match a path does: one left out whole and selected again beneath
	// by a pattern after it is not left out.
	project := path.Clean(action.ProjectRoot)
	left := false
	for _, selection := range action.Declared.GetChanges().GetPatterns() {
		excluded, negated := strings.CutPrefix(selection, "!")
		if !negated {
			again := path.Join(project, pattern.Directory(selection))
			if left && (Beneath(again, at) || Beneath(at, again)) {
				left = false
			}
			continue
		}
		directory, all := strings.CutSuffix(excluded, "/**")
		if all && !strings.ContainsAny(directory, `*?[{\`) && Beneath(at, path.Join(project, directory)) {
			left = true
		}
	}
	return left
}

// Beneath says whether a clean path of a repository is a directory or
// within it, "." holding every other.
func Beneath(at, directory string) bool {
	return directory == "." || at == directory || strings.HasPrefix(at, directory+"/")
}
