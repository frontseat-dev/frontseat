// Package storage connects the local storage provider to the standard remote
// execution and ByteStream services used by Frontseat.
package storage

import (
	"context"
	"path/filepath"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-storage/pkg/auth"
	"github.com/buildbarn/bb-storage/pkg/blobstore/configuration"
	"github.com/buildbarn/bb-storage/pkg/blobstore/grpcservers"
	"github.com/buildbarn/bb-storage/pkg/capabilities"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/program"
	store "github.com/buildbarn/bb-storage/pkg/proto/configuration/blobstore"
	"github.com/buildbarn/bb-storage/pkg/proto/configuration/blockdevice"
	"github.com/buildbarn/bb-storage/pkg/proto/configuration/lossymap"
	"github.com/buildbarn/bb-storage/pkg/zstd"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/frontseat-dev/frontseat/build/grid/internal/protocol"
)

// Size specifies the bytes reserved for content, results and their
// indexes. A persistent directory must always use the same layout.
type Size struct {
	Content, Actions          int64
	ContentIndex, ActionIndex int64
}

// DefaultSize keeps the sparse data files and indexes within 10 GiB.
func DefaultSize() Size {
	return Size{Content: 9 << 30, Actions: 256 << 20, ContentIndex: 256 << 20, ActionIndex: 16 << 20}
}

func storageBackend(dir string, size, index int64) *store.BlobAccessConfiguration {
	file := func(name string, n int64) *blockdevice.Configuration {
		return &blockdevice.Configuration{Source: &blockdevice.Configuration_File{File: &blockdevice.FileConfiguration{Path: filepath.Join(dir, name), SizeBytes: n}}}
	}
	disk := &store.LocalBlobAccessConfiguration{
		KeyLocationMap: &lossymap.HashMapConfiguration{Backend: &lossymap.HashMapConfiguration_OnBlockDevice{OnBlockDevice: file("index", index)}, MaximumGetAttempts: 16, MaximumPutAttempts: 64},
		OldBlocks:      1, CurrentBlocks: 6, NewBlocks: 1,
		BlocksBackend: &store.LocalBlobAccessConfiguration_BlocksOnBlockDevice_{BlocksOnBlockDevice: &store.LocalBlobAccessConfiguration_BlocksOnBlockDevice{Source: file("blocks", size), SpareBlocks: 4}},
		Persistent:    &store.LocalBlobAccessConfiguration_Persistent{StateDirectoryPath: dir, MinimumEpochInterval: durationpb.New(time.Second)},
	}
	return &store.BlobAccessConfiguration{Backend: &store.BlobAccessConfiguration_Local{Local: disk}}
}

// Serve registers the local cache on server for the lifetime of serve.
// The caller owns the directories and process lock, and must stop the server
// and join handlers before returning. Storage flushes before Serve returns.
func (size Size) Serve(ctx context.Context, content, actions, mappings string, server *grpc.Server, serve func(context.Context) error) error {
	protocol.RegisterBudget(server)
	chunks := storageBackend(content, size.Content-size.Content/16, size.ContentIndex-size.ContentIndex/16)
	chunks.GetLocal().ChunkingParameters = &re.RepMaxCdcParams{MinChunkSizeBytes: 256 << 10, HorizonSizeBytes: 64 << 10}
	config := &store.BlobstoreConfiguration{
		ContentAddressableStorage: &store.ContentAddressableStorageConfiguration{
			ChunkStorage:        chunks,
			ChunkMappingStorage: storageBackend(mappings, size.Content/16, size.ContentIndex/16),
		},
		ActionCache: &store.BlobAccessConfiguration{Backend: &store.BlobAccessConfiguration_CompletenessChecking{
			CompletenessChecking: &store.CompletenessCheckingBlobAccessConfiguration{Backend: storageBackend(actions, size.Actions, size.ActionIndex), MaximumTotalTreeSizeBytes: 64 << 20},
		}},
	}
	// The caller handles shutdown. Keep the sync workers alive until serve returns.
	return program.RunLocal(context.WithoutCancel(ctx), func(run context.Context, _, deps program.Group) error {
		pool := zstd.NewPoolFromConfiguration(nil)
		info, ac, err := configuration.NewCASAndACFromConfiguration(deps, config, nil, protocol.MessageLimit)
		if err != nil {
			return err
		}
		cs, cms := info.ChunkStorage, info.ChunkMappingStorage
		put := cas.NewReaderPutter(cs, cms)
		allow := auth.NewStaticAuthorizer(func(name digest.InstanceName) bool { return name.String() == "" })
		re.RegisterCapabilitiesServer(server, capabilities.NewServer(cs))
		re.RegisterContentAddressableStorageServer(server, grpcservers.NewContentAddressableStorageServer(cs, cms, info.CDCParametersFetcher, put, allow, allow, protocol.MessageLimit, 65536))
		re.RegisterActionCacheServer(server, grpcservers.NewActionCacheServer(ac))
		bytestream.RegisterByteStreamServer(server, grpcservers.NewByteStreamServer(cs, cms, info.CDCParametersFetcher, pool, put))
		return serve(run)
	})
}
