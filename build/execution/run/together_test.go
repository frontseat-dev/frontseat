package run

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
)

// merger is a grid that puts directories together by what it is told,
// and counts how often it is asked.
type merger struct {
	execution.Executor
	asked int
	got   [][]execution.Held
	err   error
}

func (m *merger) Merge(_ context.Context, all []execution.Held) (execution.Held, error) {
	m.asked++
	m.got = append(m.got, all)
	if m.err != nil {
		return execution.Held{}, m.err
	}
	return tree("merged"), nil
}

func tree(hash string) execution.Held {
	return execution.Held{Digest: execution.Digest{Hash: hash, Size: 1}, Directory: true}
}

func from(name string, left map[string]execution.Held) schedule.Handed {
	return schedule.Handed{From: model.Label{Path: "lab/" + name, Plugin: "go", Name: "compile"}, Left: left}
}

// What one action left at a place beneath another place it left, as a
// build plugins share leaves dist/types/ beside dist/, is held by that
// one, however the reader was handed each: it is the same bytes, and
// nothing is put inside what is held. A place another action left
// beneath it is refused (TestWhatIsPlacedWithinAPlaceHeldWholeIsRefusedByName).
func TestWhatAnActionLeftBeneathAnotherPlaceOfItsOwnIsHeldByThatOne(t *testing.T) {
	grid := &merger{}
	rs := &Runner{Answers: &cache.Remembering{Executor: grid}}
	handed := []schedule.Handed{
		from("a", map[string]execution.Held{"web/dist": tree("dist"), "web/dist/types": tree("types"), "web/distant": tree("distant")}),
		// Read again, by another of its places: what a reader of :dist
		// and :dist/types is handed.
		from("a", map[string]execution.Held{"web/dist/types": tree("types")}),
		from("a", map[string]execution.Held{"web/dist": tree("dist")}),
	}

	handedAs(t, rs, handed, map[string]execution.Held{"web/dist": tree("dist"), "web/distant": tree("distant")})
	if grid.asked != 0 {
		t.Errorf("the grid was asked to put %v together, want nothing", grid.got)
	}
}

// A reader handed one action's inner place before its outer one, each
// by an entry of its own, is held the outer one alone.
func TestWhatAnActionLeftBeneathAnotherPlaceItWasHandedIsHeldByThatOne(t *testing.T) {
	rs := &Runner{Answers: &cache.Remembering{Executor: &merger{}}}
	together, clash, err := rs.together(t.Context(), []schedule.Handed{
		from("a", map[string]execution.Held{"web/dist/types": tree("types")}),
		from("a", map[string]execution.Held{"web/dist": tree("dist")}),
	})
	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
	if len(together) != 1 || together["web/dist"] != tree("dist") {
		t.Errorf("handed %v, want web/dist alone", together)
	}
}

// What is placed within a place the grid holds whole is not held by it,
// though one action left both: the grid takes nothing inside a place it
// holds, so each is refused by name, saying who left what where. The
// control is what was left where it was handed, held by the place above.
func TestWhatIsPlacedWithinAPlaceHeldWholeIsRefusedByName(t *testing.T) {
	rs := &Runner{Answers: &cache.Remembering{Executor: &merger{}}}
	placed := func(name string, left map[string]execution.Held) schedule.Handed {
		each := from(name, left)
		each.Placed = true
		return each
	}
	file := execution.Held{Digest: execution.Digest{Hash: "x", Size: 1}}
	for _, within := range [][]schedule.Handed{
		{from("a", map[string]execution.Held{"web/dist": tree("dist")}), placed("a", map[string]execution.Held{"web/dist/types": tree("types")})},
		{from("a", map[string]execution.Held{"web/dist": tree("dist")}), placed("a", map[string]execution.Held{"web/dist/gen/x.ts": file})},
		{placed("a", map[string]execution.Held{"web/vendor": tree("vendor")}), from("a", map[string]execution.Held{"web/vendor/types": tree("own")})},
		{from("a", map[string]execution.Held{"web/lib": tree("lib")}), from("b", map[string]execution.Held{"web/lib/types": tree("types")})},
	} {
		together, clash, err := rs.together(t.Context(), within)
		if err != nil || !strings.Contains(clash, "inside a place held whole") {
			t.Errorf("%v put together as %v, %q, %v; want it refused by name", within, together, clash, err)
		}
	}
	// Where several are, the first by its place is said, every time.
	several := []schedule.Handed{
		from("a", map[string]execution.Held{"web/b": tree("b"), "web/a": tree("a")}),
		placed("c", map[string]execution.Held{"web/b/y": file, "web/a/x": file, "web/a/w": file}),
	}
	for range 32 {
		_, clash, _ := rs.together(t.Context(), several)
		if want := "//lab/a:go.compile left web/a, and what //lab/c:go.compile left is put within it at web/a/w, inside a place held whole"; clash != want {
			t.Fatalf("said %q, want %q", clash, want)
		}
	}
	handedAs(t, rs, []schedule.Handed{
		from("a", map[string]execution.Held{"web/dist": tree("dist")}),
		from("a", map[string]execution.Held{"web/dist/types": tree("types")}),
	}, map[string]execution.Held{"web/dist": tree("dist")})
}

// handedAs holds what the runner puts together of handed to want.
func handedAs(t *testing.T, rs *Runner, handed []schedule.Handed, want map[string]execution.Held) {
	t.Helper()
	together, clash, err := rs.together(t.Context(), handed)
	if err != nil || clash != "" {
		t.Fatal(clash, err)
	}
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
	rs := &Runner{Answers: &cache.Remembering{Executor: grid}}
	handed := []schedule.Handed{
		from("a", map[string]execution.Held{"bin": tree("a"), "a/only": tree("own")}),
		from("b", map[string]execution.Held{"bin": tree("b")}),
		from("c", map[string]execution.Held{"bin": tree("a")}),
		from("d", map[string]execution.Held{"bin": tree("d")}),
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
	rs := &Runner{Answers: &cache.Remembering{Executor: grid}}

	together, clash, err := rs.together(t.Context(), []schedule.Handed{from("a", map[string]execution.Held{"bin": tree("a")}), from("b", map[string]execution.Held{"bin": tree("a")})})

	if err != nil || clash != "" || together["bin"] != tree("a") || grid.asked != 0 {
		t.Errorf("handed %v, %q, %v, asking the grid %d times", together, clash, err, grid.asked)
	}
}

// Of many that left something in one place, the two that differ are the
// two that are named.
func TestAClashNamesTheTwoActionsThatLeftIt(t *testing.T) {
	grid := &merger{err: &execution.Clash{Path: "hello", First: 1, Second: 2}}
	rs := &Runner{Answers: &cache.Remembering{Executor: grid}}

	_, clash, err := rs.together(t.Context(), []schedule.Handed{
		from("more", map[string]execution.Held{"go/bin": tree("more")}),
		from("programs", map[string]execution.Held{"go/bin": tree("programs")}),
		from("same", map[string]execution.Held{"go/bin": tree("same")}),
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
	lost := errors.Join(execution.ErrNotKept)
	for name, c := range map[string]struct {
		executor execution.Executor
		want     error
	}{
		"it let something go": {&merger{err: lost}, execution.ErrNotKept},
		"it cannot":           {scriptless{}, execution.ErrCannotMerge},
	} {
		rs := &Runner{Answers: &cache.Remembering{Executor: c.executor}}
		_, clash, err := rs.together(t.Context(), []schedule.Handed{from("a", map[string]execution.Held{"bin": tree("a")}), from("b", map[string]execution.Held{"bin": tree("b")})})
		if !errors.Is(err, c.want) || clash != "" {
			t.Errorf("%s: %q, %v", name, clash, err)
		}
	}
}

// scriptless is a grid that runs nothing and merges nothing.
type scriptless struct{ execution.Executor }
