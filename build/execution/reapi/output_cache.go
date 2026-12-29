package reapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"golang.org/x/sync/errgroup"
	bs "google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CacheOutputs attaches private storage before a remote grid starts work.
// Only requested outputs are copied. Action lookups, execution and input
// presence checks always use the remote connection.
func (g *Grid) CacheOutputs(open func(context.Context) (*grpc.ClientConn, error)) {
	if g.local == nil && open != nil {
		g.disk = &outputCache{open: open}
	}
}

type outputCache struct {
	uploads  uploads
	disabled atomic.Bool
	mu       sync.Mutex
	open     func(context.Context) (*grpc.ClientConn, error)
	client   *client.Client
}

type copies struct {
	*outputCache
	remote *client.Client
	scope  string
}

func (g *Grid) copies(ctx context.Context) *copies {
	d := g.disk
	if d == nil || d.disabled.Load() || ctx.Err() != nil {
		return nil
	}
	identity, err := g.access.CacheScope()
	if err != nil {
		return nil
	}
	// A read arriving during startup can go straight to the grid.
	if !d.mu.TryLock() {
		return nil
	}
	defer d.mu.Unlock()
	if d.client == nil && d.open != nil {
		opening, stop := cacheContext(ctx)
		defer stop()
		conn, err := d.open(opening)
		if err == nil {
			d.client, err = client.NewClientFromConnection(opening, "", conn, conn, client.StartupCapabilities(false))
			if err != nil {
				conn.Close()
			}
		}
		if err != nil && ctx.Err() == nil {
			d.disabled.Store(true)
			if g.log != nil {
				g.mu.Lock()
				fmt.Fprintf(g.log, "local output cache unavailable: %v\n", err)
				g.mu.Unlock()
			}
		}
	}
	if d.client == nil {
		return nil
	}
	return &copies{d, g.client, fmt.Sprintf("frontseat/remote-output/%q/%q/%x/", g.address, g.client.InstanceName, identity)}
}

// Disk is optional. Bound each attempt and reserve most of a short
// deadline for the provider. Stop using a stalled cache for this daemon.
func cacheContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := 2 * time.Second
	if until, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(until)/4)
	}
	return context.WithTimeout(ctx, budget)
}

func (c *copies) attempt(ctx context.Context, run func(context.Context) error) bool {
	if c.disabled.Load() || ctx.Err() != nil {
		return false
	}
	local, stop := cacheContext(ctx)
	defer stop()
	err := run(local)
	if ctx.Err() == nil && (local.Err() != nil || status.Code(err) == codes.Unavailable) {
		c.disabled.Store(true)
	}
	return err == nil && local.Err() == nil
}

// The local CAS shares bytes by digest with embedded builds. A local
// action-cache entry records that this provider actually supplied them.
// It cannot answer a build action and expires with the referenced blob.
func (c *copies) key(d digest.Digest) *re.Digest {
	return digest.NewFromBlob([]byte(c.scope + d.String())).ToProto()
}

func (c *copies) keep(ctx context.Context, entry *uploadinfo.Entry) {
	c.attempt(ctx, func(local context.Context) error {
		if _, _, err := c.uploads.send(local, c.scope, c.client.UploadIfMissing, entry); err != nil {
			return err
		}
		d := entry.Digest
		_, err := c.client.UpdateActionResult(local, &re.UpdateActionResultRequest{
			ActionDigest: c.key(d),
			ActionResult: &re.ActionResult{OutputFiles: []*re.OutputFile{{Path: "output", Digest: d.ToProto()}}},
		})
		return err
	})
}

// Presence alone does not grant read access. Read the final byte from the
// provider with current credentials. A provider without ranged reads
// must supply the full file instead. A refusal is final.
func (c *copies) readable(ctx context.Context, d digest.Digest) ([]byte, error) {
	if d.Size <= 1 {
		return nil, nil
	}
	var record *re.ActionResult
	ok := c.attempt(ctx, func(local context.Context) error {
		var err error
		record, err = c.client.CheckActionCache(local, c.key(d))
		return err
	})
	if !ok || len(record.GetOutputFiles()) != 1 {
		return nil, nil
	}
	if held, ok := digestOf(record.OutputFiles[0].GetDigest()); !ok || held != d {
		return nil, nil
	}
	name, err := c.remote.ResourceName("blobs", d.Hash, strconv.FormatInt(d.Size, 10))
	if err != nil {
		return nil, err
	}
	var tail []byte
	err = c.remote.CallWithTimeout(ctx, "Read", func(ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := c.remote.Read(ctx, &bs.ReadRequest{ResourceName: name, ReadOffset: d.Size - 1})
		if err != nil {
			return err
		}
		for {
			part, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				if len(tail) != 1 {
					return status.Error(codes.DataLoss, "grid returned no final byte for a cached output")
				}
				return nil
			}
			if err != nil {
				return err
			}
			if len(tail)+len(part.Data) > 1 {
				return status.Error(codes.DataLoss, "grid returned bytes beyond the end of an output")
			}
			tail = append(tail, part.Data...)
		}
	})
	switch status.Code(err) {
	case codes.Unimplemented, codes.OutOfRange, codes.InvalidArgument:
		return nil, nil
	}
	return tail, err
}

func (g *Grid) readOutput(ctx context.Context, d digest.Digest) ([]byte, error) {
	cache := g.copies(ctx)
	if cache != nil {
		tail, err := cache.readable(ctx, d)
		if err != nil {
			return nil, err
		}
		if tail != nil {
			var data []byte
			if cache.attempt(ctx, func(local context.Context) error {
				var err error
				data, _, err = cache.client.ReadBlob(local, d)
				return err
			}) && digest.NewFromBlob(data) == d {
				if data[len(data)-1] != tail[0] {
					return nil, status.Error(codes.DataLoss, "grid returned a different final byte")
				}
				return data, ctx.Err()
			}
		}
	}
	data, _, err := g.client.ReadBlob(ctx, d)
	if err == nil && cache != nil && d.Size > 1 {
		entry := uploadinfo.EntryFromBlob(data)
		if entry.Digest != d {
			return nil, status.Error(codes.DataLoss, "grid returned different output bytes")
		}
		cache.keep(ctx, entry)
		err = ctx.Err()
	}
	return data, err
}

func (g *Grid) downloadOutputs(ctx context.Context, into string, files map[digest.Digest]*client.TreeOutput) error {
	if len(files) == 0 {
		return nil
	}
	cache := g.copies(ctx)
	if cache == nil {
		_, err := g.client.DownloadFiles(ctx, into, files)
		return err
	}
	// Keep SDK batching for misses and cap concurrent local reads. The
	// caller owns this temporary directory until every file is verified.
	misses := make(map[digest.Digest]*client.TreeOutput)
	var mu sync.Mutex
	tasks, checking := errgroup.WithContext(ctx)
	tasks.SetLimit(runtime.GOMAXPROCS(0))
	for d, file := range files {
		tasks.Go(func() error {
			tail, err := cache.readable(checking, d)
			if err != nil {
				return err
			}
			if tail != nil {
				path := filepath.Join(into, file.Path)
				if cache.attempt(checking, func(local context.Context) error {
					_, err := cache.client.DownloadFiles(local, into, map[digest.Digest]*client.TreeOutput{d: file})
					return err
				}) {
					if got, err := digest.NewFromFile(path); err == nil && got == d {
						f, err := os.Open(path)
						if err != nil {
							return err
						}
						defer f.Close()
						var last [1]byte
						if _, err := f.ReadAt(last[:], d.Size-1); err != nil {
							return err
						}
						if last[0] != tail[0] {
							return status.Error(codes.DataLoss, "grid returned a different final byte")
						}
						return checking.Err()
					}
				}
				// Discard a partial or corrupt copy before the SDK retries remotely.
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			mu.Lock()
			misses[d] = file
			mu.Unlock()
			return nil
		})
	}
	if err := tasks.Wait(); err != nil {
		return err
	}
	if len(misses) == 0 {
		return ctx.Err()
	}
	if _, err := g.client.DownloadFiles(ctx, into, misses); err != nil {
		return err
	}
	var storing errgroup.Group
	storing.SetLimit(runtime.GOMAXPROCS(0))
	for d, file := range misses {
		storing.Go(func() error {
			path := filepath.Join(into, file.Path)
			got, err := digest.NewFromFile(path)
			if err != nil {
				return err
			}
			if got != d {
				return status.Errorf(codes.DataLoss, "grid returned different bytes for %s", file.Path)
			}
			if d.Size > 1 {
				cache.keep(ctx, uploadinfo.EntryFromFile(d, path))
			}
			return ctx.Err()
		})
	}
	return storing.Wait()
}
