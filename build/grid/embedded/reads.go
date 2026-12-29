package embedded

import (
	"context"
	"errors"
	"sync"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-storage/pkg/blobstore/chunk"
	"github.com/buildbarn/bb-storage/pkg/capabilities"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/cas/reader"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/eviction"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Cache immutable reads beneath the recorder. The full digest includes the
// instance. Uploads and presence checks still use the storage clients.
func cachedReads(base cas.ReadInfo) cas.ReadInfo {
	return cas.ReadInfo{
		ChunkBytesReader: chunkReaders{
			small: chunkReader(base.ChunkBytesReader, readCache[digest.Digest, []byte](4096)),
			large: chunkReader(base.ChunkBytesReader, readCache[digest.Digest, []byte](192)),
		},
		ChunkMappingFetcher:  chunk.NewCachingMappingFetcher(base.ChunkMappingFetcher, clock.SystemClock, readCache[digest.Digest, chunk.Mapping](32768)),
		CDCParametersFetcher: capabilities.NewCachingCDCParametersFetcher(base.CDCParametersFetcher, clock.SystemClock, readCache[digest.InstanceName, *re.RepMaxCdcParams](16)),
	}
}

func readCache[K comparable, V any](entries int) lossymap.Map[K, V, time.Time] {
	return lossymap.NewSimpleMap[K, V](eviction.NewLRUSet[K](), entries, time.Minute)
}

// Keep scans of small source files from evicting the toolchain. With
// embedded storage's 512 KiB maximum chunk, trading 64 slots for 4096
// slots of at most 8 KiB keeps the same 128 MiB payload ceiling.
type chunkReaders struct {
	small, large reader.Reader[[]byte]
}

func (r chunkReaders) Read(ctx context.Context, id digest.Digest) ([]byte, error) {
	if id.GetSizeBytes() <= 8<<10 {
		return r.small.Read(ctx, id)
	}
	return r.large.Read(ctx, id)
}

func chunkReader(source reader.Reader[[]byte], cache lossymap.Map[digest.Digest, []byte, time.Time]) reader.Reader[[]byte] {
	locked := &chunkCache{entries: cache}
	return &sharedChunks{source: reader.NewCachingReader(source, clock.SystemClock, locked), cache: locked}
}

// Keep cache publication inside the shared read so a late arrival sees
// either the active read or its cached result. The caller that starts the
// storage read owns its context. Other callers may leave independently
// or retry if the owner canceled the read. Storage errors are shared.
type sharedChunks struct {
	source  reader.Reader[[]byte]
	pending singleflight.Group
	cache   *chunkCache
}

var errReadCanceled = errors.New("chunk read owner canceled")

// A hit touches the LRU. The direct lookup and Buildbarn's caching
// reader must take the same lock, including when publishing a miss.
type chunkCache struct {
	mu      sync.Mutex
	entries lossymap.Map[digest.Digest, []byte, time.Time]
}

func (c *chunkCache) Get(id digest.Digest, now time.Time) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.entries.Get(id, now)
}

func (c *chunkCache) Put(id digest.Digest, data []byte, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.entries.Put(id, data, now)
}

func (s *sharedChunks) Read(ctx context.Context, id digest.Digest) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if data, err := s.cache.Get(id, clock.SystemClock.Now()); err == nil || status.Code(err) != codes.NotFound {
			return data, err
		}
		result := s.pending.DoChan(id.GetKey(digest.KeyWithInstance), func() (any, error) {
			// Buildbarn rechecks the cache in case a read just finished.
			data, err := s.source.Read(ctx, id)
			if err != nil && ctx.Err() != nil {
				return nil, errReadCanceled
			}
			return data, err
		})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-result:
			if r.Err == errReadCanceled {
				continue
			}
			if r.Err != nil {
				return nil, r.Err
			}
			return r.Val.([]byte), nil
		}
	}
}
