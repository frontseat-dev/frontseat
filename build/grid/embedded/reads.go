package embedded

import (
	"context"
	"errors"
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
)

// Cache immutable reads beneath the recorder. The full digest includes the
// instance. Uploads and presence checks still use the storage clients.
func cachedReads(base cas.ReadInfo) cas.ReadInfo {
	return cas.ReadInfo{
		ChunkBytesReader:     chunkReader(base.ChunkBytesReader, readCache[digest.Digest, []byte](256)),
		ChunkMappingFetcher:  chunk.NewCachingMappingFetcher(base.ChunkMappingFetcher, clock.SystemClock, readCache[digest.Digest, chunk.Mapping](32768)),
		CDCParametersFetcher: capabilities.NewCachingCDCParametersFetcher(base.CDCParametersFetcher, clock.SystemClock, readCache[digest.InstanceName, *re.RepMaxCdcParams](16)),
	}
}

func readCache[K comparable, V any](entries int) lossymap.Map[K, V, time.Time] {
	return lossymap.NewSimpleMap[K, V](eviction.NewLRUSet[K](), entries, time.Minute)
}

func chunkReader(source reader.Reader[[]byte], cache lossymap.Map[digest.Digest, []byte, time.Time]) reader.Reader[[]byte] {
	return &sharedChunks{source: reader.NewCachingReader(source, clock.SystemClock, cache)}
}

// Keep cache publication inside the shared read so a late arrival sees
// either the active read or its cached result. The caller that starts the
// storage read owns its context. Other callers may leave independently
// or retry if the owner canceled the read. Storage errors are shared.
type sharedChunks struct {
	source  reader.Reader[[]byte]
	pending singleflight.Group
}

var errReadCanceled = errors.New("chunk read owner canceled")

func (s *sharedChunks) Read(ctx context.Context, id digest.Digest) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result := s.pending.DoChan(id.GetKey(digest.KeyWithInstance), func() (any, error) {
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
