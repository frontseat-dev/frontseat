package build

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"github.com/frontseat-dev/frontseat/testsupport/commits"
)

// Each package writes the last argument it was actually given.
type shippingGrid struct{ summed }

func (g shippingGrid) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	result, err := g.summed.Execute(ctx, action)
	if err != nil || (action.Label != "//greet:custom.pack" && action.Label != "//log:custom.pack") {
		return result, err
	}
	value := action.Arguments[len(action.Arguments)-1]
	file, ok := g.files[value]
	if !ok {
		return exec.Result{}, fmt.Errorf("%s received %q", action.Label, action.Arguments)
	}
	for name := range result.Outputs {
		result.Outputs[name] = file
	}
	return result, nil
}

// One repository publisher sees both packages after the tag reaches the
// remote. The intermediate file is needed by the build alone.
func TestOneReleasePublishesVersionedAndUnversionedPackages(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]bool{"ready": false, "dependency fails": true} {
		t.Run(name, func(t *testing.T) {
			into := t.TempDir()
			grid := shippingGrid{summing("1.0.0", "pack")}
			const generate = "//greet:custom.generate"
			if fail {
				grid.fails = []string{generate}
			}
			c, checkout, remote := givenACheckoutWith(t, grid, "release/1.0", func(remote string) {
				write(t, remote, "catalog-info.yaml", both("synced")+`    actions:
      release:
        kind: publish
        command: [sh, -ec, 'echo "$2" >> "$0/calls"; git -C "$1" rev-parse "refs/tags/$3^{commit}" > "$0/head"; shift 3; for file in "$@"; do cp "$file" "$0/"; done', `+into+`, `+remote+`, '{frontseat.version}', '{frontseat.tag}', '{frontseat.artifacts}']
`)
				greet := packing("greet", "both", "[out/program]", `      generate:
        command: [tool, generate]
        outputs: [out/intermediate]
`)
				write(t, remote, "greet/catalog-info.yaml", strings.Replace(greet, "command: [tool, pack]", `command: [tool, '{frontseat.version}']
        versioned: true
        inputs: ["//greet:custom.generate"]`, 1))
				write(t, remote, "log/catalog-info.yaml", packing("log", "both", "[out/module]", ""))
			}, 3)
			release := systemReleased(t, &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases})
			files, err := os.ReadDir(into)
			if err != nil {
				t.Fatal(err)
			}
			if fail {
				if release.GetState() != buildv1.Release_STATE_FAILED || release.GetBuildId() == "" {
					t.Fatal(release)
				}
				actions, err := c.builds.ListBuildActions(t.Context(), &buildv1.ListBuildActionsRequest{BuildId: release.GetBuildId()})
				if err != nil {
					t.Fatal(err)
				}
				var failed []string
				for _, a := range actions.GetActions() {
					if a.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED {
						failed = append(failed, a.GetLabel())
					}
				}
				if len(failed) != 1 || failed[0] != generate {
					t.Fatalf("failed actions %v, want only %s", failed, generate)
				}
				local, pushed := tagsOf(t, checkout), tagsOf(t, remote)
				if local != "" || pushed != "" || len(files) != 0 {
					t.Errorf("local tags %q, pushed tags %q, publisher left %v", local, pushed, files)
				}
				return
			}
			if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 {
				t.Fatal(release)
			}
			unit := release.GetUnits()[0]
			if got := listed(unit); got != "greet:program=//greet:custom.pack log:module=//log:custom.pack" {
				t.Fatalf("shipped %q", got)
			}
			if got := readAt(t, into, "calls"); got != "1.0.0\n" || len(files) != 5 || readAt(t, into, "checksums.txt") == "" {
				t.Errorf("published versions %q, files %v", got, files)
			}
			if got := strings.TrimSpace(readAt(t, into, "head")); got != commits.Git(t, checkout, "rev-parse", "HEAD") {
				t.Errorf("publisher saw remote tag at %q", got)
			}
			contents := map[string]string{"program": "1.0.0", "module": "pack"}
			for _, artifact := range unit.GetArtifacts() {
				want := contents[artifact.GetName()]
				digest := grid.files[want].Digest
				if got := readAt(t, into, artifact.GetName()); got != want || artifact.GetDigest().GetHash() != digest.Hash || artifact.GetDigest().GetSizeBytes() != digest.Size {
					t.Errorf("published %q for %v, want %q with digest %v", got, artifact, want, digest)
				}
			}
		})
	}
}

// Each build gets a fresh command from the same declaration. A held
// dependency contributes its version without inheriting the owner's bump.
func TestAVersionedActionReadsTheHeldProjectAcrossRepositories(t *testing.T) {
	t.Parallel()
	app, lib, other := entity.New("", "", "app"), entity.New("", "", "lib"), entity.New("", "", "other")
	locations := []record.Located{
		{Ref: app, Repository: "services", Root: "app"},
		{Ref: lib, Repository: "tools", Root: "libs"},
		{Ref: other, Repository: "services", Root: "libs"},
	}
	declared := []plan.Action{{Repository: "services", ProjectRoot: "app", Label: model.Label{Path: "services/app"},
		Declared: &pluginv1.Action{Versioned: true, Command: &pluginv1.Command{Arguments: []string{"tool", "{frontseat.version}:{frontseat.version:maven:example:client}"}}}}}
	coordinate := model.Coordinate{Ecosystem: "maven", Name: "example:client"}
	collision := model.Coordinate{Ecosystem: "maven:example", Name: "client"}
	projects := []graph.Project{
		{Repository: "services", Root: "app", Requires: []graph.Requirement{{Coordinate: collision}, {Coordinate: coordinate, Version: "0.0.0"}}},
		{Repository: "services", Root: "libs/client", Provides: []graph.Provide{{Coordinate: collision}}},
		{Repository: "tools", Root: "libs/client", Provides: []graph.Provide{{Coordinate: coordinate}}},
	}
	bind := func(action plan.Action) (evaluate.Evaluation, error) {
		resolved, err := graph.Resolve(projects)
		if err != nil {
			t.Fatal(err)
		}
		e := evaluate.Evaluation{Graph: resolved, Projects: projects, Entities: locations, Actions: []plan.Action{action}}
		err = e.BindVersions()
		return e, err
	}
	for _, command := range []*pluginv1.Command{
		declared[0].Declared.Command,
		{Arguments: []string{"tool"}, Environment: map[string]string{"Version": "{frontseat.version:maven:example:client}"}},
	} {
		action := declared[0]
		action.Declared = &pluginv1.Action{Versioned: true, Command: command}
		e, err := bind(action)
		if err != nil {
			t.Fatal(err)
		}
		production := productionOf(e)
		needs := production.requires()[app]
		members := []entity.Ref{app}
		places := production.closure(members)
		if why, _, err := compared(production, production, places, places, members, nil, nil, "app/v1.0.0"); err != nil || why != "" {
			t.Fatalf("unchanged reference differs: %s (%v)", why, err)
		}
		// The same coordinate can move to another repository without
		// changing the command or the set of action locations.
		projects[2].Repository = "services"
		projects[2].Root = "libs/alternate"
		rebound, err := bind(action)
		projects[2].Repository = "tools"
		projects[2].Root = "libs/client"
		if err != nil {
			t.Fatal(err)
		}
		changed := productionOf(rebound)
		if why, _, err := compared(production, changed, places, changed.closure(members), members, nil, nil, "app/v1.0.0"); err != nil || why == "" {
			t.Fatalf("changing the workspace provider was missed: %s (%v)", why, err)
		}
		if len(needs) != 1 || needs[0] != lib {
			t.Fatalf("version reference alone requires the workspace library, got %v", needs)
		}
	}
	e, err := bind(declared[0])
	if err != nil {
		t.Fatal(err)
	}
	projects[0].Requires[1].Outside = true
	if _, err = bind(declared[0]); err == nil {
		t.Fatal("outside requirement accepted")
	}
	projects[0].Requires[1].Outside = false
	projects = projects[:2]
	if _, err = bind(declared[0]); err == nil {
		t.Fatal("missing provider accepted")
	}
	release := &versions{units: map[string]pluginhost.Version{
		app.String(): {Version: "2.0.0"}, lib.String(): {Version: "1.2.3"}, other.String(): {Version: "9.0.0"},
	}, moves: map[string]bool{app.String(): true}}
	check := func(of *versions, want string) {
		t.Helper()
		got := versioned(e.Actions, locations, of)[0]
		if got.Declared.Command.Arguments[1] != want || got.Fresh != (of != nil) {
			t.Fatalf("got %v fresh=%t, want %s", got.Declared.Command, got.Fresh, want)
		}
	}
	check(release, "2.0.0:1.2.3")
	release.units[lib.String()] = pluginhost.Version{Version: "1.2.4"}
	check(release, "2.0.0:1.2.4")
	check(nil, "0.0.0-dev:0.0.0-dev")
}
