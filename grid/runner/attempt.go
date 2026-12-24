package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	connect "connectrpc.com/connect/v2"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/httpserver"
	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/registry"
)

const attemptLabel = "dev.frontseat.runner-attempt"

// attempt owns its private creation admission, records and directories.
type attempt struct {
	r                  *runner
	id, mine, hostPath string
	paths              paths
	description        *runnerv1.RunnerSandbox
	created            int
	creating           *httpserver.Requests
	// turns are the runner's turns of asking its gateway (runner.ask)
	// this attempt holds for a sandbox whose making may still be under
	// way: one it asked for and gave up on, or whose answer it lost. Its
	// cleanup removes that one in the turn, which stops its making, and
	// gives the turn back once it is removed or its making has ended.
	turns int64
}

func (r *runner) run(ctx context.Context, request []byte) ([]byte, error) {
	p, err := pathsOf(request)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	d, err := r.described(p.root)
	if err != nil {
		return nil, err
	}
	// A whole closure reserves its slots at once. No attempt holds a provider
	// while waiting for admission for one of its dependencies.
	r.admitOnce.Do(func() { r.admission = semaphore.NewWeighted(64) })
	weight := int64(len(d.Services) + 1)
	if err := r.admission.Acquire(ctx, weight); err != nil {
		return nil, err
	}
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		r.admission.Release(weight)
		return nil, err
	}
	id := hex.EncodeToString(bytes)
	a := &attempt{r: r, id: id, mine: filepath.Join(r.own, id), hostPath: path.Join(path.Base(r.own), id), paths: p, description: d}
	// Passed through by the gateway's runtime, to bind what is beneath.
	if err := os.Mkdir(a.mine, 0o711); err != nil {
		r.admission.Release(weight)
		return nil, err
	}
	a.creating, err = r.creations.begin(a.id)
	if err != nil {
		_ = os.Remove(a.mine)
		r.admission.Release(weight)
		return nil, err
	}
	r.removing.Add(1)
	defer func() {
		go func() {
			defer r.removing.Done()
			a.cleanUp(ctx, weight)
		}()
	}()
	// Build and validate every mount before creating the first sandbox.
	specs, err := a.specs(ctx)
	if err != nil {
		if code := status.Code(err); code != codes.Unknown {
			return nil, err
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	for i, spec := range specs {
		sb, err := a.running(ctx, spec)
		if err != nil {
			return nil, err
		}
		name := "test"
		if i < len(d.Services) {
			name = d.Services[i].Name
		}
		if err := a.routesReady(ctx, name); err != nil {
			return nil, err
		}
		if i < len(d.Services) {
			if err := a.ready(ctx, sb, d.Services[i]); err != nil {
				return nil, status.Errorf(codes.FailedPrecondition, "service %s: %v", d.Services[i].Entity, err)
			}
			continue
		}
		socket := filepath.Join(a.mine, "test", "runner")
		if err := r.listening(ctx, sb, socket); err != nil {
			return nil, err
		}
		// The test's sandbox writes the directory of its runner's socket:
		// it is reached as a socket itself, never through a link left there,
		// on every connection.
		conn, err := grpc.NewClient("passthrough:///runner", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDefaultCallOptions(grpc.ForceCodec(raw{})),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return confine.DialSocket(ctx, socket) }))
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		var answer []byte
		err = conn.Invoke(ctx, "/buildbarn.runner.Runner/Run", &request, &answer)
		return answer, err
	}
	return nil, fmt.Errorf("no test runner was prepared")
}

// cleanUp removes what the attempt made, and gives back the weight it
// holds of the runner's admission once that is gone. A removal that
// failed is tried again, waiting twice as long each time up to a minute,
// until it is gone or the runner is ending: then the weight is kept, and
// what is left is the next runner's sweep's.
func (a *attempt) cleanUp(ctx context.Context, weight int64) {
	wait := a.r.cleanups
	if wait <= 0 {
		wait = time.Second
	}
	for {
		gone, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		removed := a.remove(gone)
		cancel()
		if removed {
			a.r.admission.Release(weight)
			return
		}
		select {
		case <-a.r.ending:
			log.Printf("frontseat-runner: retaining %d occupied slots for unfinished cleanup of %s, as the runner ends", weight, a.id)
			return
		case <-time.After(wait):
		}
		log.Printf("frontseat-runner: cleaning up %s again", a.id)
		wait = min(2*wait, time.Minute)
	}
}

// madeAlready is whether the sandbox service's making of a sandbox has
// ended, however it did, or the service holds it no more.
func (r *runner) madeAlready(ctx context.Context, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	err := r.made(ctx, id)
	return err == nil || connect.CodeOf(err) == connect.CodeNotFound
}

// giveTurnsBack gives back the turns the attempt holds.
func (a *attempt) giveTurnsBack() {
	if a.turns > 0 {
		a.r.asking.Release(a.turns)
		a.turns = 0
	}
}

// running asks for a sandbox in the runner's turn, which it holds until
// the sandbox runs, and waits for it to run. One that did not come to
// run keeps its turn, for the attempt's cleanup to remove it in.
func (a *attempt) running(ctx context.Context, spec *sandboxv1.SandboxSpec) (string, error) {
	done, err := a.r.ask(ctx)
	if err != nil {
		return "", err
	}
	sb, err := a.create(ctx, spec)
	if err == nil {
		err = a.r.running(ctx, sb)
	}
	if err != nil {
		// Its making may go on, apart from whoever asked: the turn is
		// the cleanup's, which ends it.
		a.turns++
		return "", err
	}
	done()
	return sb, nil
}

func (a *attempt) create(ctx context.Context, spec *sandboxv1.SandboxSpec) (string, error) {
	if a.creating == nil {
		return "", fmt.Errorf("creation attempt is not registered")
	}
	index := a.created
	a.created++
	spec.Labels = map[string]string{label: "1", attemptLabel: a.id, "dev.frontseat.runner-order": fmt.Sprintf("%03d", index)}
	request := &sandboxv1.CreateSandboxRequest{Spec: spec, RequestId: fmt.Sprintf("%s-%d", a.id, index)}
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set(creationHeader, a.id)
	answer, err := a.r.sandboxes.CreateSandbox(ctx, request)
	if err != nil {
		return "", status.Errorf(codes.Unavailable, "creating service sandbox: %v", err)
	}
	sb := answer.GetSandbox()
	if sb.GetId() == "" || sb.GetSpec().GetLabels()[attemptLabel] != a.id {
		return "", fmt.Errorf("creation answered with no owned sandbox")
	}
	return sb.Id, nil
}

func (a *attempt) remove(ctx context.Context) bool {
	if a.creating == nil {
		return false
	}
	select {
	case <-a.r.creations.close(a.id, a.creating):
	case <-ctx.Done():
		return false
	}
	// Every admitted Create has returned from its server handler. No late
	// request can enter, so the private records are now a complete inventory.
	// Retry one transient deletion, without ever passing an undeleted consumer.
	for range 2 {
		sandboxes, err := a.r.labelled(ctx, attemptLabel, a.id)
		if err != nil {
			return false
		}
		slices.SortFunc(sandboxes, func(x, y *sandboxv1.Sandbox) int {
			return strings.Compare(y.GetSpec().GetLabels()["dev.frontseat.runner-order"], x.GetSpec().GetLabels()["dev.frontseat.runner-order"])
		})
		if len(sandboxes) == 0 {
			// Nothing it asked for was made, nor is being made.
			a.giveTurnsBack()
		}
		removed := true
		for _, sb := range sandboxes {
			if sb.GetSpec().GetLabels()[attemptLabel] != a.id {
				return false
			}
			var err error
			if a.turns > 0 {
				// The newest first, whose making may be under way, in the
				// turn it holds: removing it stops its making. The turn is
				// given back once it is removed, or its making has ended
				// all the same; the rest are removed in turns of their own.
				// One asked for again would wait on itself where the runner
				// has no more.
				err = a.r.removeNow(ctx, sb.Id)
				if err == nil || connect.CodeOf(err) == connect.CodeNotFound || a.r.madeAlready(ctx, sb.Id) {
					a.giveTurnsBack()
				}
			} else {
				err = a.r.remove(ctx, sb.Id)
			}
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				log.Printf("frontseat-runner: removing %s: %v", sb.Id, err)
				removed = false
				break
			}
		}
		if removed {
			// Its own to delete: the directory this attempt made, under
			// its own random name, which no sandbox holds any more.
			if err := os.RemoveAll(a.mine); err != nil {
				log.Printf("frontseat-runner: removing attempt files: %v", err)
				return false
			}
			return true
		}
	}
	return false
}

func (a *attempt) ownVolume(name, sub, at string, readOnly bool) *sandboxv1.Volume {
	return &sandboxv1.Volume{Name: name, Kind: sandboxv1.Volume_KIND_HOST, Source: a.r.host, Subpath: path.Join(a.hostPath, sub), Path: at, ReadOnly: readOnly}
}

func (a *attempt) bbVolume() *sandboxv1.Volume {
	return &sandboxv1.Volume{Name: "bb", Kind: sandboxv1.Volume_KIND_HOST, Source: a.r.bb, Path: "/bb", ReadOnly: true}
}

// directory makes a directory of the attempt's for its sandboxes, any
// user's to write, and over Kubernetes the sandbox user's own, reached
// through no link out of the attempt's.
func (a *attempt) directory(name string) error {
	mine, err := os.OpenRoot(a.mine)
	if err != nil {
		return err
	}
	defer mine.Close()
	at := filepath.FromSlash(name)
	if err := mine.MkdirAll(at, 0755); err != nil {
		return err
	}
	if err := mine.Chmod(at, 0777); err != nil {
		return err
	}
	if !a.r.claimed {
		return nil
	}
	return a.r.handTo(mine, at)
}

func (a *attempt) specs(ctx context.Context) ([]*sandboxv1.SandboxSpec, error) {
	root, err := os.OpenRoot(filepath.Join(a.r.worker, "build"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := plainDirectory(root, a.paths.root); err != nil {
		return nil, err
	}
	if err := plainDirectory(root, path.Join(a.paths.root, testservice.RuntimeDirectory)); err != nil {
		return nil, err
	}
	for _, dir := range []string{"test", "hidden", "temporaries"} {
		if err := a.directory(dir); err != nil {
			return nil, err
		}
	}
	// The test's /tmp, as a slot's is: an empty directory of this
	// attempt's, which the runner empties whole (--private-temporaries),
	// and not the image's, which holds root's (.X11-unix, mise) that
	// no runner may remove.
	if err := os.Chmod(filepath.Join(a.mine, "temporaries"), 0o777|os.ModeSticky); err != nil {
		return nil, err
	}
	if a.r.claimed {
		if err := a.temporaries(ctx); err != nil {
			return nil, err
		}
	}
	var specs []*sandboxv1.SandboxSpec
	for _, s := range a.description.Services {
		// The service's own image, run as it says, through its routes:
		// one workload, which the routes end with.
		routes, volumes, err := a.routes(s.Name, s.Routes)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, a.bbVolume())
		// As the user it says it runs as, writing what it says it writes.
		spec := &sandboxv1.SandboxSpec{Image: s.Service.Image, Wrapper: append(routes, "--"), Arguments: s.Service.Arguments, Environment: s.Service.Environment, Egress: &sandboxv1.Egress{Mode: sandboxv1.Egress_MODE_BLOCK},
			UserId: userID(s.GetService().GetUser()), Writable: s.GetService().GetWritable()}
		if s.Program != nil {
			spec.Image = a.r.image
			spec.Arguments = programArguments(s.Program)
			program, err := a.programVolumes(root, s)
			if err != nil {
				return nil, err
			}
			volumes = append(volumes, program...)
		}
		if a.r.claimed {
			written, err := a.claimed(ctx, s, spec)
			if err != nil {
				return nil, err
			}
			volumes = append(volumes, written...)
		}
		spec.Volumes = volumes
		specs = append(specs, spec)
	}
	if a.r.claimed {
		if err := a.handOver(root); err != nil {
			return nil, err
		}
	}
	// The test's: Frontseat's runner, through the test's routes, over the
	// action's directory of the worker's build directory alone, which runs
	// the action confined, as every runner sandbox's does.
	routes, volumes, err := a.routes("", a.description.Routes)
	if err != nil {
		return nil, err
	}
	volumes = append(volumes,
		&sandboxv1.Volume{Name: "action", Kind: sandboxv1.Volume_KIND_HOST, Source: path.Join(a.r.host, "build"), Subpath: a.paths.directory, Path: path.Join("/worker/build", a.paths.directory)},
		a.ownVolume("hidden", "hidden", path.Join("/worker/build", a.paths.root, testservice.RuntimeDirectory), true),
		a.ownVolume("runner", "test", "/runner", false), a.ownVolume("temporaries", "temporaries", "/tmp", false), a.bbVolume())
	specs = append(specs, &sandboxv1.SandboxSpec{Image: a.r.image, Wrapper: append(routes, "--"), Volumes: volumes, Writable: []string{"/dev/shm"}, Egress: &sandboxv1.Egress{Mode: sandboxv1.Egress_MODE_BLOCK},
		// Its /tmp is this attempt's alone, which runs this action alone.
		Arguments: []string{"/bb/frontseat-runner", "serve", "--listen", "/runner/runner", "--build", "/worker/build", "--private-temporaries", "--private-shm"}})
	return specs, nil
}

// claimed is what a service is given over Kubernetes, where its
// sandbox's workload runs as the sandbox's own user, every capability
// dropped, and that OpenShell makes it another is not proven: it is
// asked for as no user, and runs as the sandbox's whatever it says,
// which is logged; and each directory it says it writes is one of the
// claim's, the sandbox user's, mounted at that path in its image's
// place, holding each directory its image holds beneath it, made the
// sandbox user's too. One its image holds content beneath, anything that
// is no directory, is refused by name, since a directory of the claim
// starts empty and the service would not find what it ships there, as it
// does over a runtime. A volume its image declares beneath a directory
// it writes is given a mount of its own too, of the claim's directory
// for it, after the directory's: where no mount covers a volume, the
// runtime makes a directory of its own there, the image's owner's, over
// what the service writes, which the sandbox user may not change. One
// declared at a directory it writes is that directory's mount already;
// one declared elsewhere is left to the runtime, as it is over one.
func (a *attempt) claimed(ctx context.Context, s *runnerv1.RunnerService, spec *sandboxv1.SandboxSpec) ([]*sandboxv1.Volume, error) {
	if user := s.GetService().GetUser(); user != "" {
		log.Printf("frontseat-runner: service %s says it runs as user %s; over Kubernetes it runs as the sandbox's user, %d", s.GetName(), user, a.r.sandboxUser)
	}
	written := spec.Writable
	spec.UserId, spec.Writable = 0, nil
	if len(written) == 0 {
		return nil, nil
	}
	configuration, err := a.r.images.Started(ctx, spec.Image)
	if err != nil {
		return nil, unread("service "+s.GetName(), "the volumes its image declares", err)
	}
	volumesOf, err := beneathWritten(written, configuration.Volumes)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "service %s: %v", s.GetName(), err)
	}
	held, err := a.r.images.Holding(ctx, spec.Image, written)
	if err != nil {
		return nil, unread("service "+s.GetName(), "what its image holds where it writes", err)
	}
	for i, each := range held {
		if each.Content {
			return nil, status.Errorf(codes.FailedPrecondition, "service %s: entry %d of what it writes (writable) holds content in its image; over Kubernetes a directory it writes starts empty, and is not given in place of one its image fills", s.GetName(), i)
		}
		// What the image names is from outside: each is a clean path
		// beneath the directory, or nothing is made.
		for _, beneath := range each.Directories {
			if !filepath.IsLocal(beneath) || path.Clean(beneath) != beneath {
				return nil, status.Errorf(codes.FailedPrecondition, "service %s: entry %d of what it writes (writable) holds a directory in its image that is no path beneath it", s.GetName(), i)
			}
		}
	}
	var volumes []*sandboxv1.Volume
	for i, at := range written {
		dir := path.Join("writable", s.GetName(), strconv.Itoa(i))
		if err := a.directory(dir); err != nil {
			return nil, err
		}
		for _, beneath := range held[i].Directories {
			if err := a.directory(path.Join(dir, beneath)); err != nil {
				return nil, err
			}
		}
		volumes = append(volumes, a.ownVolume(fmt.Sprintf("writable-%d", i), dir, at, false))
		for j, beneath := range volumesOf[i] {
			if err := a.directory(path.Join(dir, beneath)); err != nil {
				return nil, err
			}
			volumes = append(volumes, a.ownVolume(fmt.Sprintf("writable-%d-%d", i, j), path.Join(dir, beneath), path.Join(at, beneath), false))
		}
	}
	return volumes, nil
}

// temporaries makes, over Kubernetes, the directories the test's image
// holds beneath /tmp in the test's own /tmp, which is mounted in its
// place: what the image's environment names there (its TMPDIR) is then
// there, as OpenShell's sandbox needs it to be when it starts. Nothing
// else of the image's /tmp is: its files are root's, and the runner
// empties the test's /tmp between two actions.
func (a *attempt) temporaries(ctx context.Context) error {
	held, err := a.r.images.Holding(ctx, a.r.image, []string{"/tmp"})
	if err != nil {
		return unread("the test's image", "what it holds beneath /tmp", err)
	}
	for _, beneath := range held[0].Directories {
		if !filepath.IsLocal(beneath) || path.Clean(beneath) != beneath {
			return status.Errorf(codes.FailedPrecondition, "the test's image holds a directory beneath /tmp that is no path beneath it")
		}
		if err := a.directory(path.Join("temporaries", beneath)); err != nil {
			return err
		}
	}
	return nil
}

// unread is an image, whose, that could not be read for what: what
// asking again would not mend is no failure of the grid's.
func unread(whose, what string, err error) error {
	code := codes.Unavailable
	if errors.Is(err, registry.ErrRefused) {
		code = codes.FailedPrecondition
	}
	return status.Errorf(code, "%s: %s: %v", whose, what, err)
}

// beneathWritten is, for each directory of written, the volumes of
// declared strictly beneath it and beneath no deeper one of written,
// each a clean path from it, in order, so that a volume is mounted after
// the volumes it lies within. What an image declares is from outside:
// each is an absolute path that climbs nowhere, or it is refused,
// without repeating it.
func beneathWritten(written, declared []string) ([][]string, error) {
	of := make([][]string, len(written))
	for _, volume := range declared {
		if !path.IsAbs(volume) || slices.Contains(strings.Split(volume, "/"), "..") {
			return nil, errors.New("its image declares a volume that is no absolute path, or climbs out of one")
		}
		volume = path.Clean(volume)
		owner, rel := -1, ""
		for i, at := range written {
			if volume == at {
				owner = -1
				break
			}
			beneath, ok := strings.CutPrefix(volume, strings.TrimSuffix(at, "/")+"/")
			if ok && (owner < 0 || len(at) > len(written[owner])) {
				owner, rel = i, beneath
			}
		}
		if owner >= 0 {
			of[owner] = append(of[owner], rel)
		}
	}
	for i := range of {
		slices.Sort(of[i])
		of[i] = slices.Compact(of[i])
	}
	return of, nil
}

// handOver makes the action's directory of the build directory the
// sandbox user's to write, over Kubernetes, as the worker's mount is any
// user's to write on the local stack, where it keeps no mode: each
// directory of it, reached through no link, and no file, which the
// worker may have linked from what it keeps for every action.
func (a *attempt) handOver(root *os.Root) error {
	return fs.WalkDir(root.FS(), a.paths.directory, func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		return a.r.handTo(root, filepath.FromSlash(at))
	})
}

// programRoot is where a program's sandbox holds its prepared root.
const programRoot = "/runtime/root"

// programArguments is how a service's program is started in its
// sandbox: by the confiner the sandbox holds, in the directory it was
// prepared to run in, told its prepared root, which says what it is
// told (confine.ActionFile), told it is a service's program
// (confine.Program), and then its command, as the daemon prepared it.
func programArguments(p *runnerv1.RunnerProgram) []string {
	return programCommand(p, []string{confine.Program}, p.Arguments)
}

// programReadiness is how a readiness command of a service's program is
// run: as the program is, in its prepared environment, but no program
// itself, so that the image's own tools may probe it.
func programReadiness(p *runnerv1.RunnerProgram, command []string) []string {
	return programCommand(p, nil, command)
}

// programCommand is a command run as a service's program is, the
// confiner told the options given.
func programCommand(p *runnerv1.RunnerProgram, options, command []string) []string {
	up, _ := filepath.Rel("/"+p.Directory, "/")
	out := append([]string{confine.Confiner, "at", path.Join(programRoot, p.Directory), "run", programRoot, filepath.ToSlash(up)}, options...)
	return append(append(out, "--"), command...)
}

// userID is the user a service says it runs as, by number, as a sandbox
// is told it; zero, its image's own, where it says none. What a service
// is held to (testservice) has refused any other.
func userID(user string) uint32 {
	id, err := strconv.ParseUint(user, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(id)
}
