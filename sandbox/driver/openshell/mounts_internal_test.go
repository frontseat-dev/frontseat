package openshell

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestAHostVolumeIsBoundAsItSays(t *testing.T) {
	got, err := mounts(Config{Compute: "podman"}, []driver.Volume{
		{Name: "bb", Kind: driver.Host, Source: "/var/lib/frontseat/bb", Path: "/bb", ReadOnly: true},
		{Name: "slot", Kind: driver.Host, Source: "/var/lib/frontseat/worker/3", Path: "/worker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"podman": map[string]any{"mounts": []any{
		map[string]any{"type": "bind", "source": "/var/lib/frontseat/bb", "target": "/bb", "read_only": true},
		map[string]any{"type": "bind", "source": "/var/lib/frontseat/worker/3", "target": "/worker", "read_only": false},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bound %v, want %v", got, want)
	}
	// It is what the gateway is sent: a protobuf Struct holds it.
	if _, err := structpb.NewStruct(got); err != nil {
		t.Errorf("the driver's configuration is no Struct: %v", err)
	}
}

func TestNoVolumeIsNoDriverConfiguration(t *testing.T) {
	if got, err := mounts(Config{Compute: "podman"}, nil); got != nil || err != nil {
		t.Errorf("no volume gave %v, %v", got, err)
	}
}

func TestAVolumeTheGatewayCannotBindIsRefusedByName(t *testing.T) {
	plain := driver.Volume{Name: "v", Kind: driver.Host, Source: "/a", Path: "/b"}
	for name, c := range map[string]struct {
		compute string
		volume  driver.Volume
		// unsupported is whether it is a capability the gateway does not
		// serve, where it is not what is not well formed.
		unsupported bool
	}{
		"a compute driver that binds nothing": {"kubernetes", plain, true},
		"no compute driver named":             {"", plain, true},
		"an ephemeral volume":                 {"podman", driver.Volume{Name: "v", Kind: driver.Ephemeral, Path: "/b"}, true},
		"a subpath":                           {"podman", driver.Volume{Name: "v", Kind: driver.Host, Source: "/a", Path: "/b", Subpath: "c"}, false},
		"a relative source":                   {"podman", driver.Volume{Name: "v", Kind: driver.Host, Source: "a", Path: "/b"}, false},
		"a source that climbs":                {"podman", driver.Volume{Name: "v", Kind: driver.Host, Source: "/a/../etc", Path: "/b"}, false},
		"a target spelled two ways":           {"podman", driver.Volume{Name: "v", Kind: driver.Host, Source: "/a", Path: "/b/"}, false},
	} {
		// Refused by name, as the one kind it is: a capability the
		// gateway does not serve, or what is not well formed.
		var unsupported *driver.Unsupported
		_, err := mounts(Config{Compute: c.compute}, []driver.Volume{c.volume})
		if err == nil || !strings.Contains(err.Error(), "openshell") {
			t.Errorf("%s: bound, want refused by name (%v)", name, err)
		} else if c.unsupported && (!errors.As(err, &unsupported) || errors.Is(err, driver.ErrInvalid)) {
			t.Errorf("%s: %v, want it refused as a capability not served, and nothing else", name, err)
		} else if !c.unsupported && (!errors.Is(err, driver.ErrInvalid) || errors.As(err, &unsupported)) {
			t.Errorf("%s: %v, want it refused as not well formed, and nothing else", name, err)
		}
	}
	// The control: the same volume, plain, on a binding driver, is bound.
	if _, err := mounts(Config{Compute: "docker"}, []driver.Volume{plain}); err != nil {
		t.Errorf("a plain host volume on docker was refused: %v", err)
	}
}

func TestAGatewayThatBindsSaysItTakesHostVolumes(t *testing.T) {
	if got := volumesOf(Config{Compute: "podman"}); !reflect.DeepEqual(got, []driver.VolumeKind{driver.Host}) {
		t.Errorf("podman takes %v, want host volumes", got)
	}
	if got := volumesOf(Config{Compute: "kubernetes"}); got != nil {
		t.Errorf("kubernetes takes %v, want none", got)
	}
}

func TestWhatIsBoundInIsReadOrWrittenAsItsVolumeSays(t *testing.T) {
	d := &Driver{}
	policy, err := d.policy(driver.Sandbox{Egress: driver.Egress{Block: true}, Volumes: []driver.Volume{
		{Name: "bb", Kind: driver.Host, Source: "/s/bb", Path: "/bb", ReadOnly: true},
		{Name: "slot", Kind: driver.Host, Source: "/s/w", Path: "/worker"},
	}}, fetched{})
	if err != nil {
		t.Fatal(err)
	}
	has := func(list []string, path string) bool {
		for _, each := range list {
			if each == path {
				return true
			}
		}
		return false
	}
	if !has(policy.Filesystem.ReadOnly, "/bb") || has(policy.Filesystem.ReadWrite, "/bb") {
		t.Errorf("/bb is read-only: read %v, written %v", policy.Filesystem.ReadOnly, policy.Filesystem.ReadWrite)
	}
	if !has(policy.Filesystem.ReadWrite, "/worker") {
		t.Errorf("/worker is written: written %v", policy.Filesystem.ReadWrite)
	}
}

// A sandbox that runs one action after another may write what is bound
// into it and nothing else: no working directory, no temporary directory
// one action could leave something in for the next. The control is a
// sandbox that is not so, which keeps both.
func TestAPrivateSandboxWritesWhatIsBoundInAlone(t *testing.T) {
	record := driver.Sandbox{Egress: driver.Egress{Block: true}, Volumes: []driver.Volume{{Name: "slot", Kind: driver.Host, Source: "/s/w/1", Path: "/worker"}}}
	private, err := (&Driver{config: Config{Private: true}}).policy(record, fetched{})
	if err != nil {
		t.Fatal(err)
	}
	if private.Filesystem.IncludeWorkdir {
		t.Error("a private sandbox may write its working directory")
	}
	for _, path := range private.Filesystem.ReadWrite {
		if path != "/worker" && !strings.HasPrefix(path, "/dev/") {
			t.Errorf("a private sandbox may write %s", path)
		}
	}
	// A directory of its image it asks to write is refused, never
	// dropped; the control is the same sandbox where it is not private.
	writes := record
	writes.Writable = []string{"/var/lib/postgresql"}
	if _, err := (&Driver{config: Config{Private: true}}).policy(writes, fetched{}); err == nil {
		t.Error("a private sandbox that asks to write a directory of its image was made")
	}
	if _, err := (&Driver{}).policy(writes, fetched{}); err != nil {
		t.Errorf("the control, not private: %v", err)
	}
	shared, err := (&Driver{}).policy(record, fetched{})
	if err != nil {
		t.Fatal(err)
	}
	if !shared.Filesystem.IncludeWorkdir || !slices.Contains(shared.Filesystem.ReadWrite, "/tmp") {
		t.Errorf("a sandbox that is not private lost its working directory or /tmp: %+v", shared.Filesystem)
	}
}

// A host volume's subpath is bound as the directory it names beneath the
// source, reached through directories alone: one that climbs out, one
// reached through a link, or one that is no directory, is refused, since
// the gateway would bind whatever the link leads to. The control is a
// directory beneath the source, which is bound.
func TestASubpathIsBoundAsTheDirectoryBeneathItsVolume(t *testing.T) {
	source := t.TempDir()
	for _, dir := range []string{"a/b", "elsewhere"} {
		if err := os.MkdirAll(filepath.Join(source, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(source, "elsewhere"), filepath.Join(source, "a", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a", "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	volume := func(subpath string) []driver.Volume {
		return []driver.Volume{{Name: "v", Kind: driver.Host, Source: source, Path: "/b", Subpath: subpath}}
	}
	bound, err := mounts(Config{Compute: "podman"}, volume("a/b"))
	if err != nil {
		t.Fatalf("a directory beneath the volume was refused: %v", err)
	}
	if got := bound["podman"].(map[string]any)["mounts"].([]any)[0].(map[string]any)["source"]; got != filepath.Join(source, "a", "b") {
		t.Errorf("the subpath is bound from %v, want %s", got, filepath.Join(source, "a", "b"))
	}
	for name, subpath := range map[string]string{
		"one that climbs":            "../x",
		"one spelled two ways":       "a//b",
		"one reached through a link": "a/link",
		"one beneath a link":         "a/link/x",
		"one that is no directory":   "a/file",
		"one that is not there":      "a/none",
	} {
		if _, err := mounts(Config{Compute: "podman"}, volume(subpath)); err == nil {
			t.Errorf("%s (%s) was bound", name, subpath)
		}
	}
}

// A service runs as the user it names and writes the directories of its
// image it names, and a gateway's sandbox that may read all its image
// holds reads /. The control is a record that names neither, whose
// sandbox runs as the gateway's own user and writes nothing more.
func TestASandboxRunsAsItsUserAndWritesWhatItNames(t *testing.T) {
	service := driver.Sandbox{User: "70", Writable: []string{"/var/lib/postgresql", "/var/run/postgresql"}}
	held, err := (&Driver{config: Config{ReadAll: true}}).policy(service, fetched{})
	if err != nil {
		t.Fatal(err)
	}
	if held.Process == nil || held.Process.RunAsUser != "70" || held.Process.RunAsGroup != "70" {
		t.Errorf("the service runs as %+v, want user and group 70", held.Process)
	}
	for _, dir := range service.Writable {
		if !slices.Contains(held.Filesystem.ReadWrite, dir) {
			t.Errorf("the service may not write %s: %v", dir, held.Filesystem.ReadWrite)
		}
	}
	if !slices.Equal(held.Filesystem.ReadOnly, []string{"/"}) {
		t.Errorf("a sandbox that may read all its image reads %v", held.Filesystem.ReadOnly)
	}
	plain, err := (&Driver{}).policy(driver.Sandbox{}, fetched{})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Process != nil || slices.Contains(plain.Filesystem.ReadWrite, "/var/lib/postgresql") || slices.Contains(plain.Filesystem.ReadOnly, "/") {
		t.Errorf("a sandbox that names nothing is held to %+v %+v", plain.Process, plain.Filesystem)
	}
}

// Over Kubernetes with a node-local claim, a host volume is the
// directory of the claim it names beneath the claim's root, mounted as
// the claim's sub_path, read or written as it says, and the sandbox is
// pinned to the claim's node: the shape OpenShell 0.1.10's Kubernetes
// driver reads (KubernetesSandboxDriverConfig). The claim itself is
// written where any of its mounts is, and only read where none is.
func TestAHostVolumeOverKubernetesIsADirectoryOfTheNodeLocalClaim(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "worker", "build", "a1"), 0o755); err != nil {
		t.Fatal(err)
	}
	claim := Config{Compute: "kubernetes", Claim: Claim{Node: "node-1", Name: "frontseat-runner", Root: root}}
	got, err := mounts(claim, []driver.Volume{
		{Name: "bb", Kind: driver.Host, Source: filepath.Join(root, "bb"), Path: "/bb", ReadOnly: true},
		{Name: "action", Kind: driver.Host, Source: filepath.Join(root, "worker", "build"), Subpath: "a1", Path: "/worker/build/a1"},
		{Name: "all", Kind: driver.Host, Source: root, Path: "/claim", ReadOnly: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"kubernetes": map[string]any{
		"pod":     map[string]any{"node_selector": map[string]any{"kubernetes.io/hostname": "node-1"}},
		"volumes": []any{map[string]any{"name": "frontseat-claim", "persistent_volume_claim": map[string]any{"claim_name": "frontseat-runner", "read_only": false}}},
		"containers": map[string]any{"agent": map[string]any{"volume_mounts": []any{
			map[string]any{"name": "frontseat-claim", "mount_path": "/bb", "sub_path": "bb", "read_only": true},
			map[string]any{"name": "frontseat-claim", "mount_path": "/worker/build/a1", "sub_path": "worker/build/a1", "read_only": false},
			map[string]any{"name": "frontseat-claim", "mount_path": "/claim", "read_only": true},
		}}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bound %v, want %v", got, want)
	}
	if _, err := structpb.NewStruct(got); err != nil {
		t.Errorf("the driver's configuration is no Struct: %v", err)
	}
	// Every mount read alone: the claim is read alone.
	read, err := mounts(claim, []driver.Volume{{Name: "bb", Kind: driver.Host, Source: filepath.Join(root, "bb"), Path: "/bb", ReadOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	volume := read["kubernetes"].(map[string]any)["volumes"].([]any)[0].(map[string]any)["persistent_volume_claim"].(map[string]any)
	if volume["read_only"] != true {
		t.Errorf("a claim only read from is %v", volume)
	}
	if got := volumesOf(claim); !reflect.DeepEqual(got, []driver.VolumeKind{driver.Host}) {
		t.Errorf("kubernetes with a claim takes %v, want host volumes", got)
	}
}

// A directory outside the claim's root is no directory of the claim, and
// is refused as a capability the gateway does not serve, as one of a
// gateway over Kubernetes with no claim is; so is a subpath that leaves
// it, as not well formed. The control is the same volume beneath the
// root, which is mounted.
func TestAHostVolumeOutsideTheNodeLocalClaimIsRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claim")
	if err := os.MkdirAll(filepath.Join(root, "worker"), 0o755); err != nil {
		t.Fatal(err)
	}
	claim := Config{Compute: "kubernetes", Claim: Claim{Node: "node-1", Name: "frontseat-runner", Root: root}}
	for name, source := range map[string]string{
		"a directory beside the root":      filepath.Dir(root),
		"a directory whose name starts so": root + "-other",
		"the system's":                     "/etc",
	} {
		var unsupported *driver.Unsupported
		_, err := mounts(claim, []driver.Volume{{Name: "v", Kind: driver.Host, Source: source, Path: "/v"}})
		if !errors.As(err, &unsupported) || errors.Is(err, driver.ErrInvalid) {
			t.Errorf("%s: %v, want it refused as a capability not served", name, err)
		}
	}
	if _, err := mounts(claim, []driver.Volume{{Name: "v", Kind: driver.Host, Source: root, Subpath: "../x", Path: "/v"}}); !errors.Is(err, driver.ErrInvalid) {
		t.Errorf("a subpath that leaves the claim: %v, want it refused as not well formed", err)
	}
	if _, err := mounts(claim, []driver.Volume{{Name: "v", Kind: driver.Host, Source: filepath.Join(root, "worker"), Path: "/v"}}); err != nil {
		t.Errorf("the control, a directory beneath the root: %v", err)
	}
}

// The claim changes nothing over a gateway that binds: podman and
// docker bind the host's directory as before, whatever claim the driver
// were given. And a claim is given whole, over Kubernetes alone.
func TestAPodmanOrDockerGatewayBindsAsBeforeAndAClaimIsGivenWholeOverKubernetes(t *testing.T) {
	volume := []driver.Volume{{Name: "bb", Kind: driver.Host, Source: "/var/lib/frontseat/bb", Path: "/bb", ReadOnly: true}}
	for _, compute := range []string{"podman", "docker"} {
		got, err := mounts(Config{Compute: compute, Claim: Claim{Node: "n", Name: "c", Root: "/var/lib/frontseat"}}, volume)
		want := map[string]any{compute: map[string]any{"mounts": []any{map[string]any{"type": "bind", "source": "/var/lib/frontseat/bb", "target": "/bb", "read_only": true}}}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: bound %v (%v), want %v", compute, got, err, want)
		}
	}
	whole := Claim{Node: "node-1", Name: "frontseat-runner", Root: "/claim"}
	if err := whole.Check("kubernetes"); err != nil {
		t.Errorf("the control, a whole claim over kubernetes: %v", err)
	}
	for dir, beneath := range map[string]bool{"/claim": true, "/claim/worker": true, "/claim-other": false, "/claim/../etc": false, "claim/worker": false, "/": false} {
		if whole.Beneath(dir) != beneath {
			t.Errorf("%s is beneath the claim's root: %v, want %v", dir, !beneath, beneath)
		}
	}
	if err := (Claim{}).Check("podman"); err != nil {
		t.Errorf("no claim over podman: %v", err)
	}
	for name, c := range map[string]struct {
		claim   Claim
		compute string
	}{
		"over podman":        {whole, "podman"},
		"with no node":       {Claim{Name: "c", Root: "/claim"}, "kubernetes"},
		"with no name":       {Claim{Node: "n", Root: "/claim"}, "kubernetes"},
		"with no root":       {Claim{Node: "n", Name: "c"}, "kubernetes"},
		"a relative root":    {Claim{Node: "n", Name: "c", Root: "claim"}, "kubernetes"},
		"a root that climbs": {Claim{Node: "n", Name: "c", Root: "/a/../claim"}, "kubernetes"},
	} {
		if err := c.claim.Check(c.compute); err == nil {
			t.Errorf("a claim %s was taken", name)
		}
	}
	if _, err := New(Config{Address: "127.0.0.1:1", Compute: "podman", Claim: whole}); err == nil {
		t.Error("a driver over podman was made with a claim")
	}
}

func TestOnlyRunnerPolicyAddsPrivateSharedMemory(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		p, err := (&Driver{config: Config{Private: true, PrivateSHM: enabled}}).policy(driver.Sandbox{Egress: driver.Egress{Block: true}}, fetched{})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(p.Filesystem.ReadWrite, "/dev/shm") != enabled {
			t.Fatal(p.Filesystem.ReadWrite)
		}
	}
}
