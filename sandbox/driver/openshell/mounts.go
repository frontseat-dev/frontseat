package openshell

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
)

// binding are the compute drivers of a gateway that bind a directory of
// their host into a sandbox, each told a mount as Docker's engine is.
var binding = map[string]bool{"podman": true, "docker": true}

// kubernetes is the compute driver that gives a sandbox a directory of a
// node-local claim (Claim) where it is given one.
const kubernetes = "kubernetes"

// claimVolume is what the claim is called among a pod's volumes: a
// DNS-1123 label none of OpenShell's own volumes is called.
const claimVolume = "frontseat-claim"

// hostname is the label of a node that names it, which a sandbox of the
// claim is pinned to the node by.
const hostname = "kubernetes.io/hostname"

// claimed is whether the gateway gives a sandbox its host volumes from a
// node-local claim.
func (c Config) claimed() bool {
	return c.Compute == kubernetes && c.Claim.Name != ""
}

// volumesOf is what volumes a gateway of a compute driver takes: a host
// volume where it binds one, or gives one from its node-local claim, and
// none otherwise.
func volumesOf(c Config) []driver.VolumeKind {
	if binding[c.Compute] || c.claimed() {
		return []driver.VolumeKind{driver.Host}
	}
	return nil
}

// mounts is what the gateway's compute driver is told of a sandbox's
// volumes, keyed by its name, as OpenShell's driver configuration is: a
// bind of each host directory, read-only unless the volume says it is
// written, or, over Kubernetes, the directory of the node-local claim
// each is (claimMounts). Nil where there is none. A volume is held to a
// plain absolute path on each side, which is what is bound and where:
// the host's directory is the caller's to name, and a path that climbs
// or is spelled two ways names something else than it says.
func mounts(c Config, volumes []driver.Volume) (map[string]any, error) {
	if len(volumes) == 0 {
		return nil, nil
	}
	if !binding[c.Compute] && !c.claimed() {
		return nil, &driver.Unsupported{Driver: "openshell", Capability: fmt.Sprintf("a directory of its host bound in, over the compute driver %q, which binds none and was given no node-local claim", c.Compute)}
	}
	// As a protobuf Struct holds it, which is what the gateway is sent:
	// a list of any.
	var bound []any
	readOnly := true
	for _, v := range volumes {
		if v.Kind != driver.Host {
			return nil, &driver.Unsupported{Driver: "openshell", Capability: "a volume of another kind than the host's, the one kind the gateway binds"}
		}
		for _, path := range []string{v.Source, v.Path} {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path {
				return nil, fmt.Errorf("openshell: a volume names what is no plain absolute path: %w", driver.ErrInvalid)
			}
		}
		if !c.claimed() {
			source, err := beneath(v.Source, v.Subpath)
			if err != nil {
				return nil, fmt.Errorf("openshell: a volume's subpath: %w: %w", err, driver.ErrInvalid)
			}
			bound = append(bound, map[string]any{"type": "bind", "source": source, "target": v.Path, "read_only": v.ReadOnly})
			continue
		}
		mount, err := c.claimMount(v)
		if err != nil {
			return nil, err
		}
		bound = append(bound, mount)
		readOnly = readOnly && v.ReadOnly
	}
	if !c.claimed() {
		return map[string]any{c.Compute: map[string]any{"mounts": bound}}, nil
	}
	// One volume of the claim, written where any of its mounts is, and
	// each mount the directory of it a volume is; the pod on the node the
	// claim's volume is local to.
	return map[string]any{kubernetes: map[string]any{
		"pod":        map[string]any{"node_selector": map[string]any{hostname: c.Claim.Node}},
		"volumes":    []any{map[string]any{"name": claimVolume, "persistent_volume_claim": map[string]any{"claim_name": c.Claim.Name, "read_only": readOnly}}},
		"containers": map[string]any{"agent": map[string]any{"volume_mounts": bound}},
	}}, nil
}

// claimMount is the mount of the node-local claim a host volume is: the
// directory it names, which lies beneath the claim's root as the driver
// sees it, as the claim's sub_path. One outside the root is not given:
// the claim is the one place a sandbox over Kubernetes is given a
// directory from. Its subpath is checked as a bound one's is, where the
// driver sees the claim.
func (c Config) claimMount(v driver.Volume) (map[string]any, error) {
	within, err := filepath.Rel(c.Claim.Root, v.Source)
	if err != nil || !filepath.IsLocal(within) {
		return nil, &driver.Unsupported{Driver: "openshell", Capability: "a directory outside the node-local claim's root, the one place a sandbox over Kubernetes is given a directory from"}
	}
	source, err := beneath(v.Source, v.Subpath)
	if err != nil {
		return nil, fmt.Errorf("openshell: a volume's subpath: %w: %w", err, driver.ErrInvalid)
	}
	mount := map[string]any{"name": claimVolume, "mount_path": v.Path, "read_only": v.ReadOnly}
	if sub, _ := filepath.Rel(c.Claim.Root, source); sub != "." {
		mount["sub_path"] = filepath.ToSlash(sub)
	}
	return mount, nil
}

// beneath is the directory of a host volume a subpath names, reached from
// the volume's source as it is written: each directory on the way is one,
// and no link, since the gateway's driver follows a link it binds, and
// one would take the bind elsewhere than the volume. The gateway binds
// what this machine holds, so it is checked here, as the gateway's host
// has it. No subpath is the source itself.
func beneath(source, subpath string) (string, error) {
	if subpath == "" {
		return source, nil
	}
	if !filepath.IsLocal(subpath) || filepath.Clean(subpath) != subpath {
		return "", errors.New("it is no plain path beneath its volume")
	}
	at := source
	for _, step := range strings.Split(subpath, string(filepath.Separator)) {
		at = filepath.Join(at, step)
		// What is said of a step names no path: the subpath and the
		// volume's source are the caller's, and either may hold a token.
		info, err := os.Lstat(at)
		var unread *fs.PathError
		if errors.As(err, &unread) {
			return "", fmt.Errorf("a step of it cannot be read: %w", unread.Err)
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("a step of it is no directory: a subpath is reached through directories alone")
		}
	}
	return at, nil
}
