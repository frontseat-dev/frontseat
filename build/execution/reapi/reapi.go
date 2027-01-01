// Package reapi runs actions on a grid that speaks the Remote Execution
// API. It is how frontseat builds: the daemon sends an action's inputs
// and its command, the grid runs it or answers from what it kept, and the
// daemon reads back what the action printed and what it left.
//
// The grid is not frontseat's. Any service that speaks the protocol is
// one, and a daemon speaks to the one it is given: it speaks only the
// standard protocol, and what Buildbarn documents beyond it.
package reapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/balancer"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/chunker"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/command"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/filemetadata"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/access"
	"github.com/frontseat-dev/frontseat/common/confine"

	"github.com/frontseat-dev/frontseat/core/telemetry"
)

func init() {
	// The SDK allocates this buffer per file, even for tiny batched inputs.
	// It also bounds ByteStream chunks. Set it once before any client starts.
	chunker.IOBufferSize = 64 << 10
}

// Config says which grid.
type Config struct {
	// Address is the grid's address, host:port.
	Address string
	// Instance is the instance name asked of: the one an action is
	// looked up in first, and the one it is run under.
	Instance string
	// Reads are other instances of the grid an action's result is looked
	// up in, in this order, after Instance and before the action is run;
	// none is run under. What one of them kept is used as any result is
	// (Execute), where the grid holds every file it names. Each is asked
	// once when the grid is dialled, and one the grid does not serve the
	// daemon is refused then (Unread).
	Reads []string
	// Access is how a grid that asks who a daemon is, is asked. Empty,
	// the grid is asked in the clear.
	Access access.Config
	// Log is where the daemon says what a person who reads its log
	// should know of the grid, a line each: an instance of Reads the
	// grid answers other than with what it kept or that it kept nothing,
	// once of each. None, it is said to telemetry alone.
	Log io.Writer
}

// Grid is a grid a daemon runs its actions on.
type Grid struct {
	prioritizeSetup bool
	address         string
	disk            *outputCache
	local           LocalRunner
	hosts           hostReads
	uploads         uploads
	client          *client.Client
	// reads are the other instances an action is looked up in, in order,
	// after the client's own.
	reads []string
	// batchAtMost is the most the grid says a batch carries, 0 where it
	// sets no limit: what the records an index names are read in
	// (prefetch).
	batchAtMost int64
	files       filemetadata.Cache
	// access is how the grid is asked: its token's file is named where
	// the grid stops admitting the daemon.
	access access.Config
	// log is where what a person should know of the grid is said
	// (Config.Log); told, under mu, the entries of reads said so, by
	// their place.
	log  io.Writer
	mu   sync.Mutex
	told []bool
	// memo is what the grid keeps of observed actions (observed).
	memo memo
	// stored is what the daemon saw the grid hold of the directories
	// actions left (outputs).
	stored stored
	// mark is what tells this grid apart from another (Vouch).
	mark mark
}

var _ execution.Executor = (*Grid)(nil)

// Dial reaches a grid and asks what it serves. A grid that does not
// answer, or serves no execution, is an error here and not at the first
// action.
func Dial(ctx context.Context, config Config) (*Grid, error) {
	ctx = access.Watch(ctx)
	options, shaken, err := config.Access.Options(telemetry.GRPCOptions(ctx)...)
	if err != nil {
		return nil, fmt.Errorf("reapi: the grid at %s: %w", config.Address, err)
	}
	// As the grid's client dials when it is given parameters
	// (client.NewClient): a pool of connections, each asking up to the
	// client's default of requests at once. It is dialled here, with the
	// options the asset service is dialled with, since what the client
	// adds to its parameters' options would replace their transport's.
	// The address is handed to the dialer as it is, as gRPC's Dial did.
	pool, err := balancer.NewRRConnPool(ctx, client.DefaultMaxConcurrentRequests, func(context.Context) (*grpc.ClientConn, error) {
		return grpc.NewClient("passthrough:///"+config.Address, options...)
	})
	if err != nil {
		return nil, fmt.Errorf("reapi: the grid at %s: %w", config.Address, err)
	}
	c, err := client.NewClientFromConnection(ctx, config.Instance, pool, pool)
	if err != nil {
		pool.Close()
		return nil, unanswered(ctx, config, shaken, err)
	}
	capabilities, err := c.GetCapabilities(ctx)
	if err != nil {
		c.Close()
		return nil, unanswered(ctx, config, shaken, err)
	}
	// REAPI zero means unlimited. The SDK copies it literally and then
	// starts one upload goroutine per blob. Keep its normal batch size.
	if c.MaxBatchSize == 0 {
		c.MaxBatchSize = client.DefaultMaxBatchSize
	}
	if !capabilities.GetExecutionCapabilities().GetExecEnabled() {
		c.Close()
		return nil, fmt.Errorf("reapi: the grid at %s executes nothing for the daemon's own instance (grid.instance)", config.Address)
	}
	if err := readable(ctx, c, config.Reads); err != nil {
		c.Close()
		return nil, fmt.Errorf("reapi: the grid at %s: %w", config.Address, err)
	}
	// A file is read every time it is sent. A daemon outlives a build,
	// and a digest remembered by a file's path would be sent for the file
	// after it changed: the build would be of source that is no longer
	// there.
	g := &Grid{address: config.Address, client: c, reads: slices.Clone(config.Reads), files: filemetadata.NewNoopCache(), access: config.Access, log: config.Log, told: make([]bool, len(config.Reads)), batchAtMost: capabilities.GetCacheCapabilities().GetMaxBatchTotalSizeBytes()}
	for _, r := range capabilities.GetExecutionCapabilities().GetExecutionPriorityCapabilities().GetPriorities() {
		if r != nil && r.MinPriority <= setupPriority && setupPriority <= r.MaxPriority {
			g.prioritizeSetup = true
			break
		}
	}
	return g, nil
}

// REAPI uses lower numbers for higher priority. Request one step above
// the default so shared prerequisites can unblock their consumers.
const setupPriority = -1

// nothing is the digest of bytes that are no Action message, and so of
// no action any instance kept: what an instance answers for it says
// whether it is served, and nothing of what it kept.
var nothing = digest.NewFromBlob([]byte("frontseat: no action is these bytes")).ToProto()

// readable asks the grid's cache, once, of each instance a daemon reads,
// and refuses one it answers it does not serve, as Buildbarn answers an
// instance's name it rejects or one it serves no one, and that alone
// (InvalidArgument: its action cache's "Invalid instance name", a
// demultiplexer's "Unknown instance name", bb-storage at ae61334):
// asked again, it would answer the same. Every other answer passes: that
// it kept nothing is the answer of an instance served, and a failure,
// PermissionDenied among it, may pass, Buildbarn answering it for an
// authorizer it cannot reach or a token run out as well as for an
// instance it does not let the daemon read (bb-storage's remoteAuthorizer):
// each action meets it as nothing kept. A grid that keeps every
// instance's results in one cache and lets anyone read it, as the local
// stack's, serves every name, and answers one mistyped as one that kept
// nothing: nothing here tells the two apart.
func readable(ctx context.Context, c *client.Client, reads []string) error {
	for i, instance := range reads {
		_, err := once(ctx, c, instance, nothing)
		if status.Code(err) == codes.InvalidArgument {
			return &unread{entry: i + 1, said: err}
		}
	}
	return nil
}

// Close lets the grid go.
func (g *Grid) Close() error {
	if runner, ok := g.local.(io.Closer); ok {
		return errors.Join(runner.Close(), g.client.Close())
	}
	if g.disk != nil && g.disk.client != nil {
		return errors.Join(g.disk.client.Close(), g.client.Close())
	}
	return g.client.Close()
}

// A directory has one namespace for files, links and subdirectories.
type directoryNames map[string]bool

func (seen directoryNames) add(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("%q is not a file name", name)
	}
	if seen[name] {
		return fmt.Errorf("it lists %q twice", name)
	}
	seen[name] = true
	return nil
}

// named validates names and file digests in a stored directory.
func named(d *repb.Directory) error {
	if d == nil {
		return fmt.Errorf("stored directory is missing")
	}
	seen := directoryNames{}
	for _, file := range d.GetFiles() {
		if err := seen.add(file.GetName()); err != nil {
			return err
		}
		if err := requiredDigest(file.GetName(), file.GetDigest()); err != nil {
			return err
		}
	}
	for _, link := range d.GetSymlinks() {
		if err := seen.add(link.GetName()); err != nil {
			return err
		}
	}
	for _, child := range d.GetDirectories() {
		if err := seen.add(child.GetName()); err != nil {
			return err
		}
		if err := requiredDigest(child.GetName(), child.GetDigest()); err != nil {
			return err
		}
	}
	return nil
}

// The SDK digest decoder assumes a present message. Validate at the common
// stored-directory boundary so listing, merging and restoring all refuse
// missing or malformed digests before calling it.
func requiredDigest(name string, value *repb.Digest) error {
	if value == nil {
		return fmt.Errorf("stored entry %q has no digest", name)
	}
	_, err := digest.NewFromProto(value)
	if err != nil {
		return fmt.Errorf("stored entry %q: %w", name, err)
	}
	return nil
}

var _ execution.Preparing = (*Grid)(nil)

// Prepare implements execution.Preparing: the action as the grid is sent it,
// made once, known by its digest, which is everything that decides its
// answer. Nothing is asked of the grid, and no file is read that the
// action's files already answer for. What is made is what the action is
// looked up by, what the grid is sent of it, and what is run.
func (g *Grid) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	rooting, rooted := telemetry.Start(ctx, "grid.root", attribute.String("label", action.Label))
	made, err := g.described(rooting, &action)
	rooted.SetAttributes(attribute.Int("blobs", len(made.blobs)))
	telemetry.End(rooted, err)
	if err != nil {
		return execution.Prepared{}, err
	}
	return execution.Prepared{
		Key:     fmt.Sprintf("%s-%d", made.action.Digest.Hash, made.action.Digest.Size),
		Execute: func(ctx context.Context) (execution.Result, error) { return g.execute(ctx, action, made) },
	}, nil
}

// description is an action as the grid is sent it: the action and the
// command it names, everything else the grid must hold for it but what
// it holds already, and its root's digest. It is made once for an
// action and changed by no one.
type description struct {
	record          bool // local input mount, independent of weak cache lookup
	overlaps        bool
	request         *repb.Action
	action, command *uploadinfo.Entry
	blobs           []*uploadinfo.Entry
	root            digest.Digest
}

// A directory input may contain an output path without supplying any
// file at that path. Refine the declaration against the prepared tree.
// A subtree held only in CAS stays conservative without a remote read.
func (d description) hasStagedOutput(action execution.Action) bool {
	if !action.LeavesStaged() {
		return false
	}
	if !action.Observed {
		return true
	}
	staged := stagedRoot{made: inputBlobs(d.blobs)}
	top, err := staged.directory(d.root)
	if err != nil {
		return true
	}
	for _, output := range action.Outputs {
		at := path.Join(action.WorkingDirectory, output)
		if at == "." {
			return true
		}
		if _, _, found, err := stagedAt(top, at); err != nil || found {
			return true
		}
	}
	return false
}

// described returns an action as the grid is sent it.
func (g *Grid) described(ctx context.Context, prepared *execution.Action) (made description, err error) {
	if made.root, made.blobs, err = g.root(ctx, *prepared); err != nil {
		return description{}, err
	}
	act := &repb.Action{InputRootDigest: made.root.ToProto(), Platform: prepared.PlatformMessage()}
	made.overlaps = made.hasStagedOutput(*prepared)
	if g.local == nil && prepared.Observed && made.overlaps {
		// Unread files can pass through an output tree. A later removal
		// is invisible to the record. Salt suppresses weak publication.
		act.Salt = []byte("frontseat/staged-outputs")
	}
	// Hash the template before substituting its ID or applying local
	// executor settings. Observed lookups must see the resolved command.
	if len(prepared.ActionIDArguments) > 0 {
		command, err := digest.NewFromMessage(g.wireCommand(*prepared))
		if err != nil {
			return description{}, err
		}
		act.CommandDigest = command.ToProto()
		id, err := digest.NewFromMessage(act)
		if err != nil {
			return description{}, err
		}
		args := slices.Clone(prepared.Arguments)
		for _, i := range prepared.ActionIDArguments {
			if i <= 0 || i >= len(args) {
				return description{}, fmt.Errorf("reapi: invalid action ID argument index %d", i)
			}
			args[i] = id.Hash
		}
		prepared.Arguments = args
	}
	action := *prepared
	// The command and the platform are said as the weak key of an
	// observed action names them (execution.WeakDigest).
	if g.local != nil && len(action.Arguments) > 0 && action.Arguments[0] == "mise" {
		tool, err := localMise()
		if err != nil {
			return description{}, err
		}
		action.Arguments = slices.Clone(action.Arguments)
		action.Arguments[0] = tool
	}
	if made.command, err = uploadinfo.EntryFromProto(g.wireCommand(action)); err != nil {
		return description{}, err
	}
	act.CommandDigest = made.command.Digest.ToProto()
	if g.local != nil {
		if err := made.localAction(action, act, &g.hosts); err != nil {
			return description{}, err
		}
	}
	if made.action, err = uploadinfo.EntryFromProto(act); err != nil {
		return description{}, err
	}
	return made, nil
}

// Execute implements execution.Executor. An action a file of which the run
// wrote once it was made ready is made ready again (execution.ErrRewritten):
// once for each such write at most, since one made ready again as the
// action it was before is not asked for again.
func (g *Grid) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	for before := ""; ; {
		made, err := g.Prepare(ctx, action)
		if err != nil {
			return execution.Result{}, err
		}
		if result, err := made.Execute(ctx); !errors.Is(err, execution.ErrRewritten) || made.Key == before {
			return result, err
		}
		before = made.Key
	}
}

// sendInputs makes the action, command and input files available in storage.
func (g *Grid) sendInputs(ctx context.Context, action execution.Action, made description) error {
	sending, sent := telemetry.Start(ctx, "grid.send")
	missing, moved, err := g.upload(sending, append(made.blobs, made.command, made.action)...)
	sent.SetAttributes(attribute.Int("missing", len(missing)), attribute.Int64("bytes", moved))
	telemetry.End(sent, err)
	if err != nil {
		// What could not be sent may be a file that is no longer what the
		// run found: whoever holds the files is asked again, and says so.
		if action.Files != nil {
			for _, blob := range made.blobs {
				if blob.Path == "" {
					continue
				}
				hash, size, _, changed := action.Files.File(blob.Path)
				if changed != nil {
					err = changed
					break
				}
				// The run's files hold it to other content than it was
				// described with: the run wrote it since, and the action
				// is another now (execution.ErrRewritten).
				if hash != blob.Digest.Hash || size != blob.Digest.Size {
					return fmt.Errorf("reapi: %s: %w", action.Label, execution.ErrRewritten)
				}
			}
		}
		return fmt.Errorf("reapi: %s: sending its inputs: %w", action.Label, err)
	}
	return nil
}

// execute has an action answered, as it was made ready (Prepare).
func (g *Grid) execute(ctx context.Context, action execution.Action, made description) (result execution.Result, err error) {
	if len(action.Arguments) == 0 {
		return execution.Result{}, errors.New("reapi: the action runs nothing")
	}
	start := time.Now()
	ctx, span := telemetry.Start(access.Watch(ctx), "grid", attribute.String("label", action.Label))
	defer func() {
		err = g.said(ctx, executionError(err))
		telemetry.End(span, err)
	}()
	actionEntry, blobs, root := made.action, made.blobs, made.root
	// When a result can carry an input through unchanged, uploading it
	// can restore an evicted output needed to validate the cached result.
	sent := made.overlaps
	if sent {
		if err := g.sendInputs(ctx, action, made); err != nil {
			return execution.Result{}, err
		}
	}

	// The grid's cache is asked first: a scheduler runs what it is sent,
	// and it is the client that knows an answer is already kept. A fresh
	// action is asked of no cache: that is what makes it fresh, the
	// daemon not looking. The grid is sent skip_cache_lookup too, which
	// Buildbarn's scheduler does not read, since it looks in no cache;
	// it may join the action to a run of the same digest under the same
	// instance that is under way, which is a run of it all the same.
	//
	// An observed action not kept by its exact key is looked for among
	// what was seen of actions of its weak key (observed).
	var done *repb.ActionResult
	// found is the result of an observed action that was found, which the
	// daemon knows once its observation is read.
	var found known
	exact, observed := execution.Lookups(action)
	if exact {
		if done, found.instance, err = g.kept(ctx, actionEntry.Digest, action.Observed); err != nil {
			return execution.Result{}, fmt.Errorf("reapi: %s: %w", action.Label, err)
		}
		found.key = actionEntry.Digest
	}
	var own execution.Digest
	if action.Observed {
		if own, err = g.observationKey(action, made.request, sent); err != nil {
			return execution.Result{}, fmt.Errorf("observation key %s: %w", action.Label, err)
		}
	}
	if done == nil && observed && own.Hash != "" {
		if done, found, err = g.observed(ctx, action, own, root, blobs); err != nil {
			return execution.Result{}, fmt.Errorf("reapi: %s: %w", action.Label, err)
		}
	}
	cached := done != nil
	// An observed action's answer says what it touched by a record the
	// grid's storage holds: one kept whose record cannot be read, or was
	// let go of, is a miss, and the action is run again.
	var seen *execution.Observation
	// What an action that generates source in place changed is its
	// answer: one kept that says nothing of it that can be believed is
	// a miss too.
	var changes []execution.Change
	if done != nil && action.Changes {
		var said bool
		if changes, said, err = g.changed(ctx, done); err != nil {
			return execution.Result{}, fmt.Errorf("reapi: %s: %w", action.Label, err)
		}
		if !said {
			done, cached = nil, false
		}
	}
	if done != nil && action.Observed {
		if seen = g.observation(ctx, done); seen == nil {
			done, cached = nil, false
		}
	}
	if done == nil {
		if !sent {
			if err := g.sendInputs(ctx, action, made); err != nil {
				return execution.Result{}, err
			}
		}
		running, ran := telemetry.Start(ctx, "grid.run")
		if g.local != nil {
			done, err = g.local.Run(running, actionEntry.Digest.ToProto(), made.request, made.record, action.CPU, action.MemoryBytes)
		} else {
			// Scheduling hints belong to Execute alone. Neither the command
			// nor its platform should change when estimates are adjusted.
			if action.CPU > 0 && action.MemoryBytes > 0 {
				running = metadata.AppendToOutgoingContext(running,
					"frontseat-cpu", strconv.FormatInt(action.CPU, 10),
					"frontseat-memory-bytes", strconv.FormatInt(action.MemoryBytes, 10))
			}
			done, cached, err = g.run(running, action.Label, actionEntry.Digest, action.Fresh, action.SharedSetup)
		}
		telemetry.End(ran, err)
		if err != nil {
			return execution.Result{}, execution.Changeable(action, execution.Observable(action, ungiven(action, err)))
		}
		if action.Changes && done.GetExitCode() == 0 {
			var said bool
			if changes, said, err = g.changed(ctx, done); err != nil {
				return execution.Result{}, fmt.Errorf("reapi: %s: %w", action.Label, err)
			}
			if !said {
				return execution.Result{}, fmt.Errorf("reapi: %s: %w", action.Label, execution.ErrUnchanged)
			}
		}
		// A failed command has diagnostics but no reusable observation.
		if action.Observed && done.GetExitCode() == 0 {
			if seen = g.observation(ctx, done); seen == nil {
				return execution.Result{}, fmt.Errorf("reapi: %s: the grid ran it observed and kept no record of what it touched that can be read: %w", action.Label, execution.ErrUnobserved)
			}
		}
		if g.local != nil && done.GetExitCode() == 0 {
			if _, err := g.client.UpdateActionResult(ctx, &repb.UpdateActionResultRequest{ActionDigest: actionEntry.Digest.ToProto(), ActionResult: done}); err != nil {
				return execution.Result{}, fmt.Errorf("cache %s: %w", action.Label, err)
			}
		}
		// The grid keeps what it ran where it succeeded alone
		// (Buildbarn's cachingBuildExecutor), under the daemon's own
		// instance, by its exact key.
		found = known{instance: g.client.InstanceName, key: actionEntry.Digest}
		if !cached && done.GetExitCode() != 0 {
			found = known{}
		}
	}
	g.found(action, own, found, done, seen)
	span.SetAttributes(attribute.Bool("cached", cached))
	if !cached && done.GetExitCode() == 0 {
		traceFilesystem(span, made, done)
	}
	result = execution.Result{
		ExitCode: int(done.GetExitCode()),
		Cached:   cached,
		Action:   execution.Digest{Hash: actionEntry.Digest.Hash, Size: actionEntry.Digest.Size},
	}
	if found.key.Hash != "" {
		result.Kept = &execution.Kept{Instance: found.instance, Action: execution.Digest{Hash: found.key.Hash, Size: found.key.Size}}
	}
	// The worker says when it ran the action and for how long. What a
	// cache answered with was run for another, at another time.
	if ran := done.GetExecutionMetadata(); !cached && ran.GetExecutionStartTimestamp().IsValid() && ran.GetExecutionCompletedTimestamp().IsValid() {
		result.Started = ran.GetExecutionStartTimestamp().AsTime()
		result.Worked = ran.GetExecutionCompletedTimestamp().AsTime().Sub(result.Started)
	}
	if !cached {
		ran := done.GetExecutionMetadata()
		result.Queued = queueTime(ran.GetQueuedTimestamp(), ran.GetWorkerStartTimestamp())
	}
	if held := done.GetStdoutDigest(); held.GetSizeBytes() > 0 {
		result.StdoutHeld = execution.Digest{Hash: held.GetHash(), Size: held.GetSizeBytes()}
	}
	if size := done.GetStdoutDigest().GetSizeBytes(); action.StdoutAtMost > 0 && len(done.GetStdoutRaw()) == 0 && size > action.StdoutAtMost {
		// What its plugin could not be given is not brought.
		result.StdoutNotBrought = size
	} else if result.Stdout, err = g.printed(ctx, done.GetStdoutRaw(), done.GetStdoutDigest()); err != nil {
		return execution.Result{}, fmt.Errorf("reapi: %s: its output: %w", action.Label, err)
	}
	if result.Stderr, err = g.printed(ctx, done.GetStderrRaw(), done.GetStderrDigest()); err != nil {
		return execution.Result{}, fmt.Errorf("reapi: %s: its output: %w", action.Label, err)
	}
	if result.Outputs, err = g.outputs(ctx, done, action.StoreOutputDirectories && (!cached || found.instance == g.client.InstanceName)); err != nil {
		return execution.Result{}, fmt.Errorf("reapi: %s: its outputs: %w", action.Label, err)
	}
	result.Observation = seen
	result.Changes = changes
	result.Duration = time.Since(start)
	return result, nil
}

// parts records how a run went on the grid, as the grid says, a span for
// each part of it beneath the run: waiting for a worker once queued,
// fetching its inputs, running it and sending back what it left. The
// times are the grid's (the scheduler's and the worker's clocks), not the
// daemon's, and are recorded as said, never moved: on a grid whose clocks
// differ from the daemon's, or for a run joined to one already under way,
// whose queued time is the first asker's, a part may lie outside the run.
// What falls between the parts (a worker setting up before it fetches,
// and after it has sent back) is in none. Where the grid said none of
// it, nothing is recorded.
func parts(ctx context.Context, ran *repb.ExecutedActionMetadata) {
	telemetry.Lapse(ctx, "grid.queued", when(ran.GetQueuedTimestamp()), when(ran.GetWorkerStartTimestamp()))
	telemetry.Lapse(ctx, "grid.fetch", when(ran.GetInputFetchStartTimestamp()), when(ran.GetInputFetchCompletedTimestamp()))
	telemetry.Lapse(ctx, "grid.execute", when(ran.GetExecutionStartTimestamp()), when(ran.GetExecutionCompletedTimestamp()))
	telemetry.Lapse(ctx, "grid.upload", when(ran.GetOutputUploadStartTimestamp()), when(ran.GetOutputUploadCompletedTimestamp()))
}

// queueTime keeps a measured zero distinct from an absent timestamp
// or a worker clock behind the scheduler's.
func queueTime(queued, taken *timestamppb.Timestamp) *time.Duration {
	if !queued.IsValid() || !taken.IsValid() {
		return nil
	}
	wait := taken.AsTime().Sub(queued.AsTime())
	if wait < 0 || !queued.AsTime().Add(wait).Equal(taken.AsTime()) {
		return nil
	}
	return &wait
}

// when is the time a worker said, or none where it said none.
func when(stamp *timestamppb.Timestamp) time.Time {
	if !stamp.IsValid() {
		return time.Time{}
	}
	return stamp.AsTime()
}

// kept is what the grid's cache kept of an action: under the daemon's
// own instance, and else under each instance it reads, in the order it
// was given them; nil where none kept it.
//
// What another instance kept is used as what the daemon's own kept is,
// and its files are read under the daemon's own instance, the grid
// keeping files by their digest alone (Buildbarn's storage does). It is
// a result a worker of the grid wrote, as every result is, since no
// client may write the grid's cache: whoever reads an instance trusts
// the workers that run its actions as its own, which is the trust the
// owner accepted in having main's builds read what branches and
// workspaces built.
//
// An instance read is a shortcut, and running the action is always
// right: what one answers other than a result is taken for nothing kept,
// and so is a result that names a file the grid does not hold under the
// daemon's own instance (held). The daemon's own instance failing fails
// the action, as it did before any other was read.
//
// Of an observed action, a result is kept only where the record of what
// it touched can be read (observation): the grid's cache holds a result
// whole where it holds the files the action left, which the record is
// none of, so a record the grid's storage let go of leaves a result that
// cannot be used, of the daemon's own instance as of one it reads. The
// next instance is then asked, as where nothing was kept: what main kept
// long ago, whose record no build has read since, is no reason to run
// what a branch built just now.
func (g *Grid) kept(ctx context.Context, action digest.Digest, observed bool) (*repb.ActionResult, string, error) {
	usable := func(done *repb.ActionResult) bool { return !observed || g.observation(ctx, done) != nil }
	done, err := g.client.GetActionResult(ctx, &repb.GetActionResultRequest{
		InstanceName: g.client.InstanceName,
		ActionDigest: action.ToProto(),
	})
	switch {
	case err == nil:
		if usable(done) {
			return done, g.client.InstanceName, nil
		}
	case status.Code(err) != codes.NotFound:
		return nil, "", fmt.Errorf("asking the cache: %w", err)
	}
	for i, instance := range g.reads {
		done, err := once(ctx, g.client, instance, action.ToProto())
		if err != nil {
			g.missed(ctx, i+1, err)
			continue
		}
		whole, err := g.held(ctx, done, g.tree)
		if err != nil {
			return nil, "", fmt.Errorf("asking the grid for what grid.reads' entry %d kept of it: %w", i+1, err)
		}
		if whole && usable(done) {
			return done, instance, nil
		}
	}
	return nil, "", nil
}

// missed tells what an instance read answered, by its entry of
// grid.reads, where it answered other than that it kept nothing: to the
// action's span each time, and in the daemon's log and to telemetry once
// of each entry for as long as the daemon runs, since every action meets
// it and a person would find each of their actions run, not why. Said
// by the entry and the code alone: the instance's name and the grid's
// words, which repeat it, are not. An action cancelled is no answer.
func (g *Grid) missed(ctx context.Context, entry int, err error) {
	code := status.Code(err)
	if code == codes.NotFound || ctx.Err() != nil {
		return
	}
	trace.SpanFromContext(ctx).AddEvent("grid.reads unanswered", trace.WithAttributes(attribute.Int("entry", entry), attribute.String("code", code.String())))
	g.mu.Lock()
	first := !g.told[entry-1]
	g.told[entry-1] = true
	g.mu.Unlock()
	if !first {
		return
	}
	said := fmt.Sprintf("the grid answered %s when asked what grid.reads' entry %d kept: every action is looked up there as one it kept nothing of, and run where nothing else kept it; said once, while the daemon runs", code, entry)
	telemetry.Message(ctx, log.SeverityWarn, said)
	if g.log != nil {
		fmt.Fprintln(g.log, "frontseat:", said)
	}
}

// once asks the grid's cache of an instance the daemon reads what it
// kept of an action, once: what it answers other than a result is
// nothing kept, and asking it again, as the client asks its own instance
// again, would hold up each action for a shortcut.
func once(ctx context.Context, c *client.Client, instance string, action *repb.Digest) (done *repb.ActionResult, err error) {
	err = c.CallWithTimeout(ctx, "GetActionResult", func(ctx context.Context) error {
		done, err = repb.NewActionCacheClient(c.Connection()).GetActionResult(ctx, &repb.GetActionResultRequest{InstanceName: instance, ActionDigest: action}, c.RPCOpts()...)
		return err
	})
	return done, err
}

// held is whether the grid holds, under the daemon's own instance, every
// file a result names: what the action printed where it was not answered
// in the result itself, each file it left, the tree of each directory it
// left and every file in that tree. The directories of a tree are not
// asked for: the daemon stores each from the tree (outputs). A file of
// no bytes is held by every grid; a result that names a file or a tree
// by no digest, or by one that is none, is none to use, and so is one
// whose tree the grid lets go of before it is read. Only the grid
// failing to answer otherwise is an error. Each tree is read by read.
func (g *Grid) held(ctx context.Context, done *repb.ActionResult, read func(context.Context, digest.Digest) (*repb.Tree, bool, error)) (bool, error) {
	var named []*repb.Digest
	// What was printed is named by no digest where nothing was printed.
	if printed := done.GetStdoutDigest(); len(done.GetStdoutRaw()) == 0 && printed != nil {
		named = append(named, printed)
	}
	if printed := done.GetStderrDigest(); len(done.GetStderrRaw()) == 0 && printed != nil {
		named = append(named, printed)
	}
	for _, file := range done.GetOutputFiles() {
		named = append(named, file.GetDigest())
	}
	var trees []digest.Digest
	for _, directory := range done.GetOutputDirectories() {
		tree, sound := digestOf(directory.GetTreeDigest())
		if !sound {
			return false, nil
		}
		named = append(named, directory.GetTreeDigest())
		trees = append(trees, tree)
	}
	if whole, err := g.holds(ctx, named); err != nil || !whole {
		return false, err
	}
	named = named[:0]
	for _, at := range trees {
		tree, found, err := read(ctx, at)
		if err != nil || !found {
			return false, err
		}
		for _, directory := range append([]*repb.Directory{tree.GetRoot()}, tree.GetChildren()...) {
			for _, file := range directory.GetFiles() {
				named = append(named, file.GetDigest())
			}
		}
	}
	return g.holds(ctx, named)
}

// tree is a tree of a result, read from the grid's storage; false where
// it was held when asked of and let go of since: the grid holds it no
// longer, and the action is run.
func (g *Grid) tree(ctx context.Context, at digest.Digest) (*repb.Tree, bool, error) {
	tree := &repb.Tree{}
	if _, err := g.client.ReadProto(ctx, at, tree); err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	return tree, true, nil
}

// holds is whether the grid holds every file of these digests under the
// daemon's own instance. The empty blob's digest is held by every grid;
// no digest, and one that is none (of no bytes and another hash among
// it), is held by none.
func (g *Grid) holds(ctx context.Context, named []*repb.Digest) (bool, error) {
	var asked []digest.Digest
	for _, each := range named {
		file, sound := digestOf(each)
		switch {
		case !sound:
			return false, nil
		case file == digest.Empty:
			continue
		}
		asked = append(asked, file)
	}
	if len(asked) == 0 {
		return true, nil
	}
	missing, err := g.client.MissingBlobs(ctx, asked)
	return len(missing) == 0, err
}

// digestOf is the digest a result names, and whether it is one: given, a
// hash of the grid's digest function, and of no bytes only where its
// hash is the empty blob's.
func digestOf(given *repb.Digest) (digest.Digest, bool) {
	if given == nil {
		return digest.Digest{}, false
	}
	file, err := digest.NewFromProto(given)
	if err != nil || (file.Size == 0 && file != digest.Empty) {
		return digest.Digest{}, false
	}
	return file, true
}

// run has the grid execute an action and returns its answer, and whether
// the grid answered from what it kept after all. One that is fresh is
// sent skip_cache_lookup, and a grid that answers it from its cache all
// the same (cached_result) is refused: what a release ships is made for
// it.
func (g *Grid) run(ctx context.Context, label string, action digest.Digest, fresh, sharedSetup bool) (*repb.ActionResult, bool, error) {
	request := &repb.ExecuteRequest{
		InstanceName:    g.client.InstanceName,
		ActionDigest:    action.ToProto(),
		SkipCacheLookup: fresh,
	}
	if sharedSetup && g.prioritizeSetup {
		request.ExecutionPolicy = &repb.ExecutionPolicy{Priority: setupPriority}
	}
	operation, err := g.client.ExecuteAndWait(ctx, request)
	if err != nil {
		// A grid may say in the call itself, before any operation, that it
		// no longer holds something the action was handed, as it may in
		// the operation's answer: the run starts over (execution.ErrNotKept).
		if said, is := status.FromError(err); is && gone(said) {
			return nil, false, fmt.Errorf("reapi: %s: %s: %w", label, said.Message(), execution.ErrNotKept)
		}
		// A scheduler with no worker for the action's platform refuses
		// the call itself, before any operation, as a precondition that
		// failed and names nothing missing: Buildbarn's in-memory build
		// queue ("No workers exist for instance name prefix … platform
		// …", bb-remote-execution at 582d07f), once the grace it gives
		// workers to connect after it starts has passed (Unavailable
		// until then, which is asked again).
		if said, is := status.FromError(err); is && said.Code() == codes.FailedPrecondition && !gone(said) {
			return nil, false, fmt.Errorf("reapi: %s: %w: %w", label, execution.ErrNoWorkers, err)
		}
		return nil, false, fmt.Errorf("reapi: %s: %w", label, err)
	}
	response := &repb.ExecuteResponse{}
	if err := operation.GetResponse().UnmarshalTo(response); err != nil {
		return nil, false, fmt.Errorf("reapi: %s: the grid's answer: %w", label, err)
	}
	// How it went is in the answer whether it ran or failed, where it
	// was run for this answer and not taken from the grid's cache.
	if !response.GetCachedResult() {
		parts(ctx, response.GetResult().GetExecutionMetadata())
	}
	if said := status.FromProto(response.GetStatus()); said.Code() != codes.OK {
		if gone(said) {
			return nil, false, fmt.Errorf("reapi: %s: %s: %w", label, said.Message(), execution.ErrNotKept)
		}
		// The call was answered: this is what the grid says became of the
		// action where it ran, a worker's own refusal among it.
		return nil, false, fmt.Errorf("reapi: %s: where it ran: %w", label, &ran{said.Err()})
	}
	if fresh && response.GetCachedResult() {
		return nil, false, fmt.Errorf("reapi: %s: the grid answered it from its cache (cached_result), and it is fresh, told to answer from none (skip_cache_lookup): what a release ships is made for it, never taken from what was kept", label)
	}
	return response.GetResult(), response.GetCachedResult(), nil
}

// executionError gives transport cancellation the Executor's context meaning
// while preserving the grid's status and detail. Scheduling need not know gRPC.
func executionError(err error) error {
	var cause error
	switch status.Code(err) {
	case codes.Canceled:
		cause = context.Canceled
	case codes.DeadlineExceeded:
		cause = context.DeadlineExceeded
	default:
		return err
	}
	if errors.Is(err, cause) {
		return err
	}
	return fmt.Errorf("%w: %w", err, cause)
}

// gone is whether a grid that did not run an action says it no longer
// holds something the action was handed. The Remote Execution API has a
// grid say so as a precondition that failed, with what is missing; one
// whose workers read an action's root as the action does, as Buildbarn's
// do, says what its storage said when the read came: not found.
func gone(said *status.Status) bool {
	switch said.Code() {
	case codes.NotFound:
		return true
	case codes.FailedPrecondition:
		for _, detail := range said.Details() {
			failure, is := detail.(*errdetails.PreconditionFailure)
			if !is {
				continue
			}
			for _, violation := range failure.GetViolations() {
				if violation.GetType() == "MISSING" {
					return true
				}
			}
		}
	}
	return false
}

// root builds the action's root: its inputs as they are under the
// action's Root, and what the grid holds already, each at its path. It
// returns the root's digest and everything the grid must hold for it but
// what it holds already.
func (g *Grid) root(ctx context.Context, action execution.Action) (digest.Digest, []*uploadinfo.Entry, error) {
	return g.rootAt(ctx, action, 0)
}

func addWritten(inputs *command.InputSpec, written map[string]execution.Written) {
	for _, at := range keys(written) {
		inputs.VirtualInputs = append(inputs.VirtualInputs, &command.VirtualInput{Path: at, Contents: written[at].Content, IsExecutable: written[at].Executable})
	}
}

func (g *Grid) rootAt(ctx context.Context, action execution.Action, depth int) (digest.Digest, []*uploadinfo.Entry, error) {
	if depth > 8 {
		return digest.Digest{}, nil, fmt.Errorf("reapi: prepared input roots are nested too deeply")
	}
	action, err := g.withSetup(action, depth)
	if err != nil {
		return digest.Digest{}, nil, err
	}
	inputs := &command.InputSpec{Inputs: action.Inputs}
	for _, at := range action.Directories {
		if !filepath.IsLocal(at) || filepath.ToSlash(filepath.Clean(at)) != at {
			return digest.Digest{}, nil, fmt.Errorf("reapi: an input directory is not a plain local path")
		}
		inputs.VirtualInputs = append(inputs.VirtualInputs, &command.VirtualInput{Path: at, IsEmptyDirectory: true})
	}
	addWritten(inputs, action.Written)
	// Where its command runs is there whether or not an input is: a worker
	// makes no directory of the root's for it. Where what is held is
	// there, or above it, that is what is there.
	if action.WorkingDirectory != "" && !beneathPlaced(action, action.WorkingDirectory) {
		inputs.VirtualInputs = append(inputs.VirtualInputs, &command.VirtualInput{Path: action.WorkingDirectory, IsEmptyDirectory: true})
	}
	files := g.files
	if action.Files != nil {
		files = held{action.Files}
	}
	root, blobs, _, err := g.client.ComputeMerkleTree(ctx, action.Root, "", "", inputs, files)
	if err != nil {
		return digest.Digest{}, nil, fmt.Errorf("reapi: %s: its inputs: %w", action.Label, said(err))
	}
	if len(action.Held) == 0 && len(action.Copies) == 0 && len(action.Prepared) == 0 {
		return root, blobs, nil
	}
	// A copy is a tree of its own, built from where its files are and
	// placed as something held is.
	held := make(map[string]execution.Held, len(action.Held)+len(action.Copies)+len(action.Prepared))
	for at, each := range action.Held {
		held[at] = each
	}
	for _, at := range keys(action.Copies) {
		group := action.Copies[at]
		spec := &command.InputSpec{Inputs: group.Files}
		addWritten(spec, group.Written)
		copied, more, _, err := g.client.ComputeMerkleTree(ctx, group.From, "", "", spec, files)
		if err != nil {
			return digest.Digest{}, nil, fmt.Errorf("reapi: %s: what it is handed at %s: %w", action.Label, at, said(err))
		}
		blobs = append(blobs, more...)
		held[at] = execution.Held{Digest: execution.Digest{Hash: copied.Hash, Size: copied.Size}, Directory: true}
	}
	for _, at := range keys(action.Prepared) {
		if !filepath.IsLocal(at) || filepath.ToSlash(filepath.Clean(at)) != at || at == "." {
			return digest.Digest{}, nil, fmt.Errorf("reapi: a prepared input root is not a plain child directory")
		}
		if _, exists := held[at]; exists {
			return digest.Digest{}, nil, fmt.Errorf("reapi: a prepared root replaces another input")
		}
		prepared, more, err := g.rootAt(ctx, action.Prepared[at], depth+1)
		if err != nil {
			return digest.Digest{}, nil, err
		}
		blobs = append(blobs, more...)
		held[at] = execution.Held{Digest: execution.Digest{Hash: prepared.Hash, Size: prepared.Size}, Directory: true}
	}
	return placed(action.Label, root, blobs, held)
}

// placed is the root of an action whose inputs are blobs, with root at
// their top, once what the grid holds is placed among them, and the
// blobs that root is sent with: those of the inputs and each directory
// made to hold something.
//
// Every directory on the way to something held is made once, whatever
// number of things is placed beneath it: each is changed where it is,
// and only once everything is placed is it said by its digest, from the
// deepest up. What is placed, where it is refused and the root it makes
// are what placing each thing on its own, in the order of its path, made
// (placed_internal_test.go), but where that relied on a directory it
// made on the way and then made again: something held beneath a
// directory held whole whose digest is one of those is refused, as it is
// beneath any directory held whole that is no input's; and a name that
// is not UTF-8, which no path an action is told over the wire holds, is
// refused once every other is placed rather than at once.
func placed(label string, root digest.Digest, blobs []*uploadinfo.Entry, held map[string]execution.Held) (digest.Digest, []*uploadinfo.Entry, error) {
	made := &placing{label: label, inputs: inputBlobs(blobs)}
	top := made.input(root)
	if top == nil {
		top = &repb.Directory{}
	}
	if len(held) == 0 {
		entry, err := uploadinfo.EntryFromProto(top)
		if err != nil {
			return digest.Digest{}, nil, err
		}
		return entry.Digest, append(blobs, entry), nil
	}
	changed := changedOf(top)
	for _, at := range keys(held) {
		if err := made.place(changed, at, held[at]); err != nil {
			return digest.Digest{}, nil, err
		}
	}
	var entries []*uploadinfo.Entry
	said, err := changed.said(&entries)
	if err != nil {
		return digest.Digest{}, nil, err
	}
	return said, append(blobs, entries...), nil
}

// placing is an action's root while what the grid holds is placed in it:
// the directories of its inputs, each read when something is placed in
// it.
type placing struct {
	label  string
	inputs map[digest.Digest]*uploadinfo.Entry
}

// input is a copy of the directory of the inputs that has a digest, or
// nil where none has.
func (p *placing) input(at digest.Digest) *repb.Directory {
	blob := p.inputs[at]
	if blob == nil {
		return nil
	}
	directory := &repb.Directory{}
	if proto.Unmarshal(blob.Contents, directory) != nil {
		return nil
	}
	return directory
}

// changed is a directory of the root that something is placed in or
// beneath: what it holds, its names, and the directories beneath it that
// something is placed in too.
type changed struct {
	directory   *repb.Directory
	files       map[string]bool
	directories map[string]int
	below       map[string]*changed
}

func changedOf(directory *repb.Directory) *changed {
	c := &changed{directory: directory, files: make(map[string]bool, len(directory.Files)), directories: make(map[string]int, len(directory.Directories))}
	for _, file := range directory.Files {
		c.files[file.Name] = true
	}
	for i, below := range directory.Directories {
		c.directories[below.Name] = i
	}
	return c
}

// place puts what is held at a path beneath top. The directories on the
// way are those there are, or new ones where there are none.
func (p *placing) place(top *changed, at string, held execution.Held) error {
	segments := strings.Split(path.Clean(at), "/")
	here := top
	for _, name := range segments[:len(segments)-1] {
		if here.files[name] {
			return fmt.Errorf("reapi: %s: what is held at %s sits where an input does", p.label, at)
		}
		next := here.below[name]
		if next == nil {
			directory := &repb.Directory{}
			if i, there := here.directories[name]; there {
				was, err := digest.NewFromProto(here.directory.Directories[i].Digest)
				if err != nil {
					return err
				}
				if directory = p.input(was); directory == nil {
					return fmt.Errorf("reapi: %s: what is held at %s sits inside something else that is held", p.label, at)
				}
			} else {
				here.directories[name] = len(here.directory.Directories)
				here.directory.Directories = append(here.directory.Directories, &repb.DirectoryNode{Name: name})
			}
			next = changedOf(directory)
			if here.below == nil {
				here.below = map[string]*changed{}
			}
			here.below[name] = next
		}
		here = next
	}
	name := segments[len(segments)-1]
	if _, there := here.directories[name]; there || here.files[name] {
		return fmt.Errorf("reapi: %s: what is held at %s sits where an input does", p.label, at)
	}
	dg := &repb.Digest{Hash: held.Digest.Hash, SizeBytes: held.Digest.Size}
	if held.Directory {
		here.directories[name] = len(here.directory.Directories)
		here.directory.Directories = append(here.directory.Directories, &repb.DirectoryNode{Name: name, Digest: dg})
	} else {
		here.files[name] = true
		here.directory.Files = append(here.directory.Files, &repb.FileNode{Name: name, Digest: dg, IsExecutable: held.Executable})
	}
	return nil
}

// said is the digest of a directory something was placed in, once each
// beneath it is said by its own, and adds the blob of each to entries.
func (c *changed) said(entries *[]*uploadinfo.Entry) (digest.Digest, error) {
	for _, name := range keys(c.below) {
		below, err := c.below[name].said(entries)
		if err != nil {
			return digest.Digest{}, err
		}
		c.directory.Directories[c.directories[name]] = &repb.DirectoryNode{Name: name, Digest: below.ToProto()}
	}
	sort.Slice(c.directory.Directories, func(i, j int) bool { return c.directory.Directories[i].Name < c.directory.Directories[j].Name })
	sort.Slice(c.directory.Files, func(i, j int) bool { return c.directory.Files[i].Name < c.directory.Files[j].Name })
	entry, err := uploadinfo.EntryFromProto(c.directory)
	if err != nil {
		return digest.Digest{}, err
	}
	*entries = append(*entries, entry)
	return entry.Digest, nil
}

// Report a missing worker property without printing its value.
func ungiven(action execution.Action, refused error) error {
	if _, says := action.Platform["given"]; !says || !errors.Is(refused, execution.ErrNoWorkers) {
		return refused
	}
	return fmt.Errorf("%s: no worker matches the requested platform property given: %w", action.Label, refused)
}

// withSetup reserves setup paths for the daemon, including in prepared roots.
// Only a top-level ordinary command invokes the portable script. Nested
// service programs consume their setup through their service launcher.
func (g *Grid) withSetup(action execution.Action, depth int) (execution.Action, error) {
	for _, reserved := range []string{confine.ActionFile, setupFile} {
		if err := checkSetupPath(action, reserved); err != nil {
			return execution.Action{}, err
		}
	}
	if action.Told == nil {
		return action, nil
	}
	name, content := confine.ActionFile, action.Told
	if depth == 0 && g.portable(action) {
		setup, err := confine.ReadAction(action.Told)
		if err != nil {
			return execution.Action{}, err
		}
		name = setupFile
		content, err = setupScript(action, setup)
		if err != nil {
			return execution.Action{}, err
		}
	}
	written := make(map[string]execution.Written, len(action.Written)+1)
	maps.Copy(written, action.Written)
	written[name] = execution.Written{Content: content}
	action.Written = written
	return action, nil
}

func checkSetupPath(action execution.Action, reserved string) error {
	mine := errors.New("would replace the daemon's action setup: the action is not sent")
	for _, at := range keys(action.Written) {
		if over(at, reserved) {
			return fmt.Errorf("reapi: %s: a file it writes %w", action.Label, mine)
		}
	}
	for _, at := range action.Directories {
		// An empty directory made above it places nothing over it.
		if path.Clean(filepath.ToSlash(at)) == reserved {
			return fmt.Errorf("reapi: %s: a directory it makes %w", action.Label, mine)
		}
	}
	for _, place := range [][]string{keys(action.Held), keys(action.Copies), keys(action.Prepared)} {
		for _, at := range place {
			if over(at, reserved) {
				return fmt.Errorf("reapi: %s: what it is handed %w", action.Label, mine)
			}
		}
	}
	for _, input := range action.Inputs {
		if !over(input, reserved) {
			continue
		}
		// A directory given whole brings the file only where it holds one.
		if _, err := os.Lstat(filepath.Join(action.Root, filepath.FromSlash(reserved))); path.Clean(filepath.ToSlash(input)) != reserved && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return fmt.Errorf("reapi: %s: an input %w", action.Label, mine)
	}
	return nil
}

// over says whether a path of an action's root, however it is spelt, is
// reserved or a directory above it.
func over(at, reserved string) bool {
	at = path.Clean(filepath.ToSlash(at))
	return at == reserved || at == "." || at == "/" || strings.HasPrefix(reserved, strings.TrimPrefix(at, "./")+"/")
}

// beneathPlaced says whether at is, or is beneath, a path where the root
// places what the grid holds, a copy or a prepared root.
func beneathPlaced(action execution.Action, at string) bool {
	at = path.Clean(at)
	for _, places := range [][]string{keys(action.Held), keys(action.Copies), keys(action.Prepared)} {
		for _, place := range places {
			place = path.Clean(place)
			if at == place || strings.HasPrefix(at, place+"/") {
				return true
			}
		}
	}
	return false
}

// held answers what a file holds from what an action's files held when
// the run began, in place of reading the file as it is now.
type held struct{ files execution.Files }

var _ filemetadata.Cache = held{}

// Get implements filemetadata.Cache. A file the run did not find is an
// error and no file that is not there: one that is not there is left
// out of a root without a word.
func (h held) Get(path string) *filemetadata.Metadata {
	hash, size, executable, err := h.files.File(path)
	if err != nil {
		return &filemetadata.Metadata{Err: &filemetadata.FileError{Err: err}}
	}
	return &filemetadata.Metadata{Digest: digest.Digest{Hash: hash, Size: size}, IsExecutable: executable}
}

// Delete implements filemetadata.Cache: nothing is kept here.
func (held) Delete(string) error { return nil }

// Update implements filemetadata.Cache: nothing is kept here.
func (held) Update(string, *filemetadata.Metadata) error { return nil }

// GetCacheHits implements filemetadata.Cache.
func (held) GetCacheHits() uint64 { return 0 }

// GetCacheMisses implements filemetadata.Cache.
func (held) GetCacheMisses() uint64 { return 0 }

// said returns what was said of a file in place of the error it was
// carried in, which hides it from whoever asks what went wrong.
func said(err error) error {
	var carried *filemetadata.FileError
	if errors.As(err, &carried) && carried.Err != nil {
		return carried.Err
	}
	return err
}

// Materialize implements execution.Materializing: the directory is written
// beside its path and moved into place, so it is there whole or not at
// all.
func (g *Grid) Materialize(ctx context.Context, directory execution.Held, into string) (err error) {
	ctx = access.Watch(ctx)
	defer func() { err = g.said(ctx, err) }()
	if !directory.Directory {
		return g.file(ctx, directory, into)
	}
	// The tree is walked as a listing is, each name and digest held to
	// the contract, with the links a tool's tree has within itself; the
	// files are then fetched together. A grid need not serve whole trees
	// at once.
	root := digest.Digest{Hash: directory.Digest.Hash, Size: directory.Digest.Size}
	files, links, dirs, err := tree(ctx, g.directoryStore(), root)
	if err != nil {
		return executionError(err)
	}
	outputs := make(map[digest.Digest]*client.TreeOutput, len(files))
	for at, file := range files {
		dg := digest.Digest{Hash: file.Digest.Hash, Size: file.Digest.Size}
		if _, there := outputs[dg]; there {
			// One content at two paths is fetched once, and copied.
			outputs[dg].Path = outputs[dg].Path + "\x00" + at
			continue
		}
		outputs[dg] = &client.TreeOutput{Digest: dg, Path: at, IsExecutable: file.Executable}
	}
	beside, err := os.MkdirTemp(filepath.Dir(into), "."+filepath.Base(into)+"-")
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err == nil {
			err = os.MkdirAll(filepath.Join(beside, filepath.FromSlash(dir)), 0o755)
		}
	}
	if err == nil {
		err = g.download(ctx, beside, outputs)
	}
	for at, to := range links {
		if err == nil {
			err = os.MkdirAll(filepath.Dir(filepath.Join(beside, filepath.FromSlash(at))), 0o755)
		}
		if err == nil {
			err = os.Symlink(filepath.FromSlash(to), filepath.Join(beside, filepath.FromSlash(at)))
		}
	}
	// Each link, followed on the disk through whatever other links it
	// leads through, leads within the tree, or the tree is refused: a
	// chain of links can lead where no one link does.
	if err == nil {
		err = linksWithin(beside, links)
	}
	// What was brought beside is its own to delete: a directory made
	// here, for this one tree, which nothing else names.
	if err != nil {
		os.RemoveAll(beside)
		if status.Code(err) == codes.NotFound {
			return fmt.Errorf("%s: %w", directory.Digest.Hash, execution.ErrNotKept)
		}
		return err
	}
	if err := os.Rename(beside, into); err != nil {
		os.RemoveAll(beside)
		// Another brought the same tree there first: it is the same.
		if _, there := os.Stat(into); there == nil {
			return nil
		}
		return err
	}
	return nil
}

// linksWithin holds every link of a materialized tree to leading within
// it on the disk, every link on the way followed.
func linksWithin(root string, links map[string]string) error {
	here, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	for at := range links {
		led, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(at)))
		if err != nil {
			// A link to nothing leads nowhere, and harms nothing.
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("the tree's link at %s: %w", at, err)
		}
		if rel, err := filepath.Rel(here, led); err != nil || rel != "." && !filepath.IsLocal(rel) {
			return fmt.Errorf("the tree holds a link at %s that leads out of it, to %s", at, led)
		}
	}
	return nil
}

// file writes a file the grid holds to a path, beside it first and
// moved into place, so it is there whole or not at all.
func (g *Grid) file(ctx context.Context, held execution.Held, into string) error {
	beside, err := os.MkdirTemp(filepath.Dir(into), "."+filepath.Base(into)+"-")
	if err != nil {
		return err
	}
	// Its own to delete: a directory made here, for this one file.
	defer os.RemoveAll(beside)
	dg := digest.Digest{Hash: held.Digest.Hash, Size: held.Digest.Size}
	if err := g.download(ctx, beside, map[digest.Digest]*client.TreeOutput{dg: {Digest: dg, Path: "file", IsExecutable: held.Executable}}); err != nil {
		if status.Code(err) == codes.NotFound {
			return fmt.Errorf("%s: %w", held.Digest.Hash, execution.ErrNotKept)
		}
		return executionError(err)
	}
	return os.Rename(filepath.Join(beside, "file"), into)
}

// download fetches files into a directory: each digest once, at the
// first of its paths, then copied to the rest.
func (g *Grid) download(ctx context.Context, into string, outputs map[digest.Digest]*client.TreeOutput) error {
	first := make(map[digest.Digest]*client.TreeOutput, len(outputs))
	rest := map[string][]string{}
	for dg, output := range outputs {
		paths := strings.Split(output.Path, "\x00")
		first[dg] = &client.TreeOutput{Digest: dg, Path: paths[0], IsExecutable: output.IsExecutable}
		rest[paths[0]] = paths[1:]
	}
	if err := g.downloadOutputs(ctx, into, first); err != nil {
		return err
	}
	for from, copies := range rest {
		for _, to := range copies {
			content, err := os.ReadFile(filepath.Join(into, filepath.FromSlash(from)))
			if err != nil {
				return err
			}
			info, err := os.Stat(filepath.Join(into, filepath.FromSlash(from)))
			if err != nil {
				return err
			}
			at := filepath.Join(into, filepath.FromSlash(to))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(at, content, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

// printed returns what an action printed: carried in the answer, or read
// by its digest.
func (g *Grid) printed(ctx context.Context, raw []byte, dg *repb.Digest) ([]byte, error) {
	if len(raw) > 0 || dg.GetSizeBytes() == 0 {
		return raw, nil
	}
	read, err := digest.NewFromProto(dg)
	if err != nil {
		return nil, err
	}
	return g.readOutput(ctx, read)
}

// outputs returns what an action left. The grid answers a directory as
// one message holding every directory under it; each is stored on its
// own here, so that the directory can be a tree of a later action. A
// tree the daemon saw stored so is not read and stored again (stored).
func (g *Grid) outputs(ctx context.Context, done *repb.ActionResult, useStoredRoot bool) (map[string]execution.Held, error) {
	outputs := map[string]execution.Held{}
	for _, file := range done.GetOutputFiles() {
		outputs[file.GetPath()] = execution.Held{
			Digest:     execution.Digest{Hash: file.GetDigest().GetHash(), Size: file.GetDigest().GetSizeBytes()},
			Executable: file.GetIsExecutable(),
		}
	}
	for _, directory := range done.GetOutputDirectories() {
		read, err := digest.NewFromProto(directory.GetTreeDigest())
		if err != nil {
			return nil, err
		}
		// Only the executing instance guarantees that the worker stored
		// each directory separately. A foreign hit proves only the tree and files.
		var worker *repb.Digest
		if useStoredRoot {
			worker = directory.GetRootDirectoryDigest()
		}
		root, err := g.importTree(ctx, read, worker, g.store)
		if err != nil {
			return nil, err
		}
		outputs[directory.GetPath()] = execution.Held{Digest: execution.Digest{Hash: root.Hash, Size: root.Size}, Directory: true}
	}
	return outputs, nil
}

// store reads a tree the grid holds and stores each directory in it on
// its own, and returns the digest of its root.
func (g *Grid) store(ctx context.Context, read digest.Digest) (digest.Digest, error) {
	tree := &repb.Tree{}
	if _, err := g.client.ReadProto(ctx, read, tree); err != nil {
		return digest.Digest{}, err
	}
	root, err := uploadinfo.EntryFromProto(tree.GetRoot())
	if err != nil {
		return digest.Digest{}, err
	}
	entries := []*uploadinfo.Entry{root}
	for _, child := range tree.GetChildren() {
		entry, err := uploadinfo.EntryFromProto(child)
		if err != nil {
			return digest.Digest{}, err
		}
		entries = append(entries, entry)
	}
	if _, _, err := g.upload(ctx, entries...); err != nil {
		return digest.Digest{}, err
	}
	return root.Digest, nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
