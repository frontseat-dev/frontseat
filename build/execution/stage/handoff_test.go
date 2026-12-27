package stage

import (
	"context"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
)

// Staging only needs a reference to installed tools. This test does not execute
// a command; the API spec exercises the actual worker's source comparison.
type stagedInstall struct{}

func (stagedInstall) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	outputs := map[string]execution.Held{}
	for _, output := range action.Outputs {
		outputs[output] = execution.Held{Digest: execution.Digest{Hash: strings.Repeat("0", 64), Size: 1}, Directory: true}
	}
	return execution.Result{Outputs: outputs}, nil
}

// installed is a provisioner whose tools are installed already, on a
// platform of the workers'.
func installed() *tools.Provisioner {
	return &tools.Provisioner{Executor: stagedInstall{}, Platform: map[string]string{"OSFamily": "Linux", "ISA": "aarch64"}}
}

// inputsOf is what an action is given of a snapshot, with nothing
// handed to it.
func inputsOf(t *testing.T, snapshot *source.Snapshot, action plan.Action) []string {
	t.Helper()
	staged, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return staged.Inputs
}

// fetching stages action over snapshot, its tools installed, with an
// asset service of its own; it returns the service and what was staged.
func fetching(t *testing.T, snapshot *source.Snapshot, action plan.Action) (*fetched, execution.Action) {
	t.Helper()
	service := &fetched{}
	staged, err := Of(t.Context(), snapshot, nil, action, installed(), service, nil)
	if err != nil {
		t.Fatal(err)
	}
	return service, staged
}

func TestHandedSourcesCannotOverwriteAtOneDestination(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"left/own.txt": "left", "right/own.txt": "right"})
	for _, destination := range []string{".deps/shared", ".deps/./shared", ".deps/other"} {
		action := plan.Action{
			Declared: &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"cmp", ".deps/shared/own.txt", ".deps/other/own.txt"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			Handed: []plan.Handed{
				{Root: "left", Patterns: []string{"own.txt"}, Into: ".deps/shared"},
				{Root: "right", Patterns: []string{"own.txt"}, Into: destination},
			},
		}
		staged, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		if destination == ".deps/other" {
			if err != nil || len(staged.Copies) != 2 {
				t.Fatalf("separate-placement control: %v %+v", err, staged.Copies)
			}
		} else if err == nil || !strings.Contains(err.Error(), "more than one directory") {
			t.Errorf("lost a declared dependency at %q: copies=%+v, err=%v", destination, staged.Copies, err)
		}
	}
}

// What one directory provides as several dependencies at one place is
// staged together: every file each selects is there, once. A package of
// a JavaScript workspace is handed its configuration and a sibling's
// sources so, each its workspace root's. The control is each alone,
// which stages its own files and not the other's.
func TestDependenciesOfOneDirectoryAtOnePlaceAreStagedTogether(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"portal/package.json": "{}", "portal/packages/plugin/index.ts": "x", "portal/packages/app/index.ts": "y"})
	configuration := plan.Handed{Root: "portal", Patterns: []string{"package.json"}, Into: ".deps/portal"}
	sibling := plan.Handed{Root: "portal", Patterns: []string{"packages/plugin/**"}, Into: ".deps/portal"}
	staged := func(handed ...plan.Handed) []string {
		action := plan.Action{
			ProjectRoot: "portal/packages/app",
			Declared:    &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			Handed:      handed,
		}
		got, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Copies) != 1 {
			t.Fatalf("staged %d copies, want one place: %+v", len(got.Copies), got.Copies)
		}
		for _, copied := range got.Copies {
			return slices.Sorted(slices.Values(copied.Files))
		}
		return nil
	}
	if got, want := staged(sibling, configuration), []string{"package.json", "packages/plugin/index.ts"}; !slices.Equal(got, want) {
		t.Errorf("together, staged %q; want %q", got, want)
	}
	if got, want := staged(configuration), []string{"package.json"}; !slices.Equal(got, want) {
		t.Errorf("the configuration alone staged %q; want %q", got, want)
	}
}

// What an action is handed of its own repository at its provider's own
// directory ({root}) is that repository's files where they are: it is
// given them as its own inputs, beside its own sources, at the
// repository's root and beneath it alike, and nothing is copied over
// them. The control: what is handed elsewhere is a copy, as before.
func TestWhatIsHandedOfItsOwnRepositoryWhereItIsIsReadAsItsOwnInputs(t *testing.T) {
	for _, workspace := range []string{"", "portal"} {
		within := func(file string) string { return path.Join(workspace, file) }
		snapshot := sourcetest.Taken(t, map[string]string{within("package.json"): "{}", within("packages/plugin/index.ts"): "x", within("packages/app/index.ts"): "y"})
		action := plan.Action{
			ProjectRoot: within("packages/app"),
			Sources:     []pattern.Group{{Directory: within("packages/app"), Patterns: []string{"**"}}},
			Declared:    &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			Handed: []plan.Handed{
				{Root: workspace, Patterns: []string{"package.json"}, Into: "../.."},
				{Root: workspace, Patterns: []string{"packages/plugin/**"}, Into: "../.."},
			},
		}
		staged, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		if err != nil {
			t.Fatalf("%q: %v", workspace, err)
		}
		if len(staged.Copies) != 0 {
			t.Errorf("%q: copied %+v over the repository's own files", workspace, staged.Copies)
		}
		want := []string{within("package.json"), within("packages/app/index.ts"), within("packages/plugin/index.ts")}
		if got := slices.Sorted(slices.Values(staged.Inputs)); !slices.Equal(got, want) {
			t.Errorf("%q: given %q, want %q", workspace, got, want)
		}
		// The control: handed elsewhere, it is a copy.
		action.Handed = []plan.Handed{{Root: workspace, Patterns: []string{"package.json"}, Into: ".deps"}}
		staged, err = Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		if err != nil || len(staged.Copies) != 1 {
			t.Errorf("%q: handed elsewhere, copies %+v, %v; want one", workspace, staged.Copies, err)
		}
	}
}

// What a plugin writes for an action is never put where a file it is
// given of the source is: one would replace the other without a word.
func TestNothingWrittenStandsInPlaceOfASourceFile(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"go.mod": "module a.com/x\n"})
	for _, at := range []string{"go.mod", "go.work"} {
		action := plan.Action{
			Sources:  []pattern.Group{{Patterns: []string{"go.mod"}}},
			Declared: &pluginv1.Action{Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
			Arranged: []plan.Arranged{{Path: at, Content: []byte("go 1.21\n")}},
		}
		_, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
		switch {
		case at == "go.work" && err != nil:
			t.Errorf("a file beside the source was refused: %v", err)
		case at == "go.mod" && (err == nil || !strings.Contains(err.Error(), "a file it is given")):
			t.Errorf("a file written over the source go.mod was not refused: %v", err)
		}
	}
}

// fetched stands in for the asset service: it answers each URL with a
// digest of the checksum asked for.
type fetched struct{ asked []string }

// unchecked is the digest the stand-in answers an unchecked ask with.
var unchecked = strings.Repeat("c4", 32)

func (f *fetched) Fetch(_ context.Context, url, sum string) (execution.Digest, error) {
	f.asked = append(f.asked, url+" "+sum)
	if sum == "" {
		sum = unchecked
	}
	return execution.Digest{Hash: sum, Size: 7}, nil
}

func (f *fetched) Forget() {}

// A shared fetch that downloads is given what the asset service fetched,
// by digest, beside its home, and a command of the host's that unpacks
// each into its home with no network; its files of the home are written
// there. Without an asset service, it is refused by name.
func TestADownloadingFetchIsGivenWhatWasFetchedAndUnpacksItOffline(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	sum := strings.Repeat("8f", 32)
	action := plan.Action{
		Declared: &pluginv1.Action{
			Name: "fetch/itoa@1.0.18", Files: []*pluginv1.File{{Path: "~/.cargo/vendor/itoa-1.0.18/.cargo-checksum.json", Content: []byte("{}")}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{Downloads: []*pluginv1.Download{{Url: "https://static.crates.io/crates/itoa/1.0.18/download", Sha256: sum, Into: "~/.cargo/vendor/"}}}}, Outputs: []*pluginv1.Output{{Path: "~/.cargo/vendor/itoa-1.0.18/"}},
		},
	}
	service, staged := fetching(t, snapshot, action)
	if service.asked == nil || service.asked[0] != "https://static.crates.io/crates/itoa/1.0.18/download "+sum {
		t.Errorf("the asset service was asked %v", service.asked)
	}
	archive := ".frontseat/downloads/" + sum
	if held := staged.Held[archive]; held.Digest.Hash != sum || held.Directory {
		t.Errorf("held at %s: %+v; want the fetched file", archive, held)
	}
	if _, there := staged.Written[".frontseat/home/.cargo/vendor/itoa-1.0.18/.cargo-checksum.json"]; !there {
		t.Errorf("the checksum file is not written in the home: %v", keysOf(staged.Written))
	}
	script := strings.Join(staged.Arguments, " ")
	switch {
	case !strings.Contains(script, "tar -xzkf"):
		t.Errorf("the command does not unpack: %q", staged.Arguments)
	case !strings.Contains(script, " "+archive+" .frontseat/home/.cargo/vendor"):
		t.Errorf("the command does not name the archive and its directory: %q", staged.Arguments)
	case networked(staged):
		t.Errorf("the command has the network, and needs none: %q", staged.Arguments)
	}
	if len(staged.Outputs) != 1 || staged.Outputs[0] != ".frontseat/home/.cargo/vendor/itoa-1.0.18" {
		t.Errorf("outputs %v", staged.Outputs)
	}
	// The control: the daemon has no asset service.
	_, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "grid.assets") {
		t.Errorf("without an asset service: %v; want a refusal naming grid.assets", err)
	}
}

func keysOf(written map[string]execution.Written) []string {
	out := make([]string, 0, len(written))
	for at := range written {
		out = append(out, at)
	}
	return out
}

// A shared fetch that cuts parts out of what it downloads asks for the
// whole unchecked, there being no checksum of it, is given it by the
// digest the asset service answered with, and runs a command of the
// host's that cuts each part out, checks it and keeps it in its home,
// with no network.
func TestAFetchThatCutsPartsIsGivenTheWholeUncheckedAndChecksEachPartOffline(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	address := "https://packages.wolfi.dev/os/aarch64/busybox-1.37.0-r50.apk"
	control, data := strings.Repeat("1a", 20), strings.Repeat("2b", 32)
	within := "~/.cache/dev.chainguard.go-apk/https%3A%2F%2Fpackages.wolfi.dev%2Fos/aarch64/busybox-1.37.0-r50/"
	action := plan.Action{
		Declared: &pluginv1.Action{
			Name: "fetch/packages.wolfi.dev/os/aarch64/busybox-1.37.0-r50", Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{Downloads: []*pluginv1.Download{{Url: address, Parts: []*pluginv1.Part{
				{Offset: 647, Length: 982, Sha1: control, Path: within + control + ".ctl.tar.gz"},
				{Offset: 1629, Length: 1301, Sha256: data, Path: within + data + ".dat.tar.gz"},
			}}}}}, Outputs: []*pluginv1.Output{{Path: within}},
		},
	}
	service, staged := fetching(t, snapshot, action)
	if len(service.asked) != 1 || service.asked[0] != address+" " {
		t.Errorf("the asset service was asked %q; want the address once, with no checksum", service.asked)
	}
	whole := ".frontseat/downloads/" + unchecked
	if held := staged.Held[whole]; held.Digest.Hash != unchecked || held.Directory {
		t.Errorf("held at %s: %+v; want what the asset service answered with", whole, held)
	}
	home := ".frontseat/home/.cache/dev.chainguard.go-apk/https%3A%2F%2Fpackages.wolfi.dev%2Fos/aarch64/busybox-1.37.0-r50/"
	script := strings.Join(staged.Arguments, " ")
	for _, want := range []string{
		"\"$4sum\"",
		" " + whole + " 647 982 sha1 " + control + " " + home + control + ".ctl.tar.gz " + address,
		" " + whole + " 1629 1301 sha256 " + data + " " + home + data + ".dat.tar.gz " + address,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the command lacks %q: %q", want, staged.Arguments)
		}
	}
	if strings.Contains(script, "tar -xzkf") {
		t.Errorf("the command unpacks, and nothing is to be unpacked: %q", staged.Arguments)
	}
	if networked(staged) {
		t.Errorf("the command has the network, and needs none: %q", staged.Arguments)
	}
}

// A shared fetch of what its lock holds whole, a signing key, has no
// command and downloads nothing: it asks the asset service for nothing,
// its file is written in its home, where its output is, and it runs the
// host's command, which places nothing, with no network.
func TestAFetchOfWhatItsLockHoldsWholeLeavesItsFilesAndReachesNothing(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	const within = "~/.cache/dev.chainguard.go-apk/https%3A%2F%2Fpackages.wolfi.dev%2F/os/wolfi-signing.rsa.pub/"
	action := plan.Action{
		Declared: &pluginv1.Action{
			Name: "fetch/packages.wolfi.dev/os/wolfi-signing.rsa.pub", Files: []*pluginv1.File{{Path: within + "locked.etag", Content: []byte("key")}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}, Outputs: []*pluginv1.Output{{Path: within}},
		},
	}
	provisioner := installed()
	service := &fetched{}
	// With no asset service at all, too: it downloads nothing.
	for _, downloads := range []download.Fetcher{service, nil} {
		staged, err := Of(t.Context(), snapshot, nil, action, provisioner, downloads, nil)
		if err != nil {
			t.Fatal(err)
		}
		home := ".frontseat/home/.cache/dev.chainguard.go-apk/https%3A%2F%2Fpackages.wolfi.dev%2F/os/wolfi-signing.rsa.pub"
		if written, there := staged.Written[home+"/locked.etag"]; !there || string(written.Content) != "key" {
			t.Errorf("the key is not written in the home: %v", keysOf(staged.Written))
		}
		if len(staged.Outputs) != 1 || staged.Outputs[0] != home {
			t.Errorf("outputs %v", staged.Outputs)
		}
		if networked(staged) {
			t.Errorf("the command has the network, and needs none: %q", staged.Arguments)
		}
		if last := staged.Arguments[len(staged.Arguments)-1]; last != "sh" {
			t.Errorf("the command is given %q to place, and there is nothing to place", last)
		}
	}
	if len(service.asked) != 0 {
		t.Errorf("the asset service was asked %q", service.asked)
	}
}

// networked says whether a staged command reaches the network: it is
// sent to the runner sandboxes that reach it (network=egress).
func networked(staged execution.Action) bool {
	return staged.Platform[execution.NetworkProperty] == execution.Egress
}

func TestOnlyAFetchAskingForCurrentDataIsFresh(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	for _, fresh := range []bool{false, true} {
		action := plan.Action{Declared: &pluginv1.Action{
			Name:    "fetch/advisories",
			Command: &pluginv1.Command{Arguments: []string{"audit"}},
			Kind:    &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{Fresh: fresh}},
		}}
		_, staged := fetching(t, snapshot, action)
		if staged.Fresh != fresh {
			t.Fatalf("fetch with fresh=%t staged with fresh=%t", fresh, staged.Fresh)
		}
	}
}

type registryEnv string

func (r registryEnv) Execute(context.Context, execution.Action) (execution.Result, error) {
	return execution.Result{Stdout: []byte("/root\n" + r)}, nil
}

func TestArchiveRespectsRepositoryRegistry(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"mise.toml": "[env]\nFOO='bar'\n"})
	d := &pluginv1.Download{Url: "https://registry.npmjs.org/pkg/-/pkg.tgz", File: "~/.npm-archives/pkg.tgz", Sha512: strings.Repeat("ab", 64)}
	a := plan.Action{Declared: &pluginv1.Action{Outputs: []*pluginv1.Output{{Path: d.File, Optional: true}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{Downloads: []*pluginv1.Download{d}}}}}
	for env, n := range map[string]int{`{}`: 1, `{"PNPM_CONFIG_REGISTRY":"https://mirror/"}`: 0, `{"npm_config_registry":"https://mirror/"}`: 0, `{"NPM_CONFIG_REGISTRY":"https://registry.npmjs.org/"}`: 1} {
		p := installed()
		p.Executor = registryEnv(env)
		f := &fetched{}
		result, err := Archive(t.Context(), snapshot, a, p, f)
		if err != nil || len(f.asked) != n || len(result.Outputs) != n {
			t.Fatalf("%s: requests %v, result %+v, err %v", env, f.asked, result, err)
		}
	}
}
