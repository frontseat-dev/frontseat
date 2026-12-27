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
	rw "github.com/buildbarn/bb-remote-execution/pkg/proto/remoteworker"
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
	"github.com/frontseat-dev/frontseat/common/confine"
)

// Runner executes trusted commands as the daemon user. Only content
// and action results cross the storage socket.
type Runner struct {
	chunks      blobstore.BlobAccess[*chunk.Chunk]
	mappings    blobstore.BlobAccess[chunk.Mapping]
	reads       cas.ReadInfo
	fetches     *semaphore.Weighted
	inputs      *inputs
	directories rcas.DirectoryFetcher
}

func NewRunner(storage *grpc.ClientConn) *Runner {
	cs := grpcclients.NewCSBlobAccess(storage, false)
	cms := grpcclients.NewCMSBlobAccess(storage)
	d := &Runner{chunks: cs, mappings: cms, reads: cas.ReadInfo{
		ChunkBytesReader:     cas.NewChunkBytesReader(cs),
		ChunkMappingFetcher:  blobstore.NewBlobAccessMappingFetcher(cms),
		CDCParametersFetcher: capabilities.NewBaseCDCParametersFetcher(cs),
	}, fetches: semaphore.NewWeighted(4)}
	d.inputs = newInputs(rcas.NewCASFileFetcher(d.reads), runtime.GOMAXPROCS(0))
	dirs := rcas.NewCASDirectoryFetcher(cas.NewMessageReader[re.Directory](d.reads, protocol.MessageLimit), cas.NewStorageBackedStreamReader(d.reads), protocol.MessageLimit, 0)
	d.directories = rcas.NewCachingDirectoryFetcher(dirs, digest.KeyWithInstance, 1000, 1<<20, eviction.NewLRUSet[rcas.CachingDirectoryFetcherKey]())
	return d
}

// Run gives each action a fresh working tree, including on a forced rerun.
func (d *Runner) Run(ctx context.Context, key *re.Digest, act *re.Action, setup confine.Action) (*re.ActionResult, error) {
	files, release, e := d.inputs.acquire(ctx)
	if e != nil {
		return nil, e
	}
	defer release()
	root, e := os.MkdirTemp("", "frontseat-action-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(root)
	dir, e := action.Open(root)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	local := dir.Runner(setup)

	upload, flush := rcas.NewBatchingBlobUploader(d.chunks, d.mappings, d.reads.CDCParametersFetcher, digest.KeyWithInstance, 64, semaphore.NewWeighted(4), cas.NewReaderPutter(d.chunks, d.mappings))
	bd := builder.NewNaiveBuildDirectory(dir, d.directories, files, d.fetches, upload)
	ex := builder.NewLocalBuildExecutor(cas.NewMessageReader[re.Command](d.reads, protocol.MessageLimit), upload, builder.NewRootBuildDirectoryCreator(bd), local, clock.SystemClock, time.Second, nil, nil, false)
	updates := make(chan *rw.CurrentState_Executing)
	// Buildbarn publishes state transitions synchronously. Frontseat
	// already tracks each action through its own progress events.
	go func() {
		for range updates {
		}
	}()
	defer close(updates)
	resp := builder.NewStorageFlushingBuildExecutor(ex, flush).Execute(ctx, nil, nil, digest.MustNewFunction("", re.DigestFunction_SHA256), &rw.DesiredState_Executing{Action: act, ActionDigest: key}, updates)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := status.ErrorProto(resp.Status); err != nil {
		return nil, err
	}
	return resp.Result, nil
}
