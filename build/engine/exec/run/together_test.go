package run

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/schedule"
	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// merger is a grid that puts directories together by what it is told,
// and counts how often it is asked.
type merger struct {
	exec.Executor
	asked int
	got   [][]exec.Held
	err   error
}

func (m *merger) Merge(_ context.Context, all []exec.Held) (exec.Held, error) {
	m.asked++
	m.got = append(m.got, all)
	if m.err != nil {
		return exec.Held{}, m.err
	}
	return tree("merged"), nil
}

func tree(hash string) exec.Held {
	return exec.Held{Digest: exec.Digest{Hash: hash, Size: 1}, Directory: true}
}

func from(name string, left map[string]exec.Held) schedule.Handed {
	return schedule.Handed{From: model.Label{Path: "lab/" + name, Plugin: "go", Name: "compile"}, Left: left}
}

// What one action left at a place beneath another place it left, as a
// build plugins share leaves dist/types/ beside dist/, is held by that
// one, however the reader was handed each: it is the same bytes, and
// nothing is put inside what is held. The
// control: a place another action left beneath it is still put there,
// and refused where it is staged as one held inside another.
func TestWhatAnActionLeftBeneathAnotherPlaceOfItsOwnIsHeldByThatOne(t *testing.T) {
	grid := &merger{}
	rs := &Runner{Answers: &exec.Remembering{Executor: grid}}
	handed := []schedule.Handed{
		from("a", map[string]exec.Held{"web/dist": tree("dist"), "web/dist/types": tree("types"), "web/distant": tree("distant")}),
		// Read again, by another of its places: what a reader of :dist
		// and :dist/types is handed.
		from("a", map[string]exec.Held{"web/dist/types": tree("types")}),
		from("a", map[string]exec.Held{"web/dist": tree("dist")}),
		from("b", map[string]exec.Held{"web/lib/types": tree("other")}),
		from("c", map[string]exec.Held{"web/lib": tree("lib")}),
	}

	together, clash, err := rs.together(t.Context(), handed)

	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
	want := map[string]exec.Held{"web/dist": tree("dist"), "web/distant": tree("distant"), "web/lib/types": tree("other"), "web/lib": tree("lib")}
	if len(together) != len(want) {
		t.Errorf("handed %v, want %v", together, want)
	}
	for at, held := range want {
		if together[at] != held {
			t.Errorf("handed %v at %s, want %v", together[at], at, held)
		}
	}
	if grid.asked != 0 {
		t.Errorf("the grid was asked to put %v together, want nothing", grid.got)
	}
}

// A reader handed one action's inner place before its outer one, each
// by an entry of its own, is held the outer one alone.
func TestWhatAnActionLeftBeneathAnotherPlaceItWasHandedIsHeldByThatOne(t *testing.T) {
	rs := &Runner{Answers: &exec.Remembering{Executor: &merger{}}}
	together, clash, err := rs.together(t.Context(), []schedule.Handed{
		from("a", map[string]exec.Held{"web/dist/types": tree("types")}),
		from("a", map[string]exec.Held{"web/dist": tree("dist")}),
	})
	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
	if len(together) != 1 || together["web/dist"] != tree("dist") {
		t.Errorf("handed %v, want web/dist alone", together)
	}
}

// What an action left that a reader is handed elsewhere than it was
// left, or in part (an artifact put into another directory, a generated
// source's files a binding accepts), is not what the action's place
// above holds there, and is put there all the same; so is what the
// action left beneath a place it is handed elsewhere or in part. The
// control is the test above: what is handed where it was left, whole,
// is held by the place above.
func TestWhatAnActionLeftThatIsHandedElsewhereOrInPartIsNotHeldByAPlaceAboveIt(t *testing.T) {
	rs := &Runner{Answers: &exec.Remembering{Executor: &merger{}}}
	placed := func(left map[string]exec.Held) schedule.Handed {
		each := from("a", left)
		each.Placed = true
		return each
	}
	file := exec.Held{Digest: exec.Digest{Hash: "x", Size: 1}}
	handed := []schedule.Handed{
		from("a", map[string]exec.Held{"web/dist": tree("dist")}),
		placed(map[string]exec.Held{"web/dist/types": tree("types")}),
		placed(map[string]exec.Held{"web/dist/gen/x.ts": file}),
		placed(map[string]exec.Held{"web/vendor": tree("vendor")}),
		from("a", map[string]exec.Held{"web/vendor/types": tree("own")}),
	}
	together, clash, err := rs.together(t.Context(), handed)
	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
	want := map[string]exec.Held{"web/dist": tree("dist"), "web/dist/types": tree("types"), "web/dist/gen/x.ts": file, "web/vendor": tree("vendor"), "web/vendor/types": tree("own")}
	if len(together) != len(want) {
		t.Errorf("handed %v, want %v", together, want)
	}
	for at, held := range want {
		if together[at] != held {
			t.Errorf("handed %v at %s, want %v", together[at], at, held)
		}
	}
}

func TestWhatSeveralLeftAtOnePlaceIsPutTogetherOnce(t *testing.T) {
	grid := &merger{}
	rs := &Runner{Answers: &exec.Remembering{Executor: grid}}
	handed := []schedule.Handed{
		from("a", map[string]exec.Held{"bin": tree("a"), "a/only": tree("own")}),
		from("b", map[string]exec.Held{"bin": tree("b")}),
		from("c", map[string]exec.Held{"bin": tree("a")}),
		from("d", map[string]exec.Held{"bin": tree("d")}),
	}

	together, clash, err := rs.together(t.Context(), handed)

	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
	if together["bin"] != tree("merged") || together["a/only"] != tree("own") || len(together) != 2 {
		t.Errorf("handed %v", together)
	}
	if grid.asked != 1 || len(grid.got[0]) != 3 {
		t.Errorf("the grid was asked %d times, %v; want once, for the three that differ", grid.asked, grid.got)
	}
	// Nothing changed: the grid is asked to put nothing together.
	if _, _, err := rs.together(t.Context(), handed); err != nil || grid.asked != 1 {
		t.Errorf("asked again: %d times, %v", grid.asked, err)
	}
	// It may have let go of what it put together.
	rs.Answers.Forget()
	if _, _, err := rs.together(t.Context(), handed); err != nil || grid.asked != 2 {
		t.Errorf("after letting go: asked %d times, %v", grid.asked, err)
	}
}

func TestWhatLeavesTheSameThingAtOnePlaceAsksTheGridNothing(t *testing.T) {
	grid := &merger{}
	rs := &Runner{Answers: &exec.Remembering{Executor: grid}}

	together, clash, err := rs.together(t.Context(), []schedule.Handed{from("a", map[string]exec.Held{"bin": tree("a")}), from("b", map[string]exec.Held{"bin": tree("a")})})

	if err != nil || clash != "" || together["bin"] != tree("a") || grid.asked != 0 {
		t.Errorf("handed %v, %q, %v, asking the grid %d times", together, clash, err, grid.asked)
	}
}

// Of many that left something in one place, the two that differ are the
// two that are named.
func TestAClashNamesTheTwoActionsThatLeftIt(t *testing.T) {
	grid := &merger{err: &exec.Clash{Path: "hello", First: 1, Second: 2}}
	rs := &Runner{Answers: &exec.Remembering{Executor: grid}}

	_, clash, err := rs.together(t.Context(), []schedule.Handed{
		from("more", map[string]exec.Held{"go/bin": tree("more")}),
		from("programs", map[string]exec.Held{"go/bin": tree("programs")}),
		from("same", map[string]exec.Held{"go/bin": tree("same")}),
	})

	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{"//lab/programs:go.compile", "//lab/same:go.compile", "go/bin/hello"} {
		if !strings.Contains(clash, said) {
			t.Errorf("%q does not say %s", clash, said)
		}
	}
	if strings.Contains(clash, "more") {
		t.Errorf("%q names what did not leave it", clash)
	}
}

func TestWhatTheGridCouldNotPutTogetherIsAnErrorAndNoClash(t *testing.T) {
	lost := errors.Join(exec.ErrNotKept)
	for name, c := range map[string]struct {
		executor exec.Executor
		want     error
	}{
		"it let something go": {&merger{err: lost}, exec.ErrNotKept},
		"it cannot":           {scriptless{}, exec.ErrCannotMerge},
	} {
		rs := &Runner{Answers: &exec.Remembering{Executor: c.executor}}
		_, clash, err := rs.together(t.Context(), []schedule.Handed{from("a", map[string]exec.Held{"bin": tree("a")}), from("b", map[string]exec.Held{"bin": tree("b")})})
		if !errors.Is(err, c.want) || clash != "" {
			t.Errorf("%s: %q, %v", name, clash, err)
		}
	}
}

// scriptless is a grid that runs nothing and merges nothing.
type scriptless struct{ exec.Executor }
