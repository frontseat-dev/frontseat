// Package embedded runs REAPI actions on a trusted local host.
package embedded

import (
	"context"
	"os"
	"runtime"

	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-remote-execution/pkg/builder"
	rcas "github.com/buildbarn/bb-remote-execution/pkg/cas"
	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/pool"
	rw "github.com/buildbarn/bb-remote-execution/pkg/proto/remoteworker"
	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/buildbarn/bb-storage/pkg/blobstore"
	"github.com/buildbarn/bb-storage/pkg/blobstore/chunk"
	"github.com/buildbarn/bb-storage/pkg/blobstore/grpcclients"
	"github.com/buildbarn/bb-storage/pkg/capabilities"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/eviction"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
	"github.com/frontseat-dev/frontseat/build/grid/internal/protocol"
)

// Runner executes trusted commands as the daemon user. The shared storage process also budgets local work.
type Runner struct {
	storage     *grpc.ClientConn
	capacity    protocol.Resources
	mounts      runnerMounts
	recording   bool
	chunks      blobstore.BlobAccess[*chunk.Chunk]
	mappings    blobstore.BlobAccess[chunk.Mapping]
	reads       cas.ReadInfo
	fetches     *semaphore.Weighted
	inputs      *inputs
	directories rcas.DirectoryFetcher
}

func NewRunner(storage *grpc.ClientConn, cpu, memory int64) *Runner {
	if cpu == 0 {
		cpu = max(1, int64(runtime.GOMAXPROCS(0))-1)
		memory = physicalMemory()
		memory -= memory / 4
	}
	cs := grpcclients.NewCSBlobAccess(storage, false)
	cms := grpcclients.NewCMSBlobAccess(storage)
	d := &Runner{storage: storage, capacity: protocol.Resources{CPU: cpu, Memory: memory}, recording: recordingAvailable(), chunks: cs, mappings: cms, reads: cachedReads(cas.ReadInfo{
		ChunkBytesReader:     cas.NewChunkBytesReader(cs),
		ChunkMappingFetcher:  blobstore.NewBlobAccessMappingFetcher(cms),
		CDCParametersFetcher: capabilities.NewBaseCDCParametersFetcher(cs),
	}), fetches: semaphore.NewWeighted(4)}
	d.inputs = &inputs{base: rcas.NewCASFileFetcher(d.reads)}
	dirs := rcas.NewCASDirectoryFetcher(cas.NewMessageReader[re.Directory](d.reads, protocol.MessageLimit), cas.NewStorageBackedStreamReader(d.reads), protocol.MessageLimit, 0)
	d.directories = rcas.NewCachingDirectoryFetcher(dirs, digest.KeyWithInstance, 1000, 1<<20, eviction.NewLRUSet[rcas.CachingDirectoryFetcherKey]())
	return d
}

// RecordsLocally reports the mount capability selected at daemon startup.
func (d *Runner) RecordsLocally() bool { return d.recording }

type executeAction func(builder.BuildDirectory, pb.RunnerClient, pool.FilePool, ...builder.LocalBuildExecutorOption) (*re.ActionResult, error)

// Run gives each action a fresh working tree, including on a forced rerun.
func (d *Runner) Run(ctx context.Context, key *re.Digest, act *re.Action, observed, services bool, cpu, memory int64) (*re.ActionResult, error) {
	ctx, free, err := d.capacity.Reserve(ctx, d.storage, protocol.Resources{CPU: cpu, Memory: memory})
	if err != nil {
		return nil, err
	}
	defer free()
	files, release, e := d.inputs.acquire(observed)
	if e != nil {
		return nil, e
	}
	defer release()
	upload, flush := rcas.NewBatchingBlobUploader(d.chunks, d.mappings, d.reads.CDCParametersFetcher, digest.KeyWithInstance, 64, semaphore.NewWeighted(4), cas.NewReaderPutter(d.chunks, d.mappings))
	execute := func(bd builder.BuildDirectory, local pb.RunnerClient, writable pool.FilePool, opts ...builder.LocalBuildExecutorOption) (*re.ActionResult, error) {
		ex := builder.NewLocalBuildExecutor(cas.NewMessageReader[re.Command](d.reads, protocol.MessageLimit), upload, builder.NewRootBuildDirectoryCreator(bd), local, clock.SystemClock, time.Second, nil, nil, false, opts...)
		updates := make(chan *rw.CurrentState_Executing)
		// Buildbarn publishes state transitions synchronously. Frontseat
		// already tracks each action through its own progress events.
		go func() {
			for range updates {
			}
		}()
		defer close(updates)
		resp := builder.NewStorageFlushingBuildExecutor(ex, flush).Execute(ctx, writable, nil, digest.MustNewFunction("", re.DigestFunction_SHA256), &rw.DesiredState_Executing{Action: act, ActionDigest: key}, updates)

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := status.ErrorProto(resp.Status); err != nil {
			return nil, err
		}
		return resp.Result, nil
	}
	if observed {
		return d.record(ctx, upload, execute)
	}
	root, e := scratchDirectory("", "frontseat-action-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(root)
	dir, e := action.Open(root)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	local := dir.Runner()
	if services {
		local = &serviceRunner{RunnerClient: local, root: root}
	}
	bd := builder.NewNaiveBuildDirectory(dir, d.directories, files, d.fetches, upload)
	return execute(bd, local, nil)
}
