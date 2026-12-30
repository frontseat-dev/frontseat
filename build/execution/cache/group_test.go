package cache

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type namedAnswers struct{ once }

func (g *namedAnswers) Prepare(_ context.Context, a execution.Action) (execution.Prepared, error) {
	return execution.Prepared{Key: a.Label, Execute: func(context.Context) (execution.Result, error) {
		return execution.Result{Stdout: []byte(a.Label)}, nil
	}}, nil
}

func recordAnswer(t *testing.T, r *Remembering, name string, fresh bool) Definition {
	t.Helper()
	var d Definition
	if _, err := r.ExecuteRecording(t.Context(), execution.Action{Label: name, Root: name, Fresh: fresh, Files: told{}}, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGroupRevalidatesOnlyTheAnswersItUses(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	r := &Remembering{Executor: new(namedAnswers), now: func() time.Time { return now }}
	var g Group
	if !g.Add(recordAnswer(t, r, "a", false)) || !g.Add(recordAnswer(t, r, "b", false)) {
		t.Fatal("not retained")
	}
	check := func(want ...int) {
		t.Helper()
		changed, ok := g.Changes(ctx, r)
		if !ok || !slices.Equal(changed, want) {
			t.Fatalf("changed %v ok %v want %v", changed, ok, want)
		}
	}
	check()
	recordAnswer(t, r, "outside", false)
	recordAnswer(t, r, "outside", true)
	check()
	if len(g.Lookup(ctx, r)) != 2 {
		t.Fatal("unrelated replacement dropped the batch")
	}
	recordAnswer(t, r, "a", true) // Same clock reading and key, different answer generation.
	check(0)
	if g.Lookup(ctx, r) != nil {
		t.Fatal("stale answer admitted")
	}
	second := func(int) int { return 1 }
	if hits, missing := g.PinSelected(ctx, r, 1, second); len(missing) != 0 || len(hits) != 1 || string(hits.Answer(0).Stdout) != "b" {
		t.Fatal("independent result lost")
	}
	if !g.Add(recordAnswer(t, r, "c", false)) {
		t.Fatal("new member refused")
	}
	check(0)
	recordAnswer(t, r, "b", true)
	if _, missing := g.PinSelected(ctx, r, 1, second); !slices.Equal(missing, []int{0}) {
		t.Fatal("replacement during tool checks missed")
	}
	check(0, 1)
	hits, missing := g.PinSelected(ctx, r, 3, func(i int) int { return 2 - i })
	if !slices.Equal(missing, []int{1, 2}) || len(hits) != 3 || hits[1] != nil || hits[2] != nil || string(hits.Answer(0).Stdout) != "c" {
		t.Fatalf("reordered selection pinned %v, missing %v", hits, missing)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if hits, _ := g.PinSelected(cancelled, r, 3, nil); hits != nil {
		t.Fatal("cancelled selection pinned answers")
	}
	r.Forget()
	recordAnswer(t, r, "c", false)
	check(0, 1, 2)
}

func TestGroupRejectsReboundDefinitionAndExpiredMember(t *testing.T) {
	now := time.Now()
	r := &Remembering{Executor: new(namedAnswers), now: func() time.Time { return now }}
	a := recordAnswer(t, r, "a", false)
	now = now.Add(time.Minute)
	b := recordAnswer(t, r, "b", false)
	c := recordAnswer(t, r, "c", false)
	var g Group
	if !g.Add(a) || !g.Add(b) || !g.Add(c) {
		t.Fatal("not retained")
	}
	// Both answers remain resident. Rebinding and restoring b must
	// invalidate the old proof even with a constant clock.
	r.define(b.key, c.answer, 0)
	r.define(b.key, b.answer, 0)
	if changed, ok := g.Changes(t.Context(), r); !ok || !slices.Equal(changed, []int{1}) {
		t.Fatalf("rebound: %v %v", changed, ok)
	}
	now = now.Add(execution.CacheLifetime - time.Minute)
	if changed, ok := g.Changes(t.Context(), r); !ok || !slices.Equal(changed, []int{0, 1}) {
		t.Fatalf("expiry: %v %v", changed, ok)
	}
	if hits, missing := g.PinSelected(t.Context(), r, 1, func(int) int { return 2 }); len(missing) != 0 || len(hits) != 1 || string(hits.Answer(0).Stdout) != "c" {
		t.Fatal("lost current answer")
	}
}

func TestNextGroupReusesOnlyTheSize(t *testing.T) {
	r := &Remembering{Executor: new(namedAnswers)}
	var g Group
	a := recordAnswer(t, r, "a", false)
	b := recordAnswer(t, r, "b", false)
	if !g.Add(a) || !g.Add(b) {
		t.Fatal("not retained")
	}
	next := g.Next()
	if cap(next.keys) != 2 || len(next.keys) != 0 || next.owner != nil {
		t.Fatal("expected empty capacity for the next selection")
	}
	if !next.Add(b) || !next.Add(a) {
		t.Fatal("new selection refused")
	}
	if got := g.Lookup(t.Context(), r); len(got) != 2 || string(got.Answer(0).Stdout) != "a" {
		t.Fatal("original selection overwritten")
	}
}

func BenchmarkCollectGroup(b *testing.B) {
	d := Definition{known: true, group: stamp{owner: new(Remembering)}}
	for _, scenario := range []string{"first", "edit"} {
		b.Run(scenario, func(b *testing.B) {
			var group Group
			for b.Loop() {
				if scenario == "edit" {
					group = group.Next()
				} else {
					group = Group{}
				}
				for range 8803 {
					group.Add(d)
				}
			}
		})
	}
}
