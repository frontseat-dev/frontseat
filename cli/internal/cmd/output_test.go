package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func (d *daemonOf) CreateBuild(context.Context, *buildv1.CreateBuildRequest) (*buildv1.CreateBuildResponse, error) {
	return &buildv1.CreateBuildResponse{Build: &buildv1.Build{Id: "build_1"}}, nil
}

func TestBuildAndTestReportProgressWithoutBuryingFailures(t *testing.T) {
	for _, name := range []string{"build", "test", "generate"} {
		for _, mode := range []string{"auto", "plain", "quiet", "verbose", "json"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				events := ended()
				events[0].GetActionFinished().GetResult().Provenance = buildv1.Provenance_PROVENANCE_GRID_CACHE
				d := &daemonOf{events: events, printed: map[string][]string{"//greet:go.lint": {"bad\x1b[2J"}}}
				args := []string{name}
				switch mode {
				case "quiet", "verbose":
					args = append(args, "--"+mode)
				case "plain", "json":
					args = append(args, "--output", mode)
				}
				got, code, err := run(t, d, args...)
				if err != nil || code != 1 || strings.Contains(got, "\x1b") || !strings.Contains(got, "BUILD_FAILURE") {
					t.Fatalf("code %d, %v, %q", code, err, got)
				}
				if mode == "json" {
					lines := strings.Split(strings.TrimSpace(got), "\n")
					if len(lines) != len(events) {
						t.Fatal(got)
					}
					for _, line := range lines {
						if !json.Valid([]byte(line)) {
							t.Fatal(line)
						}
					}
					if !strings.Contains(got, "actionFinished") || !strings.Contains(complaints.String(), `bad\x1b`) {
						t.Fatal(got, complaints.String())
					}
					return
				}
				if !strings.Contains(got, `bad\x1b`) || !strings.Contains(got, "FAILED  //greet:go.lint") || strings.Contains(got, "//greet:go.compile") != (mode == "verbose") {
					t.Fatal(got)
				}
				if strings.Contains(got, "Planning") != (mode == "auto" || mode == "plain") {
					t.Fatal(got)
				}
			})
		}
	}
}

func TestInvalidDisplayOptionsAskNoDaemon(t *testing.T) {
	for _, args := range [][]string{{"build", "--quiet", "--verbose"}, {"test", "--verbose", "--output=json"}, {"build", "--output=bad"}, {"query", "-o", "xml"}, {"generate", "-q", "-v"}, {"test", "-o", "json", "-v"}} {
		d := &daemonOf{}
		if _, code, err := run(t, d, args...); err == nil || code != 2 || d.asked.Load() != 0 {
			t.Errorf("%v: %v, %d, calls %d", args, err, code, d.asked.Load())
		}
	}
}

func TestSharedBuildFlags(t *testing.T) {
	for _, name := range []string{"build", "test", "generate", "run"} {
		cmd, _, err := rootCmd.Find([]string{name})
		if err != nil || cmd.Flags().Lookup("config") == nil || cmd.Flags().Lookup("profile") != nil {
			t.Errorf("%s config flags", name)
		}
		if name == "run" {
			continue
		}
		for flag, short := range map[string]string{"output": "o", "watch": "w", "verbose": "v", "quiet": "q"} {
			if f := cmd.Flags().Lookup(flag); f == nil || f.Shorthand != short {
				t.Errorf("%s --%s needs -%s", name, flag, short)
			}
		}
	}
}

func TestRetiredFlagsAndInvalidConfigStopBeforeDiscovery(t *testing.T) {
	original := directory
	defer func() { directory = original }()
	directory = func() (string, error) { t.Fatal("invalid flags reached discovery"); return "", nil }
	for _, args := range [][]string{{"build", "--profile", "production"}, {"query", "--json"}, {"build", "--config="}, {"run", "--config", "staging", "gateway"}} {
		if code, err := Execute(t.Context(), args); err == nil || code != ExitUsage {
			t.Errorf("%v: %d, %v", args, code, err)
		}
	}
}
