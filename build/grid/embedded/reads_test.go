package embedded

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-storage/pkg/blobstore/chunk"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
)

type countedReads struct{ chunks, mappings, parameters int }

func (c *countedReads) Read(context.Context, digest.Digest) ([]byte, error) {
	c.chunks++
	return []byte("abc"), nil
}

func (c *countedReads) FetchChunkMapping(context.Context, digest.Digest) (chunk.Mapping, error) {
	c.mappings++
	return chunk.Mapping{}, nil
}

func (c *countedReads) FetchCDCParameters(context.Context, digest.InstanceName) (*re.RepMaxCdcParams, error) {
	c.parameters++
	return &re.RepMaxCdcParams{MinChunkSizeBytes: 256 << 10, HorizonSizeBytes: 64 << 10}, nil
}

func TestRepeatedInputReadsShareStorageCallsWithinOneInstance(t *testing.T) {
	var calls countedReads
	reads := cachedReads(cas.ReadInfo{ChunkBytesReader: &calls, ChunkMappingFetcher: &calls, CDCParametersFetcher: &calls})
	for _, instance := range []string{"one", "one", "two", "two"} {
		id := digest.MustNewDigest(instance, re.DigestFunction_SHA256, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", 3)
		if _, err := reads.ChunkBytesReader.Read(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if _, err := reads.ChunkMappingFetcher.FetchChunkMapping(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if _, err := reads.CDCParametersFetcher.FetchCDCParameters(t.Context(), id.GetInstanceName()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != (countedReads{2, 2, 2}) {
		t.Fatalf("storage calls %+v, want one of each per instance", calls)
	}
}

func TestSmallInputsAndToolChunksHaveSeparateEvictionLimits(t *testing.T) {
	const small, large = 8192, 8193
	for _, tc := range []struct{ size, other, slots int }{
		{small, large, 4096},
		{large, small, 192},
	} {
		var calls countedReads
		chunks := cachedReads(cas.ReadInfo{ChunkBytesReader: &calls}).ChunkBytesReader
		read := func(n, size int) {
			t.Helper()
			id := digest.MustNewDigest("", re.DigestFunction_SHA256, fmt.Sprintf("%064x", n), int64(size))
			if _, err := chunks.Read(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}
		read(0, tc.other)
		for i := 1; i <= tc.slots+1; i++ {
			read(i, tc.size)
		}
		before := calls.chunks
		read(0, tc.other)
		read(2, tc.size)
		if calls.chunks != before {
			t.Fatalf("scan of %d-byte chunks evicted a retained input", tc.size)
		}
		read(1, tc.size)
		if calls.chunks != before+1 {
			t.Fatalf("oldest %d-byte input should have been evicted", tc.size)
		}
	}
}

func warmChunk(tb testing.TB) func() {
	tb.Helper()
	var calls countedReads
	chunks := chunkReader(&calls, readCache[digest.Digest, []byte](1))
	id := digest.MustNewFunction("", re.DigestFunction_SHA256).NewGenerator(3)
	_, _ = id.Write([]byte("abc"))
	key := id.Sum()
	ctx := tb.Context()
	read := func() {
		data, err := chunks.Read(ctx, key)
		if err != nil || string(data) != "abc" {
			tb.Errorf("chunk %q, error %v", data, err)
		}
	}
	read()
	return read
}

func TestCachedChunkReadDoesNotAllocate(t *testing.T) {
	if n := testing.AllocsPerRun(100, warmChunk(t)); n != 0 {
		t.Fatalf("cached chunk allocated %v times per read", n)
	}
}

func TestConcurrentCachedChunkReads(t *testing.T) {
	read := warmChunk(t)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 100 {
				read()
			}
		})
	}
	group.Wait()
}

func BenchmarkCachedChunkRead(b *testing.B) {
	read := warmChunk(b)
	b.ReportAllocs()
	for b.Loop() {
		read()
	}
}

type blockingChunks struct {
	calls   int
	release chan error
}

func (b *blockingChunks) Read(ctx context.Context, id digest.Digest) ([]byte, error) {
	if id.GetInstanceName().String() == "two" {
		return []byte("abc"), nil
	}
	b.calls++
	select {
	case err := <-b.release:
		if err != nil {
			return nil, err
		}
		return []byte("abc"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestConcurrentChunkReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := &blockingChunks{release: make(chan error)}
		chunks := cachedReads(cas.ReadInfo{ChunkBytesReader: base}).ChunkBytesReader
		ask := func(ctx context.Context, instance string) <-chan error {
			done := make(chan error, 1)
			go func() {
				id := digest.MustNewDigest(instance, re.DigestFunction_SHA256, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", 3)
				data, err := chunks.Read(ctx, id)
				if err == nil && string(data) != "abc" {
					t.Errorf("read %q", data)
				}
				done <- err
			}()
			synctest.Wait()
			return done
		}
		owner, cancelOwner := context.WithCancel(t.Context())
		first := ask(owner, "one")
		second := ask(t.Context(), "one")
		waiting, cancelWait := context.WithCancel(t.Context())
		third := ask(waiting, "one")
		if base.calls != 1 {
			close(base.release)
			cancelWait()
			cancelOwner()
			t.Fatalf("concurrent reads reached storage %d times", base.calls)
		}
		cancelWait()
		if err := <-third; err != context.Canceled {
			t.Fatal(err)
		}
		if err := <-ask(t.Context(), "two"); err != nil {
			t.Fatal(err)
		}
		cancelOwner()
		if err := <-first; err != context.Canceled {
			t.Fatal(err)
		}
		failure := errors.New("read failed")
		base.release <- failure
		if err := <-second; err != failure {
			t.Fatalf("live waiter got %v", err)
		}
		close(base.release)
		for range 2 {
			if err := <-ask(t.Context(), "one"); err != nil {
				t.Fatal(err)
			}
		}
		if base.calls != 3 {
			t.Fatalf("storage calls %d, want canceled, failed and successful", base.calls)
		}
	})
}

type countedCache struct {
	lossymap.Map[digest.Digest, []byte, time.Time]
	puts int
}

func (c *countedCache) Put(id digest.Digest, data []byte, now time.Time) error {
	c.puts++
	return c.Map.Put(id, data, now)
}

func TestConcurrentChunkReadsPublishOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := &blockingChunks{release: make(chan error)}
		cache := &countedCache{Map: readCache[digest.Digest, []byte](1)}
		chunks := chunkReader(base, cache)
		id := digest.MustNewDigest("one", re.DigestFunction_SHA256, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", 3)
		for range 8 {
			go func() {
				got, err := chunks.Read(t.Context(), id)
				if err != nil || string(got) != "abc" {
					t.Errorf("read %q: %v", got, err)
				}
			}()
			synctest.Wait()
		}
		close(base.release)
		synctest.Wait()
		if base.calls != 1 || cache.puts != 1 {
			t.Fatalf("storage reads %d, cache writes %d", base.calls, cache.puts)
		}
	})
}
