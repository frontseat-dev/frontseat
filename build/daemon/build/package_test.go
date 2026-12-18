package build

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// leaving is a grid that leaves each output an action asks for as a
// file, of a digest that says which output it is.
type leaving struct{ scripted }

func (l leaving) Execute(ctx context.Context, action exec.Action) (exec.Result, error) {
	result, err := l.scripted.Execute(ctx, action)
	if err != nil || installs(action) || listing(action) {
		return result, err
	}
	for output := range result.Outputs {
		// What is named a tree is left as a directory, whatever its
		// action said it would be.
		result.Outputs[output] = exec.Held{Digest: exec.Digest{Hash: strings.Repeat("a", 64-len(output)%10) + strings.Repeat("b", len(output)%10), Size: int64(len(output))}, Directory: strings.HasSuffix(strings.TrimSuffix(output, "/"), "tree")}
	}
	return result, nil
}

// trees is a grid that leaves files as leaving does, brings each where
// the daemon is as bringing does, and lists every directory it left as
// holding the files it is told, or answers the error it is told.
type trees struct {
	bringing
	files map[string]exec.Held
	err   error
}

func (g trees) List(context.Context, exec.Held) (map[string]exec.Held, error) {
	return g.files, g.err
}

// heldFile is a file the grid holds, by a digest that says which it is.
func heldFile(which string) exec.Held {
	return exec.Held{Digest: exec.Digest{Hash: strings.Repeat("c", 64-len(which)) + which, Size: int64(len(which))}}
}

// both is a catalog file at a repository's root of a System, both,
// grouped as it says.
func both(grouping string) string {
	return "apiVersion: backstage.io/v1alpha1\nkind: System\nmetadata:\n  name: both\nspec:\n  owner: team\n  frontseat:\n    release:\n      grouping: " + grouping + "\n"
}

// packing is a Component's catalog file whose action pack leaves the
// outputs it is told, and whose actions are followed by those it is told
// besides, written as a catalog file writes them.
func packing(name, system, outputs, besides string) string {
	member := ""
	if system != "" {
		member = "  system: " + system + "\n"
	}
	return "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name + "\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n" + member + "  frontseat:\n    actions:\n      pack:\n        command: [tool, pack]\n        outputs: " + outputs + "\n        kind: package\n" + besides
}

// systemReleased plans and makes a release of the System both, and
// returns it once it has ended.
func systemReleased(t *testing.T, s *releaseService) *buildv1.Release {
	t.Helper()
	ctx := context.Background()
	asked := &buildv1.PlanReleaseRequest{Entities: []*typev1.EntityRef{entity.Proto(entity.New("system", "", "both"))}}
	planned, err := s.PlanRelease(ctx, asked)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateRelease(ctx, &buildv1.CreateReleaseRequest{Entities: asked.GetEntities(), Etag: planned.GetPlan().GetEtag()})
	if err != nil {
		t.Fatal(err)
	}
	return releaseEnded(t, s, created.GetRelease().GetId())
}

// listed says a unit's artifacts as entity:name=label, in their order.
func listed(unit *buildv1.ReleasedUnit) string {
	var all []string
	for _, each := range unit.GetArtifacts() {
		all = append(all, each.GetEntity().GetName()+":"+each.GetName()+"="+each.GetLabel())
	}
	return strings.Join(all, " ")
}

// packagedSource writes, into a remote of releasingClients, an action of
// each entity's own that makes what it ships, and one beside it that is
// no package.
func packagedSource(t *testing.T, twice bool) func(remote string) {
	return func(remote string) {
		t.Helper()
		for _, name := range []string{"greet", "log"} {
			left := name
			if twice {
				left = "same"
			}
			write(t, remote, name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      pack:\n        command: [tool, pack]\n        outputs: [out/"+left+"-linux-amd64, out/"+left+".tgz]\n        kind: package\n      notes:\n        command: [tool, notes]\n        outputs: [out/notes.txt]\n")
		}
	}
}

// A release lists what it built to ship: each file a package of a unit
// that moves left, by its own name, with the sha256 and the size the
// grid holds of it, the action that left it and the Component it
// belongs to. What an action that is
// no package left is none of it, nor what a unit the release does not
// move would ship.
func TestAReleaseListsWhatItsPackagesLeft(t *testing.T) {
	t.Parallel()
	c, _ := releasingClients(t, leaving{}, "release/1.0", packagedSource(t, false))
	_, release := releasedAlone(t, c, "greet")
	var listed []string
	for _, each := range release.GetUnits()[0].GetArtifacts() {
		if len(each.GetDigest().GetHash()) != 64 || each.GetDigest().GetSizeBytes() == 0 || each.GetLabel() != "//services/greet:custom.pack" || entity.FromProto(each.GetEntity()) != entity.New("", "", "greet") {
			t.Errorf("an artifact is listed as %v", each)
		}
		listed = append(listed, each.GetName())
	}
	if got := strings.Join(listed, " "); got != "greet-linux-amd64 greet.tgz" {
		t.Errorf("the release lists %q; want greet's two files, in the order of their names, and nothing of log or of what is no package", got)
	}
}

// An artifact is its entity's: two Components of one release that each
// leave a file of one name each ship theirs, listed under each, in the
// order of their entities. Two files of one name of one Component could
// not both be shipped: the release fails saying which, and tags nothing,
// whether one package left both or two did. The control is the
// Component beside them, released alone.
func TestTwoArtifactsOfOneNameFailTheReleaseBeforeItTagsOnlyWhereOneEntityLeftBoth(t *testing.T) {
	t.Parallel()
	c, clone := releasingClients(t, leaving{}, "release/1.0", func(remote string) {
		write(t, remote, "catalog-info.yaml", both("synced"))
		for _, name := range []string{"greet", "log"} {
			write(t, remote, name+"/catalog-info.yaml", packing(name, "both", "[out/same.tgz]", ""))
		}
	})
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	together := systemReleased(t, s)
	if together.GetState() != buildv1.Release_STATE_SUCCEEDED || len(together.GetUnits()) != 1 || tagsOf(t, clone) != "both/v1.0.0" {
		t.Fatalf("a release of two Components that each leave same.tgz ended %v (%s) with the tags %q", together.GetState(), together.GetFailure(), tagsOf(t, clone))
	}
	if got, want := listed(together.GetUnits()[0]), "greet:same.tgz=//services/greet:custom.pack log:same.tgz=//services/log:custom.pack"; got != want {
		t.Errorf("the release lists %q, want %q", got, want)
	}
	again := "      again:\n        command: [tool, again]\n        outputs: [out/darwin/tool]\n        kind: package\n"
	for name, greet := range map[string]string{
		"one package":  packing("greet", "", "[out/linux/tool, out/darwin/tool]", ""),
		"two packages": packing("greet", "", "[out/linux/tool]", again),
	} {
		c, clone := releasingClients(t, leaving{}, "release/1.0", func(remote string) {
			write(t, remote, "greet/catalog-info.yaml", greet)
			write(t, remote, "log/catalog-info.yaml", packing("log", "", "[out/log.tgz]", ""))
		})
		greetRefusedLogMade(t, c, clone, name, "are each left as greet's artifact named tool")
	}
}

// greetRefusedLogMade releases greet, which fails saying what it is
// told and tags nothing, and then, the control, log, which is made.
func greetRefusedLogMade(t *testing.T, c clients, clone, name, says string) {
	t.Helper()
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	failed := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if failed.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(failed.GetFailure(), says) || !strings.Contains(failed.GetFailure(), "nothing is tagged") || tagsOf(t, clone) != "" {
		t.Errorf("%s: the release ended %v (%s) with the tags %q; want %q", name, failed.GetState(), failed.GetFailure(), tagsOf(t, clone), says)
	}
	if control := releaseEnded(t, s, releaseBegun(t, s, "log").GetId()); control.GetState() != buildv1.Release_STATE_SUCCEEDED {
		t.Errorf("%s: the control ended %v (%s)", name, control.GetState(), control.GetFailure())
	}
}

// What an entity says it ships for reaches the plugin that builds it:
// a release of a Go module with a program builds that program for each
// platform its entity names, and lists each as a file of its own. The
// control is the module beside it, whose entity names none.
func TestAReleaseBuildsAProgramForEachPlatformItsEntityShipsFor(t *testing.T) {
	t.Parallel()
	c, _ := releasingClients(t, leaving{}, "release/1.0", func(remote string) {
		for _, name := range []string{"greet", "log"} {
			write(t, remote, name+"/cmd/hi/main.go", "package main\n\nfunc main() {}\n")
		}
		write(t, remote, "greet/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    platforms: [linux/amd64, darwin/arm64]\n")
	})
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	for unit, want := range map[string]string{
		"greet": "hi-darwin-arm64=//services/greet:go.package/hi-darwin-arm64 hi-linux-amd64=//services/greet:go.package/hi-linux-amd64",
		"log":   "",
	} {
		release := releaseEnded(t, s, releaseBegun(t, s, unit).GetId())
		if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 {
			built, _ := c.builds.DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: release.GetBuildId()})
			t.Fatalf("the release of %s ended %v (%s) with %v; its build: %s", unit, release.GetState(), release.GetFailure(), release.GetUnits(), built.GetBuild().GetFailure())
		}
		var listed []string
		for _, each := range release.GetUnits()[0].GetArtifacts() {
			listed = append(listed, each.GetName()+"="+each.GetLabel())
		}
		if got := strings.Join(listed, " "); got != want {
			t.Errorf("the release of %s lists %q, want %q", unit, got, want)
		}
	}
}

// A package that leaves a directory ships each file within it, named by
// its path from the directory, whether it said a directory or a file.
// One that holds a link, or no file, or a file where another file of
// its Component is, ships nothing: the release fails saying which, and
// tags nothing. The control is the Component beside it, released
// alone.
func TestAPackageThatLeavesADirectoryShipsEachFileWithinIt(t *testing.T) {
	t.Parallel()
	within := map[string]exec.Held{"lib/greet.jar": heldFile("1"), "greet.pom": heldFile("2")}
	for name, c := range map[string]struct {
		outputs string
		grid    trees
		says    string
	}{
		"a directory said":            {"[out/tree/]", trees{files: within}, ""},
		"a directory where a file is": {"[out/tree]", trees{files: within}, ""},
		"a link within":               {"[out/tree/]", trees{err: errors.New("generated output contains a symbolic link at lib")}, "//services/greet:custom.pack left services/greet/out/tree, whose files could not be listed: generated output contains a symbolic link at lib; nothing is tagged"},
		"a file where one within is":  {"[out/lib, out/tree/]", trees{files: within}, "is left as greet's artifact named lib, by //services/greet:custom.pack, and services/greet/out/tree/lib/greet.jar as one within it"},
		"two names in other cases":    {"[out/tree/]", trees{files: map[string]exec.Held{"README": heldFile("1"), "readme": heldFile("2")}}, "are each left as greet's artifact named"},
		"no file within":              {"[out/tree/]", trees{files: map[string]exec.Held{}}, "//services/greet:custom.pack left the directory services/greet/out/tree, which holds no file to ship; nothing is tagged"},
	} {
		c2, clone := releasingClients(t, c.grid, "release/1.0", func(remote string) {
			write(t, remote, "greet/catalog-info.yaml", packing("greet", "", c.outputs, ""))
			write(t, remote, "log/catalog-info.yaml", packing("log", "", "[out/log.tgz]", ""))
		})
		if c.says != "" {
			greetRefusedLogMade(t, c2, clone, name, c.says)
			continue
		}
		{
			s := &releaseService{graph: c2.daemon.releases.graph, releases: c2.daemon.releases}
			release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
			if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 {
				t.Errorf("%s: the release ended %v (%s)", name, release.GetState(), release.GetFailure())
				continue
			}
			if got, want := listed(release.GetUnits()[0]), "greet:greet.pom=//services/greet:custom.pack greet:lib/greet.jar=//services/greet:custom.pack"; got != want {
				t.Errorf("%s: the release lists %q, want %q", name, got, want)
			}
			for _, each := range release.GetUnits()[0].GetArtifacts() {
				if want := within[each.GetName()]; each.GetDigest().GetHash() != want.Digest.Hash || each.GetDigest().GetSizeBytes() != want.Digest.Size {
					t.Errorf("%s: %s is listed by %v, want the digest the grid holds of it", name, each.GetName(), each.GetDigest())
				}
			}
		}
	}
}
