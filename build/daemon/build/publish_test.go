package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/core/refusal"
	"github.com/frontseat-dev/frontseat/sdk/go"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/commits"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
)

// bringing is a grid that leaves files, and brings one where the daemon
// is: its content says which it is.
type bringing struct{ leaving }

func (bringing) Materialize(_ context.Context, held exec.Held, into string) error {
	return os.WriteFile(into, []byte("the file "+held.Digest.Hash[60:]+"\n"), 0o644)
}

// publisher is a tool that publishes: it writes down, in a file named for
// the tag it is told, how it was run (each file it is given by its path
// from the directory of what it is given), what it was given of where
// the daemon runs, where it runs, the files it finds there and the sums
// it is given; and fails where it is told to, printing its token.
const publisher = `out="$1/$(echo "$2" | tr / _)"; tag="$2"; notes="$4"; shift 2; { echo "$tag"; for each in "$@"; do case "$each" in */given/*) echo "${each#*/given/}";; *) echo "${each##*/}";; esac; done; echo "token=${RELEASE_TOKEN-unset} other=${OTHER_TOKEN-unset} home=${HOME##*/}"; echo "notes=$(cat "$notes")"; echo "in=${PWD#*/given}"; ls; for each in "$@"; do case "$each" in */checksums.txt) cat "$each";; esac; done; } > "$out"; if [ -n "$FAILS" ]; then echo "refused $RELEASE_TOKEN"; exit 3; fi`

// publishingSource writes, into a remote of releasingRemote, greet
// with what it ships and an action that publishes it, into a directory.
func publishingSource(t *testing.T, into string, fails bool, atRoot bool) func(remote string) {
	failing := ""
	if fails {
		failing = "        inherit-environment: [RELEASE_TOKEN, OTHER_TOKEN, FAILS]\n"
	}
	publish := "      release:\n        command: [sh, -c, '" + publisher + "', publish, " + into + ", '{frontseat.tag}', '{frontseat.version}', '{frontseat.notes}', '{frontseat.remote}', 'prerelease={frontseat.prerelease}', '{frontseat.artifacts}']\n        kind: publish\n"
	if !fails {
		publish += "        inherit-environment: [RELEASE_TOKEN, OTHER_TOKEN]\n"
	}
	publish += failing
	return func(remote string) {
		t.Helper()
		own := publish
		if atRoot {
			own = ""
			write(t, remote, "catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: System\nmetadata:\n  name: both\nspec:\n  owner: team\n  frontseat:\n    release:\n      grouping: independent\n    actions:\n"+publish)
		}
		for _, name := range []string{"greet", "log"} {
			system := ""
			if atRoot {
				system = "  system: both\n"
			}
			actions := "    actions:\n      pack:\n        command: [tool, pack]\n        outputs: [out/" + name + "-linux-amd64, out/" + name + ".tgz]\n        kind: package\n"
			if name == "greet" {
				actions += own
			}
			write(t, remote, name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n"+system+"  frontseat:\n"+actions)
		}
	}
}

func readAt(t *testing.T, into, name string) string {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(into, name))
	if err != nil {
		return ""
	}
	return string(got)
}

// A release publishes what it shipped: once its tags are pushed, the
// action of its unit that publishes is run where the daemon is, told
// the release, given the unit's artifacts, each beneath the namespace
// and the name of its Component, with their sums beside them, run in the
// directory of its own Component's, and given what it names of where the
// daemon runs that the daemon was told it may be: one it names that the
// daemon was not told is not given, nor anything else of the daemon's.
// No build runs it, and pointed at, it is refused by name.
func TestAReleasePublishesWhatItShippedWhereTheDaemonIs(t *testing.T) {
	into := t.TempDir()
	t.Setenv("RELEASE_TOKEN", "a-token-of-this-tests")
	t.Setenv("OTHER_TOKEN", "another-of-this-tests")
	c, clone, remote := givenACheckoutWith(t, bringing{}, "release/1.0", publishingSource(t, into, false, false), 3)
	c.daemon.releases.graph.builds.given = []string{"RELEASE_TOKEN"}
	// A build is of everything, and publishes nothing.
	if ended := wait(t, c.builds, create(t, c.builds).GetId()); ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS || readAt(t, into, "greet_v1.0.0") != "" {
		t.Fatalf("a build ended %s, and published %q", ended.GetExitCode(), readAt(t, into, "greet_v1.0.0"))
	}
	refusal := ""
	if pointed, err := c.builds.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{Targets: []string{"//greet:custom.release"}}); err != nil {
		refusal = err.Error()
	} else if ended := wait(t, c.builds, pointed.GetBuild().GetId()); ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		refusal = ended.GetFailure()
	}
	if !strings.Contains(refusal, "publishes, which no build runs") || readAt(t, into, "greet_v1.0.0") != "" {
		t.Errorf("a build pointed at what publishes says %q, and published %q", refusal, readAt(t, into, "greet_v1.0.0"))
	}
	s, release := releasedAlone(t, c, "greet")
	published := release.GetUnits()[0].GetPublishes()
	if len(published) != 1 || published[0].GetLabel() != "//greet:custom.release" || published[0].GetFailure() != "" {
		t.Errorf("the unit says it was published as %v", published)
	}
	got := strings.Split(strings.TrimSpace(readAt(t, into, "greet_v1.0.0")), "\n")
	want := []string{
		// How it was run: the release, then the sums and each artifact,
		// by its path.
		"greet/v1.0.0", "1.0.0", "notes.md", remoteOf(t, clone)[strings.LastIndex(remoteOf(t, clone), "/")+1:], "prerelease=false", "checksums.txt", "default/greet/greet-linux-amd64", "default/greet/greet.tgz",
		// What it was given of where the daemon runs.
		"token=a-token-of-this-tests other=unset home=home",
	}
	if len(got) < len(want)+1 || strings.Join(got[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("it was run as\n%s\nwant it to begin\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rest := strings.Join(got[len(want):], "\n")
	// The notes, where it ran, its Component's files there and nothing
	// else, and their sums, by their base names, as it is given them as
	// arguments.
	if !strings.HasPrefix(rest, "notes=") || !strings.Contains(rest, "\nin=/default/greet\ngreet-linux-amd64\ngreet.tgz\n") || strings.Count(rest, "  greet") != 2 || strings.Contains(rest, "log") {
		t.Errorf("it found where it ran, and in the sums:\n%s", rest)
	}
	for _, artifact := range release.GetUnits()[0].GetArtifacts() {
		if !strings.Contains(rest+"\n", artifact.GetDigest().GetHash()+"  "+artifact.GetName()+"\n") {
			t.Errorf("the sums do not hold %s as the release lists it:\n%s", artifact.GetName(), rest)
		}
	}
	if tagsOf(t, remote) != "greet/v1.0.0" {
		t.Errorf("the remote has the tags %q", tagsOf(t, remote))
	}
	// log has nothing that publishes: its release is as it ever was.
	if plain := releaseEnded(t, s, releaseBegun(t, s, "log").GetId()); plain.GetState() != buildv1.Release_STATE_SUCCEEDED || len(plain.GetUnits()[0].GetPublishes()) != 0 || readAt(t, into, "log_v1.0.0") != "" {
		t.Errorf("a release of a unit with nothing that publishes ended %v (%s), published %v", plain.GetState(), plain.GetFailure(), plain.GetUnits()[0].GetPublishes())
	}
}

// A publish that fails fails its release, which says which on the unit
// with what the tool printed, whatever it was given of where the daemon
// runs left out; the tags stay pushed.
func TestAPublishThatFailsFailsTheReleaseAndItsTagsStay(t *testing.T) {
	into := t.TempDir()
	t.Setenv("RELEASE_TOKEN", "a-token-of-this-tests")
	t.Setenv("FAILS", "yes")
	c, _, remote := givenACheckoutWith(t, bringing{}, "release/1.0", publishingSource(t, into, true, false), 3)
	c.daemon.releases.graph.builds.given = []string{"RELEASE_TOKEN", "FAILS"}
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if release.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(release.GetFailure(), "//greet:custom.release of greet could not be published; every tag is pushed") {
		t.Fatalf("the release ended %v (%s)", release.GetState(), release.GetFailure())
	}
	published := release.GetUnits()[0].GetPublishes()
	if len(published) != 1 || !strings.Contains(published[0].GetFailure(), "exit status 3") || !strings.Contains(published[0].GetFailure(), "refused …") {
		t.Errorf("the unit says it was published as %v", published)
	}
	if whole := release.String(); strings.Contains(whole, "a-token-of-this-tests") {
		t.Errorf("the release repeats the token: %s", whole)
	}
	if tagsOf(t, remote) != "greet/v1.0.0" {
		t.Errorf("the remote has the tags %q, want the release's tag still", tagsOf(t, remote))
	}
}

// What publishes and is owned by no entity, as at a repository's root,
// publishes each unit of its repository that moves, one at a time, each
// with its own artifacts and under its own tag, run in the directory
// that holds them all.
func TestAPublishNoEntityOwnsPublishesEachUnitOfItsRepository(t *testing.T) {
	t.Parallel()
	into := t.TempDir()
	c, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", publishingSource(t, into, false, true), 3)
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet", "log").GetId())
	if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 2 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	for _, name := range []string{"greet", "log"} {
		other := map[string]string{"greet": "log", "log": "greet"}[name]
		got := readAt(t, into, name+"_v1.0.0")
		if !strings.HasPrefix(got, name+"/v1.0.0\n") || !strings.Contains(got, "\ndefault/"+name+"/"+name+".tgz\n") || !strings.Contains(got, "\nin=\nchecksums.txt\ndefault\n") || strings.Contains(got, other+".tgz") {
			t.Errorf("%s was published as\n%s", name, got)
		}
	}
	for _, unit := range release.GetUnits() {
		if len(unit.GetPublishes()) != 1 || unit.GetPublishes()[0].GetLabel() != "//:custom.release" || unit.GetPublishes()[0].GetFailure() != "" {
			t.Errorf("%s says it was published as %v", unit.GetEntity().GetName(), unit.GetPublishes())
		}
	}
}

// A publish that names {frontseat.artifacts} is given them as files of
// one directory, as a forge's release holds them: where two of the
// files it would be given share a base name, as two Components' files of
// one name, or a file named as the file of sums, the release fails
// before anything is tagged, naming both. The controls are the same
// release published by what names no artifact, which is made, and run
// in the directory of its own Component's artifacts, where the other's
// are not; and a release of the System whose files are named apart,
// which is published with each.
func TestTwoFilesOfOneBaseNameAreRefusedWhereAPublishIsGivenThemAll(t *testing.T) {
	t.Parallel()
	attaches := "      release:\n        command: [sh, -c, 'exit 0', publish, '{frontseat.artifacts}']\n        kind: publish\n"
	lists := func(into string) string {
		return "      release:\n        command: [sh, -c, 'ls > \"$1/own\"; ls .. > \"$1/beside\"', publish, " + into + "]\n        kind: publish\n"
	}
	for name, c := range map[string]struct {
		greet, log string
		says       string
	}{
		"two Components' files": {"[out/same.tgz]", "[out/same.tgz]", "default/greet/same.tgz and default/log/same.tgz are each given as same.tgz to //greet:custom.release, which is given them all; nothing is tagged"},
		"the file of sums":      {"[out/checksums.txt]", "[out/log.tgz]", "checksums.txt and default/greet/checksums.txt are each given as checksums.txt to //greet:custom.release, which is given them all; nothing is tagged"},
	} {
		into := t.TempDir()
		source := func(publish string) func(remote string) {
			return func(remote string) {
				write(t, remote, "catalog-info.yaml", both("synced"))
				write(t, remote, "greet/catalog-info.yaml", packing("greet", "both", c.greet, publish))
				write(t, remote, "log/catalog-info.yaml", packing("log", "both", c.log, ""))
			}
		}
		refused, checkout, _ := givenACheckoutWith(t, bringing{}, "release/1.0", source(attaches), 3)
		s := &releaseService{graph: refused.daemon.releases.graph, releases: refused.daemon.releases}
		if release := systemReleased(t, s); release.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(release.GetFailure(), c.says) || tagsOf(t, checkout) != "" {
			t.Errorf("%s: the release ended %v (%s) with the tags %q; want %q", name, release.GetState(), release.GetFailure(), tagsOf(t, checkout), c.says)
		}
		control, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", source(lists(into)), 3)
		s = &releaseService{graph: control.daemon.releases.graph, releases: control.daemon.releases}
		release := systemReleased(t, s)
		if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 || len(release.GetUnits()[0].GetPublishes()) != 1 {
			t.Errorf("%s: the control ended %v (%s) with %v", name, release.GetState(), release.GetFailure(), release.GetUnits())
			continue
		}
		if own, beside := readAt(t, into, "own"), readAt(t, into, "beside"); own != strings.Trim(c.greet[5:], "]")+"\n" || beside != "greet\nlog\n" {
			t.Errorf("%s: the control ran beside %q, among %q; want greet's own alone, among each Component's", name, own, beside)
		}
	}
	into := t.TempDir()
	apart, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", func(remote string) {
		write(t, remote, "catalog-info.yaml", both("synced"))
		write(t, remote, "greet/catalog-info.yaml", packing("greet", "both", "[out/greet.tgz]", "      release:\n        command: [sh, -c, 'for each in \"$@\"; do echo \"${each#*/given/}\"; done > \"$0/given\"', "+into+", '{frontseat.artifacts}']\n        kind: publish\n"))
		write(t, remote, "log/catalog-info.yaml", packing("log", "both", "[out/log.tgz]", ""))
	}, 3)
	s := &releaseService{graph: apart.daemon.releases.graph, releases: apart.daemon.releases}
	if release := systemReleased(t, s); release.GetState() != buildv1.Release_STATE_SUCCEEDED || readAt(t, into, "given") != "checksums.txt\ndefault/greet/greet.tgz\ndefault/log/log.tgz\n" {
		t.Errorf("a release of files named apart ended %v (%s), and was published given\n%s", release.GetState(), release.GetFailure(), readAt(t, into, "given"))
	}
}

// A package that leaves what a publish could not be given, as a file
// within a directory it leaves named as an option is, fails the release
// before anything is tagged, where something publishes. The controls are
// the same package where nothing does, which ships, and one whose file
// within is hidden, which is published.
func TestAnArtifactAPublishCannotBeGivenFailsTheReleaseBeforeItTags(t *testing.T) {
	t.Parallel()
	grid := trees{files: map[string]exec.Held{"lib/--repo": heldFile("1"), "greet.jar": heldFile("2")}}
	publishes := "      release:\n        command: [sh, -c, 'exit 0']\n        kind: publish\n"
	source := func(publishes string) func(remote string) {
		return func(remote string) {
			write(t, remote, "greet/catalog-info.yaml", packing("greet", "", "[out/tree/]", publishes))
		}
	}
	c, clone, _ := givenACheckoutWith(t, grid, "release/1.0", source(publishes), 3)
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if release.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(release.GetFailure(), "//greet:custom.pack left what cannot be published: the artifact lib/--repo has a part that begins as an option does; nothing is tagged") || tagsOf(t, clone) != "" {
		t.Errorf("the release ended %v (%s) with the tags %q", release.GetState(), release.GetFailure(), tagsOf(t, clone))
	}
	control, _, _ := givenACheckoutWith(t, grid, "release/1.0", source(""), 3)
	if _, shipped := releasedAlone(t, control, "greet"); len(shipped.GetUnits()[0].GetArtifacts()) != 2 {
		t.Errorf("the control shipped %v", shipped.GetUnits()[0].GetArtifacts())
	}
	hidden, _, _ := givenACheckoutWith(t, trees{files: map[string]exec.Held{"lib/.hidden": heldFile("1"), "greet.jar": heldFile("2")}}, "release/1.0", source(publishes), 3)
	if _, published := releasedAlone(t, hidden, "greet"); len(published.GetUnits()[0].GetPublishes()) != 1 || published.GetUnits()[0].GetPublishes()[0].GetFailure() != "" {
		t.Errorf("a file within that is hidden was published as %v", published.GetUnits()[0].GetPublishes())
	}
}

// A publish of a Component that shipped nothing runs in the directory of
// its artifacts all the same, which holds none, beside the others'.
func TestAPublishOfAComponentThatShippedNothingRunsInItsOwnDirectory(t *testing.T) {
	t.Parallel()
	into := t.TempDir()
	c, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", func(remote string) {
		write(t, remote, "catalog-info.yaml", both("synced"))
		write(t, remote, "greet/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  system: both\n  frontseat:\n    actions:\n      release:\n        command: [sh, -c, 'echo \"${PWD#*/given}\" > \"$0/in\"; ls > \"$0/own\"; ls .. > \"$0/beside\"', "+into+"]\n        kind: publish\n")
		write(t, remote, "log/catalog-info.yaml", packing("log", "both", "[out/log.tgz]", ""))
	}, 3)
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	if release := systemReleased(t, s); release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()[0].GetPublishes()) != 1 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	if in, own, beside := readAt(t, into, "in"), readAt(t, into, "own"), readAt(t, into, "beside"); in != "/default/greet\n" || own != "" || beside != "greet\nlog\n" {
		t.Errorf("it ran in %q, beside %q, among %q", in, own, beside)
	}
}

// summed is a grid that leaves and lists files as trees does, and brings
// each where the daemon is holding what its digest says: its sha256 is
// the digest's hash.
type summed struct {
	trees
	contents map[string]string
}

func (g summed) Materialize(_ context.Context, held exec.Held, into string) error {
	return os.WriteFile(into, []byte(g.contents[held.Digest.Hash]), 0o644)
}

// summing is a grid whose directories each hold the files named, each
// holding its own name.
func summing(names ...string) summed {
	g := summed{trees: trees{files: map[string]exec.Held{}}, contents: map[string]string{}}
	for _, name := range names {
		sum := sha256.Sum256([]byte(name))
		hash := hex.EncodeToString(sum[:])
		g.files[name], g.contents[hash] = exec.Held{Digest: exec.Digest{Hash: hash, Size: int64(len(name))}}, name
	}
	return g
}

// A publish given its artifacts as arguments, as a forge's release takes
// them, is given checksums.txt by their base names, as the forge holds
// them: sha256sum checks it against the files as they would be
// downloaded, side by side. The control is a publish that names no
// artifact, whose checksums.txt names each by its path from the
// directory of what it is given.
func TestAPublishGivenItsArtifactsAsArgumentsIsGivenTheirSumsByTheirBaseNames(t *testing.T) {
	t.Parallel()
	downloads := `out="$0"; mkdir "$out/flat"; for each in "$@"; do cp "$each" "$out/flat/"; done; cd "$out/flat" && if command -v sha256sum >/dev/null; then sha256sum -c checksums.txt; else shasum -a 256 -c checksums.txt; fi > "$out/checked" 2>&1; echo $? > "$out/status"`
	for name, c := range map[string]struct {
		command string
		says    func(into string) string
		want    string
	}{
		"given them all": {"[sh, -c, '" + downloads + "', {into}, '{frontseat.artifacts}']", func(into string) string { return readAt(t, into, "status") + readAt(t, into, "flat/checksums.txt") }, "0\n" + summing("greet.pom").files["greet.pom"].Digest.Hash + "  greet.pom\n" + summing("lib/greet.jar").files["lib/greet.jar"].Digest.Hash + "  greet.jar\n"},
		"given none":     {"[sh, -c, 'cat ../../checksums.txt > \"$0/sums\"', {into}]", func(into string) string { return readAt(t, into, "sums") }, summing("greet.pom").files["greet.pom"].Digest.Hash + "  default/greet/greet.pom\n" + summing("lib/greet.jar").files["lib/greet.jar"].Digest.Hash + "  default/greet/lib/greet.jar\n"},
	} {
		into := t.TempDir()
		c2, _, _ := givenACheckoutWith(t, summing("lib/greet.jar", "greet.pom"), "release/1.0", func(remote string) {
			write(t, remote, "greet/catalog-info.yaml", packing("greet", "", "[out/tree/]", "      release:\n        command: "+strings.ReplaceAll(c.command, "{into}", into)+"\n        kind: publish\n"))
		}, 3)
		if _, release := releasedAlone(t, c2, "greet"); len(release.GetUnits()[0].GetPublishes()) != 1 || release.GetUnits()[0].GetPublishes()[0].GetFailure() != "" {
			t.Errorf("%s: the unit says it was published as %v", name, release.GetUnits()[0].GetPublishes())
			continue
		}
		if got := c.says(into); got != c.want {
			t.Errorf("%s: it was given\n%s\nwant\n%s(what sha256sum said: %s)", name, got, c.want, readAt(t, into, "checked"))
		}
	}
}

// A publish is given what a directory a package left holds, each file at
// its path beneath its Component's directory, with its sum.
func TestAPublishIsGivenEachFileOfADirectoryAPackageLeftAtItsPath(t *testing.T) {
	t.Parallel()
	into := t.TempDir()
	grid := trees{files: map[string]exec.Held{"lib/greet.jar": heldFile("1"), "greet.pom": heldFile("2")}}
	c, _, _ := givenACheckoutWith(t, grid, "release/1.0", func(remote string) {
		write(t, remote, "greet/catalog-info.yaml", packing("greet", "", "[out/tree/]", "      release:\n        command: [sh, -c, 'find . -type f | sort > \"$0/found\"; cat ../../checksums.txt > \"$0/sums\"', "+into+"]\n        kind: publish\n"))
	}, 3)
	if _, release := releasedAlone(t, c, "greet"); len(release.GetUnits()[0].GetPublishes()) != 1 || release.GetUnits()[0].GetPublishes()[0].GetFailure() != "" {
		t.Fatalf("the unit says it was published as %v", release.GetUnits()[0].GetPublishes())
	}
	if found := readAt(t, into, "found"); found != "./greet.pom\n./lib/greet.jar\n" {
		t.Errorf("it found where it ran\n%s", found)
	}
	if sums := readAt(t, into, "sums"); sums != heldFile("2").Digest.Hash+"  default/greet/greet.pom\n"+heldFile("1").Digest.Hash+"  default/greet/lib/greet.jar\n" {
		t.Errorf("it was given the sums\n%s", sums)
	}
}

// The GitHub plugin's publish is run by a release for the unit it
// tagged, as any action that publishes is: a repository that lists the
// plugin and pins GitHub's command line is published with it. The grid
// of this test holds no tool, so the publish fails for want of gh, on
// the unit, and the tag stays pushed. No build runs it. A repository
// that lists the plugin and pins no gh is refused before anything is
// built or tagged; the control is the repository without the plugin.
func TestTheGitHubPluginsPublishIsRunByARelease(t *testing.T) {
	t.Parallel()
	listing := func(plugins string, pinned bool) func(remote string) {
		return func(remote string) {
			if pinned {
				testpins.Own(t, remote)
			}
			write(t, remote, "frontseat.yaml", "plugins:\n  go: {}\n  backstage: {}\n  release: {}\n"+plugins)
		}
	}
	c, _, remote := givenACheckoutWith(t, bringing{}, "release/1.0", listing("  github: {}\n", true), 4)
	if ended := wait(t, c.builds, create(t, c.builds).GetId()); ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		t.Fatalf("a build ended %s (%s)", ended.GetExitCode(), ended.GetFailure())
	}
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if release.GetState() != buildv1.Release_STATE_FAILED || len(release.GetUnits()) != 1 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	published := release.GetUnits()[0].GetPublishes()
	if len(published) != 1 || published[0].GetLabel() != "//:github.publish" || !strings.Contains(published[0].GetFailure(), "gh") {
		t.Errorf("the unit says it was published as %v", published)
	}
	if tagsOf(t, remote) != "greet/v1.0.0" {
		t.Errorf("the remote has the tags %q", tagsOf(t, remote))
	}
	unpinned, bare, _ := givenACheckoutWith(t, bringing{}, "release/1.0", listing("  github: {}\n", false), 4)
	if ended := wait(t, unpinned.builds, create(t, unpinned.builds).GetId()); ended.GetExitCode() == buildv1.ExitCode_EXIT_CODE_SUCCESS || !strings.Contains(ended.GetFailure(), "pins no gh") || tagsOf(t, bare) != "" {
		t.Errorf("a build of a repository that pins no gh ended %s (%s), with the tags %q", ended.GetExitCode(), ended.GetFailure(), tagsOf(t, bare))
	}
	control, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", listing("", false), 3)
	if _, plain := releasedAlone(t, control, "greet"); len(plain.GetUnits()[0].GetPublishes()) != 0 {
		t.Errorf("without the plugin the unit says it was published as %v", plain.GetUnits()[0].GetPublishes())
	}
}

// A release from a workspace whose plan something publishes is refused
// by name, before anything is built or tagged: what publishes runs where
// the daemon is, a workspace's sandbox, which reaches no forge. A release
// there of a unit nothing publishes is still made, and so is the first
// release from a checkout given the daemon, which publishes: the
// controls.
func TestAReleaseFromAWorkspaceThatWouldPublishIsRefusedBeforeItBuilds(t *testing.T) {
	t.Parallel()
	into := t.TempDir()
	c, clone := releasingClients(t, bringing{}, "release/1.0", publishingSource(t, into, false, false))
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	ctx := context.Background()
	_, _, err := releaseAsked(t, s, "greet")
	if reason, domain := frontseat.Reason(err); connect.CodeOf(err) != connect.CodeUnimplemented || reason != "PUBLISH_NOT_SERVED" || domain != refusal.Build || !strings.Contains(err.Error(), "//services/greet:custom.release publishes") {
		t.Errorf("a release from a workspace that would publish: %v (%s, %s), want UNIMPLEMENTED, PUBLISH_NOT_SERVED, naming what publishes", err, reason, domain)
	}
	if listed, err := c.builds.ListBuilds(ctx, &buildv1.ListBuildsRequest{}); err != nil || len(listed.GetBuilds()) != 0 {
		t.Errorf("the refused release built %v (%v)", listed.GetBuilds(), err)
	}
	if tagsOf(t, clone) != "" || readAt(t, into, "greet_v1.0.0") != "" {
		t.Errorf("the refused release left the tags %q and published %q", tagsOf(t, clone), readAt(t, into, "greet_v1.0.0"))
	}
	if _, plain := releasedAlone(t, c, "log"); len(plain.GetUnits()[0].GetPublishes()) != 0 || tagsOf(t, remoteOf(t, clone)) != "log/v1.0.0" {
		t.Errorf("a release from the workspace of what nothing publishes was published as %v, with the tags %q", plain.GetUnits()[0].GetPublishes(), tagsOf(t, remoteOf(t, clone)))
	}
	given, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", publishingSource(t, into, false, false), 3)
	if _, published := releasedAlone(t, given, "greet"); len(published.GetUnits()[0].GetPublishes()) != 1 || readAt(t, into, "greet_v1.0.0") == "" {
		t.Errorf("a release from a checkout given the daemon was published as %v", published.GetUnits()[0].GetPublishes())
	}
}

// A prerelease its unit tags is published only by what says what a
// prerelease is: an action that publishes it and names nothing of
// {frontseat.prerelease} would publish it as a release, so that release
// is refused by name, UNIMPLEMENTED with PUBLISH_NOT_SERVED, before
// anything is built or tagged. The control is the same prerelease
// published by an action that names it: it is tagged, pushed and
// published, told it is a prerelease.
func TestATaggedPrereleaseIsPublishedOnlyByWhatNamesAPrerelease(t *testing.T) {
	t.Parallel()
	for _, names := range []bool{false, true} {
		into := t.TempDir()
		written := func(remote string) {
			publishingSource(t, into, false, false)(remote)
			catalog := readAt(t, remote, "greet/catalog-info.yaml")
			catalog = strings.Replace(catalog, "  frontseat:\n", "  frontseat:\n    release:\n      prerelease-tag: true\n", 1)
			if !names {
				catalog = strings.Replace(catalog, ", 'prerelease={frontseat.prerelease}'", "", 1)
			}
			write(t, remote, "greet/catalog-info.yaml", catalog)
		}
		c, checkout, remote := givenACheckoutWith(t, bringing{}, "main", written, 3)
		s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
		ctx := context.Background()
		planned, created, err := releaseAsked(t, s, "greet")
		if unit := planned.GetUnits()[0]; !unit.GetPrerelease() || unit.GetTag() == "" {
			t.Fatalf("greet was planned as %v; want a prerelease it tags", unit)
		}
		if !names {
			if reason, domain := frontseat.Reason(err); connect.CodeOf(err) != connect.CodeUnimplemented || reason != "PUBLISH_NOT_SERVED" || domain != refusal.Build || !strings.Contains(err.Error(), "//greet:custom.release publishes") {
				t.Errorf("a tagged prerelease published by what names no prerelease: %v (%s, %s), want UNIMPLEMENTED, PUBLISH_NOT_SERVED, naming what publishes", err, reason, domain)
			}
			if listed, err := c.builds.ListBuilds(ctx, &buildv1.ListBuildsRequest{}); err != nil || len(listed.GetBuilds()) != 0 {
				t.Errorf("the refused prerelease built %v (%v)", listed.GetBuilds(), err)
			}
			if tagsOf(t, checkout) != "" || tagsOf(t, remote) != "" {
				t.Errorf("the refused prerelease left the tags %q, and the remote %q", tagsOf(t, checkout), tagsOf(t, remote))
			}
			continue
		}
		if err != nil {
			t.Fatalf("a tagged prerelease published by what names a prerelease was refused: %v", err)
		}
		release := releaseEnded(t, s, created.GetRelease().GetId())
		if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 || len(release.GetUnits()[0].GetTags()) != 1 {
			t.Fatalf("the prerelease ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
		}
		tag := release.GetUnits()[0].GetTags()[0].GetName()
		if tagsOf(t, remote) != tag || !strings.Contains(readAt(t, into, strings.ReplaceAll(tag, "/", "_")), "\nprerelease=true\n") {
			t.Errorf("the remote has the tags %q, want %q, and it was published as\n%s", tagsOf(t, remote), tag, readAt(t, into, strings.ReplaceAll(tag, "/", "_")))
		}
	}
}

// An entity's own publish is told the entity's version, its flavour
// last, as what it built was; its unit's tag has none. The control is
// the same release of greet with no flavour, which
// TestAReleasePublishesWhatItShippedWhereTheDaemonIs tells 1.0.0.
func TestAnEntitysOwnPublishIsToldItsFlavouredVersion(t *testing.T) {
	into := t.TempDir()
	written := publishingSource(t, into, false, false)
	c, _, _ := givenACheckoutWith(t, bringing{}, "release/1.0", func(remote string) {
		written(remote)
		write(t, remote, "greet/catalog-info.yaml", string(readFile(t, remote, "greet/catalog-info.yaml"))+"    release:\n      flavour: -jre\n")
	}, 3)
	releasedAlone(t, c, "greet")
	if got := strings.Split(readAt(t, into, "greet_v1.0.0"), "\n"); len(got) < 2 || got[0] != "greet/v1.0.0" || got[1] != "1.0.0-jre" {
		t.Errorf("the publish was run as %q, want the tag greet/v1.0.0 and the version 1.0.0-jre", got)
	}
}

// recordingGH is a grid that brings files as bringing does, and brings
// every tool's tree as one holding a gh that does what `gh release
// create --verify-tag` asks of the forge: that the tag is there, at the
// remote it is told (--repo), or it creates nothing and fails. It writes
// down what it was asked and what the remote answered.
type recordingGH struct {
	bringing
	record string
}

func (g recordingGH) Materialize(ctx context.Context, held exec.Held, into string) error {
	if !held.Directory {
		return g.bringing.Materialize(ctx, held, into)
	}
	if err := os.MkdirAll(filepath.Join(into, "bin"), 0o755); err != nil {
		return err
	}
	gh := `#!/bin/sh
tag=$3; repo=; verify=no; prev=
for each in "$@"; do [ "$prev" = --repo ] && repo=$each; [ "$each" = --verify-tag ] && verify=yes; prev=$each; done
echo "$1 $2 $tag verify=$verify" >> ` + g.record + `
if [ "$verify" = yes ]; then git ls-remote --exit-code "$repo" "refs/tags/$tag" "refs/tags/$tag^{}" >> ` + g.record + ` || { echo "tag $tag was not found on the remote" >&2; exit 1; }; fi
`
	return os.WriteFile(filepath.Join(into, "bin", "gh"), []byte(gh), 0o755)
}

// The GitHub plugin's publish, `gh release create --verify-tag`, is
// given the annotated tag a release writes, record and all: once it is
// pushed the forge has it, as the tag it is, and gh, told the plugin's
// own arguments, finds it there. Where the daemon runs here, on another
// platform than the test grid's workers, the release refuses to run gh
// itself, after its tag is pushed, so the recording gh is run with what
// the plugin declares. The control is the same gh asked of a tag the
// remote has not, which it refuses.
func TestTheGitHubPluginsPublishVerifiesTheAnnotatedTagAReleaseWrites(t *testing.T) {
	t.Parallel()
	record := filepath.Join(t.TempDir(), "gh")
	grid := recordingGH{record: record}
	c, checkout, remote := givenACheckoutWith(t, grid, "release/1.0", func(remote string) {
		testpins.Own(t, remote)
		write(t, remote, "frontseat.yaml", "plugins:\n  go: {}\n  backstage: {}\n  release: {}\n  github: {}\n")
	}, 4)
	s := &releaseService{graph: c.daemon.releases.graph, releases: c.daemon.releases}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if len(release.GetUnits()) != 1 || len(release.GetUnits()[0].GetPublishes()) != 1 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	head := commits.Git(t, checkout, "rev-parse", "HEAD")
	object := commits.Git(t, remote, "rev-parse", "refs/tags/greet/v1.0.0")
	if commits.Git(t, remote, "cat-file", "-t", "greet/v1.0.0") != "tag" || object == head {
		t.Fatalf("the remote holds greet/v1.0.0 as no annotated tag")
	}
	evaluated, err := c.daemon.releases.graph.evaluated(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, action := range evaluated.Actions {
		if action.Label.String() == "//:github.publish" {
			declared = action.Declared.GetCommand().GetArguments()
		}
	}
	if len(declared) < 3 || declared[0] != "gh" || !slices.Contains(declared, "--verify-tag") {
		t.Fatalf("the GitHub plugin publishes with %q", declared)
	}
	filled := strings.NewReplacer("{frontseat.tag}", "greet/v1.0.0", "{frontseat.remote}", "file://"+remote, "{frontseat.notes}", "/dev/null", "{frontseat.prerelease}", "false")
	var args []string
	for _, each := range declared[1:] {
		if each != "{frontseat.artifacts}" {
			args = append(args, filled.Replace(each))
		}
	}
	gh := filepath.Join(t.TempDir(), "tree")
	if err := grid.Materialize(context.Background(), exec.Held{Directory: true}, gh); err != nil {
		t.Fatal(err)
	}
	if out, err := osexec.Command(filepath.Join(gh, "bin", "gh"), args...).CombinedOutput(); err != nil {
		t.Fatalf("gh, told the plugin's arguments, failed: %v: %s", err, out)
	}
	asked := readAt(t, filepath.Dir(record), filepath.Base(record))
	if !strings.Contains(asked, "release create greet/v1.0.0 verify=yes") || !strings.Contains(asked, object+"\trefs/tags/greet/v1.0.0\n") || !strings.Contains(asked, head+"\trefs/tags/greet/v1.0.0^{}") {
		t.Errorf("gh was asked and answered:\n%s", asked)
	}
	// The control: asked of a tag the remote has not, it refuses.
	if out, err := osexec.Command(filepath.Join(gh, "bin", "gh"), "release", "create", "greet/v9.0.0", "--repo", "file://"+remote, "--verify-tag").CombinedOutput(); err == nil {
		t.Errorf("gh verified a tag the remote has not: %s", out)
	}
}
