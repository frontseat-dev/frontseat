package service

// A build's plan is said in parts, and a stream of its events in
// responses, each under what a client reads of one message: a plan of a
// large workspace is larger than that.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
)

// wide is a plan of so many actions, each needing so many before it,
// labelled as a repository of some depth labels them; the action at
// huge, where there is one, needs eighty times as many: more than a
// part holds, and less than a client reads.
func wide(actions, needs, huge int) []plan.Action {
	out := make([]plan.Action, actions)
	for i := range out {
		out[i] = plan.Action{
			Label:    model.Label{Path: fmt.Sprintf("platform/services/billing/internal/module%05d", i), Plugin: "go", Name: "compile"},
			Declared: &pluginv1.Action{Name: "compile"},
		}
		many := needs
		if i == huge {
			many *= 80
		}
		for j := range many {
			out[i].Needs = append(out[i].Needs, model.Label{Path: fmt.Sprintf("platform/services/billing/internal/needed%07d", j), Plugin: "go", Name: "compile"})
		}
	}
	return out
}

func TestRetainedPlanReusesContentsAcrossAttempts(t *testing.T) {
	actions := wide(3, 2, -1)
	actions[1].Declared.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	roots := rootLabels(actions[:1])
	store := opened(t, t.TempDir())
	first := begun(t, store, "build_0123456789ab")
	second := begun(t, store, "build_0123456789ac")
	bs, selection := new(builds), new(plan.Selection)
	var versions plan.Versions
	firstCtx := versions.Next().Bind(t.Context())
	late := versions.Next().Bind(t.Context())
	secondCtx := versions.Next().Bind(t.Context())
	bs.planned(firstCtx, first, selection, actions, actions, roots)
	if got := bs.retainedActions(selection); len(got) != len(actions) || &got[0] != &actions[0] {
		t.Fatal("did not retain the ordinary build closure")
	}
	if bs.retainedActions(nil) != nil || bs.retainedActions(new(plan.Selection)) != nil {
		t.Fatal("shared actions across selections")
	}
	bs.planned(secondCtx, second, selection, actions, actions, roots)
	second.startOver("//a:b", "evicted")
	bs.planned(secondCtx, second, selection, actions, actions, roots)
	a, b, c := first.events[0], second.events[0], second.events[2]
	if a == b || b == c || b.Sequence != 1 || c.Sequence != 3 || a.Time == b.Time {
		t.Fatal("attempts shared event state")
	}
	if !second.tests[actions[1].Label.String()] || len(second.actions()) != len(actions) {
		t.Fatal("missing test or labels after retry")
	}
	if a.GetPlanned() != b.GetPlanned() || b.GetPlanned() != c.GetPlanned() {
		t.Fatal("rebuilt the same selection's planned payload")
	}
	other := new(plan.Selection)
	changed := rootLabels(actions[1:2])
	bs.planned(late, second, other, actions, actions, changed)
	if bs.retainedActions(selection) == nil || !slices.Equal(second.events[len(second.events)-1].GetPlanned().Roots, changed) {
		t.Fatal("a late request must see its own roots and preserve the newer report")
	}
	bs.planned(versions.Next().Bind(t.Context()), first, other, actions, actions, changed)
	if bs.retainedActions(selection) != nil {
		t.Fatal("kept the previous selection after replacement")
	}
	if got := first.events[1].GetPlanned().Roots; !slices.Equal(got, changed) {
		t.Fatalf("new selection reused old roots %v", got)
	}
	bs.planned(t.Context(), first, nil, nil, actions, roots)
	if got := first.events[2].GetPlanned().Roots; !slices.Equal(got, roots) {
		t.Fatalf("unretained plan reused roots %v", got)
	}
	if !slices.Equal(a.GetPlanned().Roots, roots) {
		t.Fatal("replacing selection changed earlier event")
	}
}

func TestApplyingAPlanDoesNotCopyEveryLabel(t *testing.T) {
	allocations := func(n int) float64 {
		part := &buildv1.BuildEvent_Planned{Actions: make([]*buildv1.BuildEvent_PlannedAction, n)}
		event := &buildv1.BuildEvent{Event: &buildv1.BuildEvent_Planned_{Planned: part}}
		r := &build{state: &buildv1.Build{Counts: &buildv1.Counts{}}}
		return testing.AllocsPerRun(10, func() {
			r.events = r.events[:0]
			r.apply(event)
			if int(r.state.Counts.Total) != n || len(r.planParts) != 1 || r.planParts[0] != part {
				t.Fatal("expected the original plan part and its actual action count")
			}
		})
	}
	if small, large := allocations(1), allocations(10000); large > small {
		t.Fatalf("applying a single part grew from %.0f to %.0f allocations", small, large)
	}
}

// streamed are the events of a run a daemon kept, read back by the
// daemon after it and asked for by a client as Connect makes one, which
// reads no message over 4 MiB; and the size of each response.
func streamed(t *testing.T, actions []plan.Action, roots int) ([]*buildv1.BuildEvent, []int, *buildService, string) {
	t.Helper()
	dir, id := filepath.Join(t.TempDir(), "runs"), "build_0123456789ab"
	kept := opened(t, dir)
	r := begun(t, kept, id)
	new(builds).planned(t.Context(), r, nil, nil, actions, rootLabels(actions[:roots]))
	r.finish(time.Now(), exitSuccess, nil, false)
	if r.lost != nil {
		t.Fatal(r.lost)
	}
	kept.Release()
	served := &buildService{builds: readBuilds(t, dir)}
	api := connect.NewServer()
	buildv1alpha1connect.RegisterBuildServiceHandler(api, served)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := buildv1alpha1connect.NewBuildServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	stream, err := client.StreamBuildEvents(context.Background(), &buildv1.StreamBuildEventsRequest{BuildId: id})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var events []*buildv1.BuildEvent
	var sizes []int
	for {
		got, err := stream.Receive()
		if err != nil {
			if !strings.Contains(err.Error(), "EOF") {
				t.Fatalf("the stream broke after %d events: %v", len(events), err)
			}
			break
		}
		events = append(events, got.GetEvents()...)
		sizes = append(sizes, proto.Size(got))
	}
	return events, sizes, served, id
}

// A plan of some six megabytes is said in parts, each of whole roots and
// actions and under the bound, but for the one action larger than it,
// which is alone in its part; every part says how many actions the whole
// has, and all of them together are the plan, its roots before its
// actions, in its order. Each response of the stream is under the bound
// too, and the daemon after reads the parts back as one plan. The
// control: a plan of three actions is one part.
func TestAPlanLargerThanAClientReadsIsSaidInParts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		actions, needs, huge, roots int
		parts                       int
	}{
		"the control: three actions":                      {3, 3, -1, 2, 1},
		"six megabytes, one action of three":              {400, 250, 200, 2, 0},
		"six megabytes of actions of one size":            {400, 250, -1, 2, 0},
		"eighty thousand actions, each of them asked for": {80000, 0, -1, 80000, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			actions := wide(c.actions, c.needs, c.huge)
			events, sizes, served, id := streamed(t, actions, c.roots)

			var parts []*buildv1.BuildEvent_Planned
			var labels, roots []string
			for _, e := range events {
				if planned := e.GetPlanned(); planned != nil {
					parts = append(parts, planned)
					if len(planned.GetRoots()) > 0 && len(labels) > 0 {
						t.Errorf("part %d says roots after the plan's first action", len(parts)-1)
					}
					roots = append(roots, planned.GetRoots()...)
					for _, action := range planned.GetActions() {
						labels = append(labels, action.GetLabel())
					}
				}
			}
			switch {
			case c.parts != 0 && len(parts) != c.parts:
				t.Errorf("the plan is in %d parts, want %d", len(parts), c.parts)
			case c.parts == 0 && len(parts) < 2:
				t.Errorf("the plan is in %d parts, want more than one", len(parts))
			}
			var want []string
			for _, action := range actions {
				want = append(want, action.Label.String())
			}
			if !slices.Equal(labels, want) {
				t.Errorf("the parts hold %d actions, want the %d of the plan in its order", len(labels), len(want))
			}
			if !slices.Equal(roots, want[:c.roots]) {
				t.Errorf("the parts hold %d roots, want the %d asked for in their order", len(roots), c.roots)
			}
			for i, part := range parts {
				if part.GetTotal() != int32(len(actions)) {
					t.Errorf("part %d says the plan has %d actions, want %d", i, part.GetTotal(), len(actions))
				}
				held := len(part.GetActions()) + len(part.GetRoots())
				if c.huge >= 0 && slices.ContainsFunc(part.GetActions(), func(a *buildv1.BuildEvent_PlannedAction) bool { return a.GetLabel() == want[c.huge] }) && held != 1 {
					t.Errorf("the action larger than a part is in part %d with %d others", i, held-1)
				}
				if size := proto.Size(part); size > partAtMost && held > 1 {
					t.Errorf("part %d is %d bytes of %d roots and actions, over the bound", i, size, held)
				}
			}
			for i, size := range sizes {
				if size > 4<<20 {
					t.Errorf("response %d is %d bytes, more than a client reads", i, size)
				}
			}
			ended, err := served.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: id})
			if err != nil {
				t.Fatal(err)
			}
			if total := ended.GetBuild().GetCounts().GetTotal(); total != int32(len(actions)) {
				t.Errorf("the daemon after says the build has %d actions, want %d", total, len(actions))
			}
			listed, err := served.ListBuildActions(context.Background(), &buildv1.ListBuildActionsRequest{BuildId: id, PageSize: 1000})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(listed.GetActions()); got != min(len(actions), 1000) {
				t.Errorf("the daemon after lists %d actions, want %d", got, min(len(actions), 1000))
			}
		})
	}
}

// A record cut among the parts of a plan is a build of the actions it
// lists: what it counts is what it lists. The control: the record of the
// whole plan counts every action.
func TestARecordCutAmongThePartsOfAPlanCountsWhatItLists(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ parts, want int }{
		"cut after the first of two parts": {1, 2},
		"the control: both parts":          {2, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, id := filepath.Join(t.TempDir(), "runs"), "build_0123456789ab"
			messages := whole(id, 0, id)
			part := func(sequence int64, labels ...string) *buildv1.BuildEvent {
				planned := &buildv1.BuildEvent_Planned{Total: 4}
				for _, label := range labels {
					planned.Actions = append(planned.Actions, &buildv1.BuildEvent_PlannedAction{Label: label})
				}
				return &buildv1.BuildEvent{Sequence: sequence, Event: &buildv1.BuildEvent_Planned_{Planned: planned}}
			}
			parts := []proto.Message{messages[0], part(1, "//a:b", "//a:c"), part(2, "//a:d", "//a:e")}
			crafted(t, dir, id, parts[:1+c.parts]...)
			served := &buildService{builds: readBuilds(t, dir)}
			read, err := served.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: id})
			if err != nil {
				t.Fatal(err)
			}
			listed, err := served.ListBuildActions(context.Background(), &buildv1.ListBuildActionsRequest{BuildId: id})
			if err != nil {
				t.Fatal(err)
			}
			if total, got := read.GetBuild().GetCounts().GetTotal(), len(listed.GetActions()); total != int32(c.want) || got != c.want {
				t.Errorf("the build counts %d actions and lists %d, want %d", total, got, c.want)
			}
		})
	}
}

// A build that starts over plans again: what the plan before it said is
// forgotten, and the parts after it are the plan. The control: the plan
// before it, in parts, was the plan until then.
func TestAPlanInPartsMadeAgainIsThePlanAfterAStartOver(t *testing.T) {
	t.Parallel()
	r := begun(t, opened(t, t.TempDir()), "build_0123456789ab")
	first, second := wide(400, 250, -1), wide(3, 3, -1)
	new(builds).planned(t.Context(), r, nil, nil, first, nil)
	if got := len(r.actions()); got != len(first) || r.state.GetCounts().GetTotal() != int32(len(first)) {
		t.Fatalf("the build has %d actions of %d, want the %d of its plan", got, r.state.GetCounts().GetTotal(), len(first))
	}
	r.startOver("//a:b", "the grid let it go")
	new(builds).planned(t.Context(), r, nil, nil, second, nil)
	if got := len(r.actions()); got != len(second) || r.state.GetCounts().GetTotal() != int32(len(second)) {
		t.Errorf("the build has %d actions of %d after starting over, want the %d of its plan", got, r.state.GetCounts().GetTotal(), len(second))
	}
}
