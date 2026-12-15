// Package runner is frontseat-runner: the runner pool of the grid's
// runner sandboxes (Pool), the runner in each (Confined), and the runner
// of the workers that run tests with services. A worker calls the last as
// it calls any Buildbarn runner (buildbarn.runner.Runner), and for each
// action it makes, through the sandbox API over the OpenShell gateway, a
// sandbox for each service the action's root names
// (frontseat.sandbox.v1alpha1.RunnerSandbox, at
// .frontseat/runtime/runner.binpb), in dependency order, then one for the
// test. Each holds only a private loopback, and is granted the endpoints
// it may reach by routes: frontseat-confine's relays between its loopback
// and Unix sockets in directories the runner shares, which the sandbox
// runs before its own command, in its one workload (SandboxSpec.wrapper).
// The test's sandbox runs Frontseat's runner (Confined) over the action's
// directory and nothing else of the worker's. Once each service is ready
// the runner hands the test sandbox's runner the request as it came,
// returns its answer, and removes dependents before dependencies.
//
// What the action's root says is the action's, and is checked here as
// the daemon checked it: whatever wrote the file, an image is named by
// its registry and digest, pulled through the proxy where one is
// configured, a name is a container's, and nothing is handed to a runtime
// as anything else.
//
// It is told by its flags (frontseat-runner --help), which Config holds.
package runner

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/common/runner/given"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/httpserver"
	"github.com/frontseat-dev/frontseat/core/image"
	"github.com/frontseat-dev/frontseat/core/page"
	"github.com/frontseat-dev/frontseat/core/poll"
	"github.com/frontseat-dev/frontseat/sandbox"
	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1/sandboxv1alpha1connect"
	"github.com/frontseat-dev/frontseat/sandbox/driver/openshell"
	"github.com/frontseat-dev/frontseat/sandbox/registry"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// runnerSandbox is where in an action's root what its sandbox holds is,
// as frontseat.sandbox.v1alpha1.RunnerSandbox says.
const runnerSandbox = testservice.RunnerDescription

// label marks every runner sandbox this runner makes, so that one left
// by a runner that ended is found and removed when the next starts.
const label = "dev.frontseat.runner-sandbox"

type runner struct {
	sandboxes sandboxv1alpha1connect.SandboxServiceClient
	// made waits until the sandbox service has made a sandbox, or failed
	// to (sandbox.Server.Made): for as long as the action waits, an
	// image's pull among it, which its own bounds hold.
	made func(ctx context.Context, id string) error
	// starts is how long a sandbox is waited for to run once it is made;
	// zero for two minutes.
	starts                  time.Duration
	worker, host, image, bb string
	// given is what an action this runner starts is given, as workers
	// advertise it (given.Of): a program prepared on workers that give
	// otherwise is not its to start.
	given string
	// own is the directory, beneath the worker's, that only the worker
	// may enter: the runner's socket and each sandbox's own are there.
	own string
	// registries maps a registry an image may come from to where the
	// proxy serves it.
	registries map[string]string
	// claimed is whether every directory a sandbox is given is of a
	// node-local claim, over Kubernetes: a service then runs as the
	// sandbox's own user, which is no root, and writes what it names in
	// directories of the claim (writable).
	claimed bool
	// sandboxUser is, over Kubernetes, the user every sandbox runs as,
	// and sandboxGroup its group (the same, as OpenShell's fsGroup is),
	// whose what the runner makes for a sandbox is: by chown, a
	// directory of a root, or the root's own Lchown where it is nil.
	sandboxUser, sandboxGroup int
	chown                     func(root *os.Root, name string, user, group int) error
	images                    *registry.Reader
	// advertised is the container-image a program is prepared under,
	// where it is a name its workers advertise and not Image's.
	advertised string
	// removing are the removals of sandboxes that answered, which the
	// runner waits for before it ends.
	removing sync.WaitGroup
	// cleanups is how long an attempt whose cleanup failed waits before
	// it is cleaned up again, the first time; zero for a second. ending
	// is closed when the runner is ending.
	cleanups  time.Duration
	ending    <-chan struct{}
	admitOnce sync.Once
	admission *semaphore.Weighted
	// asking is what the runner asks of its gateway at once: a sandbox
	// from when it is asked for until it runs or has failed, and each
	// removal until the sandbox is gone. One more waits its turn, in
	// order, so that the gateway is never asked for more than it
	// sustains, however many actions are under way or being cleaned up.
	// makings is how many; zero for Makings.
	askOnce   sync.Once
	asking    *semaphore.Weighted
	makings   int
	creations creations
}

// Makings is how many sandboxes a runner asks its gateway for, or to
// remove, at once, where it is told no other number. Measured on the
// local stack's gateway (OpenShell 0.1.10, Podman), busybox sandboxes
// made at once and each removed once it ran: 1, 4, 8 and 16 at once
// were made in 1.3, 2.6, 8.3 and 7.8 seconds each (the median) and all
// of them ran; 32 at once took three minutes and 29 failed, the gateway
// timing its makings out, and one was held ending after. Eight is
// twice where the time climbs and half the most that ran.
const Makings = 8

// ask waits for the runner's turn to ask its gateway for one thing, and
// returns what gives the turn back.
func (r *runner) ask(ctx context.Context) (func(), error) {
	r.askOnce.Do(func() {
		n := r.makings
		if n <= 0 {
			n = Makings
		}
		r.asking = semaphore.NewWeighted(int64(n))
	})
	if err := r.asking.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	return func() { r.asking.Release(1) }, nil
}

// Config is what the runner is told.
type Config struct {
	// Socket is where it listens, in a directory of its own in the
	// worker's, which only the worker may enter.
	Socket string
	// Worker is the worker's directory as the runner sees it, and Host
	// the same as the container runtime sees it.
	Worker, Host string
	// Image is the image actions run in.
	Image string
	// Gateway is the OpenShell gateway that makes every sandbox, as a URL,
	// and Identity the directory of what it knows this runner by;
	// Runtime is its container runtime's command line (podman), asked
	// what an image is started with.
	Gateway, Identity, Runtime string
	// BB is the directory the runner and the confiners are in, as the
	// container runtime sees it.
	BB string
	// Makings is how many sandboxes it asks the gateway for, or to
	// remove, at once; zero for Makings.
	Makings int
	// Registries maps each registry an image may come from to the
	// proxy's address for it (docker.io: localhost:8081/dockerhub); empty
	// where there is no proxy, and images are pulled from their registry.
	Registries map[string]string
	// State is the directory the runner keeps what is its own in: the
	// sandbox service's records and the socket it is asked on.
	State string
	// Compute is the gateway's compute driver: empty for its container
	// runtime's (Runtime), or kubernetes, whose sandboxes are given
	// their directories from a node-local claim (Claim) and whose images
	// are read from the mirrors of their registries (Mirrors), where no
	// Runtime is asked.
	Compute string
	// Claim is, over kubernetes, the node-local claim every directory a
	// sandbox is given is of: its name, its node, and its root as the
	// runner sees it, beneath which the worker's directory and BB are.
	Claim, Node, ClaimRoot string
	// Mirrors are, by registry (docker.io), where an image is read, over
	// kubernetes: an image of a registry none is given for is not read.
	Mirrors map[string]string
	// SandboxUser is, over kubernetes, the user every sandbox's
	// workload runs as (OpenShell's 10001): what the runner makes for a
	// sandbox to write is that user's.
	SandboxUser int
	// Advertised is the container-image its workers advertise, where it
	// is a name compared as text and no image (docker://frontseat.dev/
	// workers/v1): a program prepared under that name is run in Image.
	// Empty, a program is prepared under Image's own name.
	Advertised string
}

// told checks what the runner is told. Over Kubernetes: a node-local
// claim, whole, beneath whose root, as the runner sees it, are the
// worker's directory (and so the runner's own, the attempts', and the
// action's of the build directory) and BB, every directory a sandbox is
// given; the worker's directory as the runtime sees it is the runner's
// (the claim is one place, seen where the runner runs); the user its
// sandboxes run as; and mirrors to read images from, where no runtime is
// asked. Over the gateway's runtime, none of it is told. A proxy an
// image is pulled through (--registry) is not told beside mirrors, which
// would read another image than the one pulled.
func (c *Config) told() error {
	if c.Advertised != "" && (!strings.HasPrefix(c.Advertised, "docker://") || c.Advertised == "docker://") {
		return errors.New("--advertised-image is a container-image as workers advertise one, docker://NAME")
	}
	if len(c.Registries) > 0 && len(c.Mirrors) > 0 {
		return errors.New("--registry and --registry-mirror are not told together: what is pulled through the proxy would not be what is read from the mirror")
	}
	switch c.Compute {
	case "":
		for name, given := range map[string]string{"--claim": c.Claim, "--node": c.Node, "--claim-root": c.ClaimRoot} {
			if given != "" {
				return fmt.Errorf("%s is told with --compute kubernetes alone", name)
			}
		}
		if len(c.Mirrors) > 0 {
			return errors.New("--registry-mirror is told with --compute kubernetes alone, where no runtime is asked what an image is started with")
		}
		if c.SandboxUser != 0 {
			return errors.New("--sandbox-user is told with --compute kubernetes alone")
		}
		if c.Runtime == "" {
			return errors.New("--runtime is not given")
		}
		return nil
	case openshell.Kubernetes:
	default:
		return errors.New("--compute is kubernetes, or not given for the gateway's container runtime")
	}
	if c.Runtime != "" {
		return errors.New("--runtime is not told with --compute kubernetes: an image is read from the mirror of its registry")
	}
	for name, given := range map[string]string{"--claim": c.Claim, "--node": c.Node, "--claim-root": c.ClaimRoot} {
		if given == "" {
			return fmt.Errorf("%s is not given, and --compute kubernetes gives every directory from a node-local claim", name)
		}
	}
	if len(c.Mirrors) == 0 {
		return errors.New("--registry-mirror is not given, and --compute kubernetes reads an image from the mirror of its registry alone")
	}
	if c.SandboxUser <= 0 {
		return errors.New("--sandbox-user is not given, and --compute kubernetes makes what a sandbox writes that user's (OpenShell's 10001)")
	}
	if c.Host == "" {
		c.Host = c.Worker
	}
	if c.Host != c.Worker {
		return errors.New("--worker-host is --worker, or not given, with --compute kubernetes: the claim's directories are named where the runner sees them")
	}
	claim := claimOf(*c)
	if err := claim.Check(c.Compute); err != nil {
		return fmt.Errorf("--claim, --node and --claim-root: %w", err)
	}
	for name, dir := range map[string]string{"--worker": c.Worker, "--bb": c.BB} {
		if dir == c.ClaimRoot || !claim.Beneath(dir) {
			return fmt.Errorf("%s is not beneath --claim-root: every directory a sandbox is given is of the node-local claim, the worker's (the runner's own, each attempt's, the action's) and the runner's and the confiners'", name)
		}
	}
	return nil
}

// Serve runs the runner until ctx ends, as it is told, and returns once
// what it answered is removed.
func Serve(ctx context.Context, config Config) error {
	if err := config.told(); err != nil {
		return err
	}
	r := &runner{worker: config.Worker, host: config.Host, image: config.Image, bb: config.BB, registries: config.Registries, ending: ctx.Done(), makings: config.Makings, given: Given(), claimed: config.Compute == openshell.Kubernetes, sandboxUser: config.SandboxUser, sandboxGroup: config.SandboxUser, advertised: config.Advertised}
	socket, state := config.Socket, config.State
	if r.claimed {
		images, err := registry.New(config.Mirrors)
		if err != nil {
			return err
		}
		r.images = images
	}
	if config.Makings < 0 {
		return fmt.Errorf("--makings is how many sandboxes are asked for at once, and is not below zero")
	}
	for name, given := range map[string]string{"--socket": socket, "--worker": r.worker, "--worker-host": r.host, "--image": r.image, "--bb": r.bb, "--state": state, "--gateway": config.Gateway, "--identity": config.Identity} {
		if given == "" {
			return fmt.Errorf("%s is not given", name)
		}
	}
	r.own = filepath.Dir(socket)
	if rel, err := filepath.Rel(r.worker, r.own); err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)) {
		return fmt.Errorf("--socket is to be in a directory of its own in %s", r.worker)
	}
	// The runner's own directory is the worker's (root's): no other user
	// lists it, and its socket is root's alone. Others may pass through
	// it, as the gateway's rootless runtime must, to bind each test's
	// directories, which are named by 128 random bits and bound into no
	// sandbox but the test's own.
	if err := os.Mkdir(r.own, 0o711); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	// Anyone may add to the worker's directory: what is there by the
	// name is used only where it is a directory of root's, not a link
	// another put there.
	switch info, err := os.Lstat(r.own); {
	case err != nil:
		return fmt.Errorf("the runner's own directory: %w", err)
	case !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0:
		return fmt.Errorf("%s is not a directory of root's", r.own)
	}
	if err := os.Chmod(r.own, 0o711); err != nil {
		return err
	}

	// The sandbox API, served here over the OpenShell gateway, is how a
	// runner sandbox and each service's are made: it is reached on a
	// socket of this process's own, as any client reaches it.
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	sandboxes, err := sandbox.New(sandbox.Options{PublicURL: "http://frontseat-runner", State: state, Gateway: &sandbox.Gateway{
		Address: config.Gateway, Identity: config.Identity, Runtime: config.Runtime, ReadAll: true, HostVolumes: true,
		Compute: config.Compute, Claim: claimOf(config), Mirrors: config.Mirrors,
	}})
	if err != nil {
		return err
	}
	// Closed last, once nothing is served over it: the makings under way
	// stop, and are waited for.
	defer sandboxes.Close()
	r.creations.next, r.made = sandboxes.Handler(), sandboxes.Made
	api := filepath.Join(state, "sandbox.sock")
	os.Remove(api)
	apiListener, err := net.Listen("unix", api)
	if err != nil {
		return err
	}
	serving, stopServing := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- httpserver.Serve(serving, apiListener, &r.creations) }()
	defer func() {
		stopServing()
		<-served
	}()
	dial := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", api)
	}}}
	r.sandboxes = sandboxv1alpha1connect.NewSandboxServiceClient(connect.NewClient(connecthttp.NewTransport(dial, "http://frontseat-runner")))
	if err := r.sweep(ctx); err != nil {
		return err
	}

	os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	// The worker's alone, root's, to ask.
	if err := os.Chmod(socket, 0o600); err != nil {
		return err
	}
	server := grpc.NewServer(grpc.ForceServerCodec(raw{}), grpc.UnknownServiceHandler(r.handle))
	go func() {
		<-ctx.Done()
		server.GracefulStop()
	}()
	log.Printf("frontseat-runner: serving on %s, making runner sandboxes of %s", socket, r.image)
	err = server.Serve(listener)
	// What answered is removed before the runner ends.
	r.removing.Wait()
	return err
}

// handTo makes a directory of a root the sandbox user's, reached through
// no link the root does not hold, and itself no link followed. What could
// not be is the runner's failure, and no caller's.
func (r *runner) handTo(root *os.Root, name string) error {
	chown := r.chown
	if chown == nil {
		chown = func(root *os.Root, name string, user, group int) error { return root.Lchown(name, user, group) }
	}
	if err := chown(root, name, r.sandboxUser, r.sandboxGroup); err != nil {
		return status.Errorf(codes.Internal, "making what a sandbox writes the sandbox user's: %v", err)
	}
	return nil
}

// claimOf is the node-local claim the gateway's driver gives every
// directory from, over kubernetes; none otherwise.
func claimOf(config Config) openshell.Claim {
	if config.Compute != openshell.Kubernetes {
		return openshell.Claim{}
	}
	return openshell.Claim{Node: config.Node, Name: config.Claim, Root: config.ClaimRoot}
}

// labelled are the sandboxes that carry a label of a value, every page
// of them.
func (r *runner) labelled(ctx context.Context, label, value string) ([]*sandboxv1.Sandbox, error) {
	return page.All(func(token string) ([]*sandboxv1.Sandbox, string, error) {
		page, err := r.sandboxes.ListSandboxes(ctx, &sandboxv1.ListSandboxesRequest{Labels: map[string]string{label: value}, PageToken: token})
		return page.GetSandboxes(), page.GetNextPageToken(), err
	})
}

// remove asks the gateway to remove a sandbox, in its turn, and waits
// until it is gone.
func (r *runner) remove(ctx context.Context, id string) error {
	done, err := r.ask(ctx)
	if err != nil {
		return err
	}
	defer done()
	return r.removeNow(ctx, id)
}

// removeNow asks the gateway to remove a sandbox in a turn its caller
// holds, and waits until it is gone.
func (r *runner) removeNow(ctx context.Context, id string) error {
	_, err := r.sandboxes.DeleteSandbox(ctx, &sandboxv1.DeleteSandboxRequest{SandboxId: id})
	return err
}

// sweep removes the runner sandboxes a runner that ended left.
func (r *runner) sweep(ctx context.Context) error {
	remaining, err := r.labelled(ctx, label, "1")
	if err != nil {
		return fmt.Errorf("finding sandboxes left: %w", err)
	}
	slices.SortFunc(remaining, func(a, b *sandboxv1.Sandbox) int {
		return strings.Compare(b.GetSpec().GetLabels()["dev.frontseat.runner-order"], a.GetSpec().GetLabels()["dev.frontseat.runner-order"])
	})
	for _, s := range remaining {
		if s.GetSpec().GetLabels()[label] != "1" {
			return fmt.Errorf("restart cleanup encountered an unowned sandbox")
		}
		if err := r.remove(ctx, s.GetId()); err != nil {
			return fmt.Errorf("removing %s, left: %w", s.GetId(), err)
		}
	}
	// The runner's private directory is root-owned and inaccessible to actions.
	// Only attempt directories use these random 128-bit names. Remove them only
	// after every recorded sandbox was removed; keep sockets and unknown entries.
	entries, err := os.ReadDir(r.own)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 32 {
			continue
		}
		if _, err := hex.DecodeString(entry.Name()); err != nil {
			continue
		}
		if err := os.RemoveAll(filepath.Join(r.own, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// raw passes a message on as it came.
type raw struct{}

func (raw) Marshal(v any) ([]byte, error)   { return *(v.(*[]byte)), nil }
func (raw) Unmarshal(d []byte, v any) error { *(v.(*[]byte)) = append([]byte(nil), d...); return nil }
func (raw) Name() string                    { return "proto" }

func (r *runner) handle(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	var request []byte
	if err := stream.RecvMsg(&request); err != nil {
		return err
	}
	switch method {
	case "/buildbarn.runner.Runner/CheckReadiness":
		empty := []byte{}
		return stream.SendMsg(&empty)
	case "/buildbarn.runner.Runner/Run":
		answer, err := r.run(stream.Context(), request)
		if err != nil {
			return err
		}
		return stream.SendMsg(&answer)
	}
	return status.Errorf(codes.Unimplemented, "frontseat-runner serves no %s", method)
}

// described reads what the action's root says its sandbox holds, within
// that root, and checks it.
func (r *runner) described(root string) (*runnerv1.RunnerSandbox, error) {
	within, err := os.OpenRoot(filepath.Join(r.worker, "build", filepath.FromSlash(root)))
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the action's root: %v", err)
	}
	defer within.Close()
	f, err := within.Open(runnerSandbox)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the action's root says nothing of a runner sandbox (%s): %v", runnerSandbox, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, mostDescribed+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > mostDescribed {
		return nil, status.Errorf(codes.InvalidArgument, "%s is more than %d bytes", runnerSandbox, mostDescribed)
	}
	var described runnerv1.RunnerSandbox
	if err := proto.Unmarshal(raw, &described); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%s: %v", runnerSandbox, err)
	}
	if err := r.checkDescription(&described); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%s: %v", runnerSandbox, err)
	}
	return &described, nil
}

// mostDescribed is the most a runner sandbox's file may hold.
const mostDescribed = 1 << 20

// proxied is an image as the proxy serves it, where one is configured:
// named by its registry and its digest, from a registry the proxy stands
// in front of, which the runtime pulls it from and from nowhere else.
// Where none is, the image as written, by its digest.
func (r *runner) proxied(written string) (string, error) {
	// What was written is not repeated: any client of the grid writes
	// it, and what image.Read refuses it with repeats none of it.
	pinned, err := image.Read(written)
	if err != nil {
		return "", fmt.Errorf("a service's image %w", err)
	}
	if len(r.registries) == 0 {
		// No proxy is configured: the gateway's runtime pulls the image
		// from its registry, by its digest.
		return written, nil
	}
	proxy, ok := r.registries[pinned.Registry]
	if !ok {
		return "", errors.New("the image is of a registry the proxy does not stand in front of")
	}
	return proxy + "/" + pinned.Path + "@" + pinned.Digest, nil
}

// running waits for a sandbox the runner asked for to run: for as long
// as the action waits while it is made, as an image's pull is bounded by
// its own bounds, and once it is made for two minutes (starts) more.
func (r *runner) running(ctx context.Context, id string) error {
	if err := r.made(ctx, id); err != nil {
		return err
	}
	starts := r.starts
	if starts == 0 {
		starts = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, starts)
	defer cancel()
	waited, err := r.sandboxes.WaitSandbox(ctx, &sandboxv1.WaitSandboxRequest{SandboxId: id})
	if err != nil {
		return err
	}
	switch s := waited.GetSandbox(); s.GetState() {
	case sandboxv1.Sandbox_STATE_RUNNING:
		return nil
	case sandboxv1.Sandbox_STATE_FAILED:
		return fmt.Errorf("it failed: %s", s.GetFailure())
	default:
		return fmt.Errorf("it is %s", s.GetState())
	}
}

// failed says why a sandbox failed, where it has: one of its containers
// ended, and is waited on no longer.
func (r *runner) failed(ctx context.Context, id string) error {
	now, err := r.sandboxes.DescribeSandbox(ctx, &sandboxv1.DescribeSandboxRequest{SandboxId: id})
	if err != nil {
		return err
	}
	switch now.GetSandbox().GetState() {
	case sandboxv1.Sandbox_STATE_FAILED:
		return fmt.Errorf("the sandbox failed: %s", now.GetSandbox().GetFailure())
	case sandboxv1.Sandbox_STATE_ENDING:
		return fmt.Errorf("the sandbox is ending")
	}
	return nil
}

// ready holds until each of a service's conditions holds, in order, or
// its time is up, or the sandbox has failed. A port is reached, and asked
// over HTTP, from here, through the socket of the service's route to it,
// which its sandbox's routes relay to its loopback; a command runs in the
// service's sandbox. Its image need hold nothing to check it with.
func (a *attempt) ready(ctx context.Context, sb string, s *runnerv1.RunnerService) error {
	said := s.GetService()
	deadline := time.Now().Add(said.GetTimeout().AsDuration())
	for _, check := range said.GetReady() {
		port := said.GetPorts()[testservice.PortOf(check)]
		socket := filepath.Join(a.mine, "routes", s.GetName(), strconv.Itoa(int(port)), "socket")
		var try func() error
		switch c := check.GetCheck().(type) {
		case *typev1.ServiceReady_Port:
			try = func() error { return reached(ctx, socket) }
		case *typev1.ServiceReady_Http:
			// The expression is read once, not at every try.
			matches, err := regexp.Compile(c.Http.GetBody())
			if err != nil {
				return err
			}
			try = func() error { return answered(ctx, socket, c.Http.GetPath(), matches) }
		case *typev1.ServiceReady_Command:
			args := c.Command.GetArguments()
			if s.Program != nil {
				args = programReadiness(s.Program, args)
			}
			try = func() error {
				answer, err := a.r.sandboxes.ExecSandbox(ctx, &sandboxv1.ExecSandboxRequest{SandboxId: sb, Arguments: args, Timeout: durationpb.New(10 * time.Second)})
				if err != nil {
					return err
				}
				if answer.GetExitCode() != 0 {
					return fmt.Errorf("the readiness command: exit %d: %s", answer.GetExitCode(), strings.TrimSpace(string(answer.GetOutput())))
				}
				return nil
			}
		default:
			return fmt.Errorf("a readiness check of no kind this runner knows")
		}
		err := poll.Until(ctx, 200*time.Millisecond, func() (bool, error) {
			err := try()
			if err == nil {
				return true, nil
			}
			if failed := a.r.failed(ctx, sb); failed != nil {
				return false, failed
			}
			if time.Now().After(deadline) {
				return false, fmt.Errorf("not ready after %s: %v", said.GetTimeout().AsDuration(), err)
			}
			return false, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// reached says whether a service answers a connection to a port, through
// the socket of its route: the route relays a connection on only where the
// service accepted it, and closes it where nothing listens. One the service
// holds open, or speaks first on, is reached.
func reached(ctx context.Context, socket string) error {
	dialing, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := confine.DialSocket(dialing, socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
		return err
	}
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return nil
		}
		return fmt.Errorf("the port closed the connection: nothing listens on it yet")
	}
	return nil
}

// saidOf is how much of what a service answered a failed check repeats.
const saidOf = 512

// answered says whether a service answers a request for a path with
// success and a body the expression matches, over HTTP through the socket
// of its route.
func answered(ctx context.Context, socket, path string, matches *regexp.Regexp) error {
	// One connection for one request, closed with it: a check tried again
	// and again keeps nothing open.
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return confine.DialSocket(ctx, socket)
	}}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://service"+path, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	said, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 400 || !matches.Match(said) {
		// The beginning of what it answered says why; the rest is the
		// service's to keep. A character cut in two at the end is left out.
		return fmt.Errorf("GET %s: %s: %s", path, response.Status, strings.TrimSpace(strings.ToValidUTF8(string(said[:min(len(said), saidOf)]), "")))
	}
	return nil
}

func (r *runner) listening(ctx context.Context, sb, socket string) error {
	deadline := time.Now().Add(time.Minute)
	return poll.Until(ctx, 50*time.Millisecond, func() (bool, error) {
		if info, err := os.Lstat(socket); err == nil && info.Mode().Type() == os.ModeSocket {
			return true, nil
		}
		if err := r.failed(ctx, sb); err != nil {
			return false, err
		}
		if time.Now().After(deadline) {
			return false, errors.New("its socket did not appear within a minute")
		}
		return false, nil
	})
}

// paths is what a RunRequest names of the build directory.
type paths struct {
	// directory is the one directory of the build directory it is in.
	directory string
	// root is its input root.
	root string
}

// pathsOf reads the paths a RunRequest (buildbarn.runner.RunRequest)
// names: stdout_path, stderr_path, input_root_directory,
// temporary_directory and server_logs_directory, fields 4 to 8, each
// relative to the build directory. The worker names all five in one
// directory of it (local_build_executor.go), and so must every request:
// one that leaves out a path, names one outside the directory, or is not
// well formed is refused, since the sandbox is given that directory alone.
func pathsOf(request []byte) (paths, error) {
	found := map[protowire.Number]string{}
	for b := request; len(b) > 0; {
		number, kind, n := protowire.ConsumeTag(b)
		if n < 0 {
			return paths{}, errors.New("a malformed request")
		}
		b = b[n:]
		if kind == protowire.BytesType && number >= 4 && number <= 8 {
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return paths{}, errors.New("a malformed request")
			}
			found[number] = v
			b = b[m:]
			continue
		}
		m := protowire.ConsumeFieldValue(number, kind, b)
		if m < 0 {
			return paths{}, errors.New("a malformed request")
		}
		b = b[m:]
	}
	directory, _, _ := strings.Cut(found[4], "/")
	if directory == "" || directory == "." || directory == ".." || strings.ContainsAny(directory, `\`) {
		return paths{}, errors.New("the request's output is in no directory of the build directory")
	}
	for number := protowire.Number(4); number <= 8; number++ {
		p, ok := found[number]
		if !ok {
			return paths{}, fmt.Errorf("the request names no field %d", number)
		}
		if !strings.HasPrefix(p, directory+"/") || path.Clean(p) != p || strings.Contains(p, "..") {
			return paths{}, fmt.Errorf("the path of field %d is outside the request's directory, or not written plainly", number)
		}
	}
	return paths{directory: directory, root: found[6]}, nil
}

// Given is what an action a runner of this machine starts is given, as
// its workers advertise it (given.Of): the record this runner was built
// with, saying the version of Landlock this kernel confines an action
// by; the record's own where the kernel confines none, since no action
// runs here then.
func Given() string {
	landlock, err := confine.Landlock()
	if err != nil {
		return given.Value()
	}
	return given.Of(landlock)
}
