package reapi

import (
	"context"
	"fmt"
	process "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/filemetadata"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// LocalRunner runs a staged action on a trusted host on a cache miss.
type LocalRunner interface {
	RecordsLocally() bool
	Run(context.Context, *repb.Digest, *repb.Action, bool, bool, int64, int64) (*repb.ActionResult, error)
}

// Embedded owns a private CAS and ActionCache connection. The storage
// daemon deliberately serves neither Capabilities nor Execution.
func Embedded(ctx context.Context, storage *grpc.ClientConn, runner LocalRunner) (*Grid, error) {
	if storage == nil || runner == nil {
		return nil, fmt.Errorf("embedded execution requires local storage and a runner")
	}
	c, err := client.NewClientFromConnection(ctx, "", storage, storage, client.StartupCapabilities(false))
	if err != nil {
		return nil, err
	}
	return &Grid{client: c, local: runner, files: filemetadata.NewNoopCache()}, nil
}

// ServiceImage uses the same pinned Debian base as grid/buildbarn/Dockerfile.
// Legacy sandbox workers supply their own image through the platform.
func (g *Grid) ServiceImage(native bool) string {
	if g.local == nil && !native {
		return ""
	}
	return "docker://docker.io/library/buildpack-deps:bookworm-scm@sha256:f72a59dae9cb6862c944362ab93ec2d99cda8d2b8dbbabfb4b0b8a2ae832ebae"
}

// RecordsLocally allows staging to request observation without fixing
// the action's working directory to a remote worker path.
func (g *Grid) RecordsLocally() bool { return g.local != nil && g.local.RecordsLocally() }

// RequiresPreparation ensures host tools are checked on in-memory hits.
func (g *Grid) RequiresPreparation() bool { return g.local != nil }

func servicePlatform(value string) bool {
	return value == execution.RunnerSandboxes || value == execution.RunnerNative || value == execution.RunnerSetup
}

func (d *description) localAction(a execution.Action, request *repb.Action, hosts *hostReads) error {
	version, record := a.Platform[execution.ObserveProperty]
	if (a.Observed || record) && (version != execution.ObserveVersion || a.Platform[execution.NetworkProperty] != "") {
		return fmt.Errorf("%s requires the local recorder platform and an offline action", a.Label)
	}
	if len(a.Prepared) != 0 && (!servicePlatform(a.Platform[execution.RunnerProperty]) || a.Told == nil) {
		return fmt.Errorf("%s runs prepared service programs and requires a compatible remote worker", a.Label)
	}
	if a.Changes {
		return fmt.Errorf("%s requires worker support for in-place generation", a.Label)
	}
	isa := map[string]string{"arm64": "aarch64", "amd64": "x86-64"}[runtime.GOARCH]
	for k, v := range a.Platform {
		if k == execution.RunnerProperty && servicePlatform(v) && a.Told != nil && !record {
			continue
		}
		if k == execution.ObserveProperty {
			continue
		}
		if k == execution.NetworkProperty && v == execution.Egress {
			continue
		}
		if !(k == "OSFamily" && v == runtime.GOOS || k == "ISA" && v == isa && isa != "") {
			return fmt.Errorf("%s requires %s=%s, unavailable on the local host", a.Label, k, v)
		}
	}
	var layout confine.Action
	if len(a.Told) > 0 {
		setup, err := confine.ReadAction(a.Told)
		if err != nil {
			return err
		}
		if setup.Root != "" {
			return fmt.Errorf("%s requires a fixed worker root", a.Label)
		}
		layout = setup
	}
	// Separate host results from remote workers. The caller's context
	// controls cancellation. Buildbarn also requires a finite timeout.
	if len(a.Arguments) == 0 || a.Arguments[0] == "" {
		return fmt.Errorf("%s has no executable", a.Label)
	}
	salt := "frontseat/local/" + runtime.GOOS + "/" + runtime.GOARCH
	if host := hostExecutable(a, layout); host != "" {
		if _, err := process.LookPath(host); err != nil {
			return fmt.Errorf("local executable: %w", err)
		}
		hash, err := hosts.hash(host, func(path string) (string, error) {
			file, err := digest.NewFromFile(path)
			return file.Hash, err
		})
		if err != nil {
			return fmt.Errorf("identify local executable %s: %w", host, err)
		}
		salt += ":" + hash
	}
	if servicePlatform(a.Platform[execution.RunnerProperty]) {
		helper, err := confine.Services()
		if err != nil {
			return fmt.Errorf("%s: %w", a.Label, err)
		}
		hash, err := hosts.hash(helper.Path, func(path string) (string, error) {
			file, err := digest.NewFromFile(path)
			return file.Hash, err
		})
		if err != nil {
			return fmt.Errorf("identify service runner: %w", err)
		}
		salt += ":" + hash
	}
	request.Salt = []byte(salt)
	request.Timeout = durationpb.New(time.Duration(1<<63 - 1))
	d.record = record
	d.request = request
	return nil
}

// Staged executables are covered by the input root. A program supplied
// by the host must also contribute its own content to the action key.
// Helpers invoked by a shell should be staged with the pinned tools.
func hostExecutable(a execution.Action, setup confine.Action) string {
	name := a.Arguments[0]
	if filepath.IsAbs(name) {
		return name
	}
	if strings.ContainsRune(name, filepath.Separator) {
		return ""
	}
	search := a.Environment["PATH"]
	for _, v := range setup.Environment {
		if v.Name == "PATH" {
			// The root is private to this run. Skip entries containing it.
			search = strings.Join(v.Parts, "\x00")
		}
	}
	for _, dir := range filepath.SplitList(search) {
		if filepath.IsAbs(dir) && !strings.ContainsRune(dir, 0) {
			if file, err := process.LookPath(filepath.Join(dir, name)); err == nil {
				return file
			}
		}
	}
	return ""
}

// Resolve the host bootstrap tool without passing the user's PATH to
// actions. The resolved path and executable content both enter the key.
func localMise() (string, error) {
	tool, err := process.LookPath("mise")
	if err != nil || !filepath.IsAbs(tool) {
		return "", fmt.Errorf("this project needs mise installed on an absolute directory of PATH")
	}
	return tool, nil
}
