package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// Cache hits can hide invalidation. Compare keys even if the grid ran nothing.
func TestIncrementalBenchmarkCountsChangedAddedAndRemovedActions(t *testing.T) {
	action := func(label, hash string) *buildv1.ActionResult {
		return &buildv1.ActionResult{Label: label, Kept: &buildv1.KeptResult{ActionDigest: &buildv1.Digest{Hash: hash}}}
	}
	before := []*buildv1.ActionResult{action("same", "a"), action("changed", "b"), action("removed", "c")}
	after := []*buildv1.ActionResult{action("added", "c"), action("changed", "d"), action("same", "a")}
	if got := changedActions(actionDigests(t, before), actionDigests(t, after)); got != 3 {
		t.Fatalf("changed %d actions, want 3", got)
	}
	if got := changedActions(actionDigests(t, before), actionDigests(t, before)); got != 0 {
		t.Fatalf("unchanged build counted %d changes", got)
	}
}

func actionDigests(t testing.TB, actions []*buildv1.ActionResult) map[string]string {
	t.Helper()
	out := make(map[string]string, len(actions))
	for _, action := range actions {
		label, hash := action.GetLabel(), action.GetKept().GetActionDigest().GetHash()
		if hash == "" || out[label] != "" {
			t.Fatalf("missing digest or duplicate result for %s", label)
		}
		out[label] = hash
	}
	return out
}
func changedActions(left, right map[string]string) int {
	changed := 0
	for label, hash := range right {
		if left[label] != hash {
			changed++
		}
		delete(left, label)
	}
	return changed + len(left)
}

// BenchmarkIncrementalGrid times a completed daemon request on a real grid.
// Restore the baseline between samples. Never flush a shared grid cache.
func BenchmarkIncrementalGrid(b *testing.B) {
	const main = "package main\n\nimport \"example.com/shared\"\n\nfunc main() { println(shared.Value()) }\n"
	const manifest = "module example.com/app\n\ngo 1.27\n\nrequire example.com/shared v0.0.0\n"
	const library = "package shared\n\nfunc Value() int { return 1 }\n"
	for _, edit := range []struct{ name, path, before, after string }{
		{name: "Unchanged"},
		{"README", "README.md", "original\n", "edited\n"},
		{"Body", "app/main.go", main, "package main\n\nimport \"example.com/shared\"\n\nfunc main() { println(shared.Value() + 1) }\n"},
		{"Import", "app/main.go", main, "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/shared\"\n)\n\nfunc main() { fmt.Println(shared.Value()) }\n"},
		{"Dependency", "app/go.mod", manifest, "module example.com/app\n\ngo 1.27\n\nrequire example.com/shared v0.0.1\n"},
		{"SharedImport", "shared/value.go", library, "package shared\n\nimport \"strings\"\n\nfunc Value() int { return strings.Count(\"a\", \"a\") }\n"},
		{"Shared", "shared/value.go", library, "package shared\n\nfunc Value() int { return 2 }\n"},
		{name: "Restart"},
	} {
		b.Run(edit.name, func(b *testing.B) {
			grid := reapitest.Open(b)
			defer func() { grid.Close() }()
			root, state := b.TempDir(), b.TempDir()
			testpins.Go(b, root)
			write(b, root, "README.md", "original\n")
			write(b, root, "shared/value.go", library)
			write(b, root, "shared/go.mod", "module example.com/shared\n\ngo 1.27\n")
			write(b, root, "app/main.go", main)
			write(b, root, "app/go.mod", manifest)
			write(b, root, "peer/main.go", main)
			write(b, root, "peer/go.mod", "module example.com/peer\n\ngo 1.27\n\nrequire example.com/shared v0.0.0\n")
			settled(b, root)
			recorder, signals := recording(b)
			plugins, err := loaded()
			if err != nil {
				b.Fatal(err)
			}
			start := func() *Daemon {
				d, err := newDaemon(configuration{
					Workspace: root, Mounted: true, System: readWith(),
					Executor: grid, Plugins: plugins[:3], Platform: testgrid.Platform(),
					Telemetry: signals, Builds: filepath.Join(state, "runs"),
					Files: filepath.Join(state, "files"), Program: "benchmark",
				})
				if err != nil {
					b.Fatal(err)
				}
				return d
			}
			d := start()
			defer func() { d.Close() }()
			build := func(ctx context.Context) *buildv1.Build {
				b.Helper()
				ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				api := buildService{builds: d.builds}
				created, err := api.CreateBuild(ctx, &buildv1.CreateBuildRequest{})
				if err != nil {
					b.Fatal(err)
				}
				finished, err := api.WaitBuild(ctx, &buildv1.WaitBuildRequest{BuildId: created.GetBuild().GetId()})
				if err != nil {
					b.Fatal(err)
				}
				run := finished.GetBuild()
				if run.GetExitCode() != exitSuccess || run.GetCounts().GetPassed() == 0 {
					if r, err := d.builds.get(run.GetId()); err == nil {
						for _, a := range r.actions() {
							if a.GetMessage() != "" {
								b.Log(a.GetLabel(), a.GetMessage())
							}
						}
					}
					b.Fatalf("build failed: %v %v", run.GetCounts(), run.GetFailure())
				}
				return run
			}
			results := func(run *buildv1.Build) []*buildv1.ActionResult {
				r, err := d.builds.get(run.GetId())
				if err != nil {
					b.Fatal(err)
				}
				return r.actions()
			}
			replace := func(content string) {
				write(b, root, edit.path, content)
				settled(b, filepath.Join(root, edit.path))
			}
			// Prime edited results on the grid, then discard this daemon's
			// graph so no timed request has seen the edit locally.
			if edit.path != "" {
				replace(edit.after)
				build(b.Context())
			}
			var hashes, pluginsCalled, changed, executed int
			b.StopTimer()
			b.ResetTimer()
			for i := range b.N {
				// An undo alone would retain answers for the next edit.
				// Each sample measures the first edit after one warmup.
				if i > 0 || edit.path != "" {
					d.Close()
					if edit.path != "" {
						replace(edit.before)
					}
					state = b.TempDir()
					d = start()
				}
				before := actionDigests(b, results(build(b.Context())))
				if edit.path != "" {
					replace(edit.after)
				}
				if edit.name == "Restart" {
					d.Close()
					// The directory cache belongs to the grid client and dies with the daemon.
					grid.Close()
					grid = reapitest.Open(b)
					d = start()
				}
				recorder.Reset()
				b.StartTimer()
				run := build(b.Context())
				b.StopTimer()
				cost := costOf(b, recorder)
				hashes += cost.readEvaluating + cost.readRunning
				_, count := phases(recorder, 0)
				pluginsCalled += count["plugin"]
				after := actionDigests(b, results(run))
				if edit.name == "Shared" || edit.name == "SharedImport" || edit.name == "Import" {
					check := func(label string, want bool) {
						b.Helper()
						if before[label] == "" || after[label] == "" {
							b.Fatalf("missing %s", label)
						}
						if changed := before[label] != after[label]; changed != want {
							b.Fatalf("%s: %s changed=%t, want %t", edit.name, label, changed, want)
						}
					}
					check("//app:go.list-dependencies", edit.name != "Shared")
					check("//peer:go.list-dependencies", edit.name == "SharedImport")
					check("//shared:go.compile", edit.name != "Import")
				}
				delta := changedActions(before, after)
				if (delta > 0) != (edit.path != "" && edit.name != "README") {
					b.Fatalf("%s changed %d action digests", edit.name, delta)
				}
				changed += delta
				executed += int(run.GetCost().GetActionsExecuted())
			}
			for name, n := range map[string]int{"hashes": hashes, "plugin-calls": pluginsCalled, "changed-actions": changed, "executed": executed} {
				b.ReportMetric(float64(n)/float64(b.N), name+"/op")
			}
		})
	}
}
