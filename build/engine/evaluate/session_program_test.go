package evaluate

import (
	"errors"
	"strings"
	"testing"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func TestProgramSharesWholeWorkspacePlanningWithBuild(t *testing.T) {
	root := retainedFixture(t, 2)
	s, files := buildSession(t, root)
	grid := &goListing{}
	s.Evaluating(heldRoot, "", grid.run)
	wholeBuild(t, s, files, root)
	before := grid.ran
	program, err := s.Program(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, "//m0000")
	if err != nil || len(program.Asked) != 1 || !program.Work.PlanRetained || before == 0 || grid.ran != before {
		t.Fatalf("program after build: %v, %+v, evaluations %d -> %d", err, program.Work, before, grid.ran)
	}
	if next := wholeBuild(t, s, files, root); !next.Work.PlanRetained || grid.ran != before {
		t.Fatalf("program discarded build selection: %+v, evaluations %d -> %d", next.Work, before, grid.ran)
	}
}

func TestProgramReusesThePlanOnTheRunsSnapshot(t *testing.T) {
	root, plugins, files := sessionFixture(t, 1)
	s := newSession(t, plugins, RetentionLimits{8192, 8 << 20}, 1, &Answers{}, takesNoSource)
	defer s.Close()
	grid := &goListing{}
	s.Evaluating(heldRoot, "", grid.run)
	run := func(target string) (BuildPlan, error) {
		return s.Program(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, target)
	}
	const target = "//m0000:go.run/m0000"
	first, err := run("//m0000")
	if err != nil || len(first.Asked) != 1 || first.Asked[0].Label.String() != target || len(first.Needed) < 2 || grid.ran == 0 {
		t.Fatalf("cold program selection: %v, %v, %d evaluations", labels(first.Needed), err, grid.ran)
	}
	before := grid.ran
	first.Asked[0].Declared.Name = "changed by caller"
	second, err := run(target)
	if err != nil || second.Work != (Work{Retained: true, PlanRetained: true}) || grid.ran != before || second.Version == first.Version {
		t.Fatalf("repeat program selection: %v, %+v, %d evaluations", err, second.Work, grid.ran)
	}
	if len(second.Asked) != 1 || second.Asked[0].Declared.GetName() != "run/m0000" {
		t.Fatal("program selection shared mutable actions")
	}
	retainedWrite(t, root, "m0000/main.go", "package library\n")
	gone, err := run(target)
	if err == nil || !strings.Contains(err.Error(), "there is no program") || len(gone.Needed) != 0 || grid.ran == before {
		t.Fatalf("removed program: %v, %v, %d evaluations", labels(gone.Needed), err, grid.ran)
	}
}

func TestProgramRequiresTheGridForAnEvaluation(t *testing.T) {
	root, plugins, files := sessionFixture(t, 1)
	s, err := NewSession(plugins, RetentionLimits{8192, 8 << 20}, 1, &Answers{}, takesNoSource)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	src := retainedTake(t, files, root)
	run := func(session *Session) error {
		_, err := session.Program(t.Context(), src, typev1.Profile_PROFILE_DEVELOPMENT, nil, "//m0000")
		return err
	}
	if err := run(s); !errors.Is(err, errNoGrid) {
		t.Fatal(err)
	}
	if err := run(buildingSession(t)); err != nil {
		t.Fatal(err)
	}
}

func TestProgramReportsOnlyFailuresItReaches(t *testing.T) {
	root := retainedFixture(t, 2)
	s, files := buildSession(t, root)
	s.Evaluating(heldRoot, "", (&goListing{failing: "m0001"}).run)
	src := retainedTake(t, files, root)
	if _, err := s.Program(t.Context(), src, typev1.Profile_PROFILE_DEVELOPMENT, nil, "//m0000"); err != nil {
		t.Fatal(err)
	}
	refused, err := s.Program(t.Context(), src, typev1.Profile_PROFILE_DEVELOPMENT, nil, "//m0001:go.run/m0001")
	if err == nil || !strings.Contains(err.Error(), "errors parsing go.mod") || len(refused.Needed) > 0 {
		t.Fatalf("missing program masked the evaluation failure: %v, %v", labels(refused.Needed), err)
	}
}
