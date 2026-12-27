package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/stats"

	"github.com/frontseat-dev/frontseat/build/grid/storage"
)

const storageSocket = "storage.sock"

// ServeStorage runs only in a dedicated child. The caller must give it
// a private directory reserved for this storage layout.
func ServeStorage(ctx context.Context, state string, idle time.Duration) error {
	if idle == 0 {
		idle = idleFor
	}
	return serveStorage(ctx, state, idle, storage.DefaultSize())
}

func privateStorage(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("storage needs an absolute directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("storage directory %s must be private to its owner", dir)
	}
	return nil
}

// The storage provider resizes its data files on open.
// A private directory can still contain a link left by its owner.
func storageFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Nlink != 1 || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("unsafe storage file %s", path)
	}
	return nil
}

func serveStorage(ctx context.Context, state string, idle time.Duration, size storage.Size) error {
	if idle <= 0 {
		return errors.New("storage idle time must be positive")
	}
	if err := privateStorage(state); err != nil {
		return err
	}
	if err := storageFile(filepath.Join(state, lockFile)); err != nil {
		return err
	}
	owner, err := Take(state)
	if err != nil {
		return err
	}
	defer owner.Release()
	content, actions := filepath.Join(state, "chunks"), filepath.Join(state, "actions")
	mappings := filepath.Join(state, "mappings")
	for _, dir := range []string{content, actions, mappings} {
		if err := privateStorage(dir); err != nil {
			return err
		}
		// Only regular files may back each store. The grid package chooses their names.
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := storageFile(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	// The storage provider creates the data, index and state files with mode 0666
	// subject to the process mask. This dedicated child owns no other work.
	previous := syscall.Umask(0077)
	defer syscall.Umask(previous)
	serving, stop := context.WithCancel(ctx)
	defer stop()
	clients := &storageClients{idle: idle, stop: stop}
	server := grpc.NewServer(grpc.StatsHandler(clients), grpc.WaitForHandlers(true))
	return size.Serve(ctx, content, actions, mappings, server, func(run context.Context) error {
		path := filepath.Join(state, storageSocket)
		if info, err := os.Lstat(path); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				return fmt.Errorf("%s is not a storage socket", path)
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		listener, err := net.Listen("unix", path)
		if err != nil {
			return err
		}
		clients.timer = time.AfterFunc(idle, clients.expire)
		defer clients.timer.Stop()
		done := make(chan error, 1)
		go func() { done <- server.Serve(listener) }()
		select {
		case err := <-done:
			server.Stop()
			return err
		case <-run.Done():
		case <-serving.Done():
		}
		// Cancel unfinished streams on termination and join the handlers before flushing.
		server.Stop()
		return <-done
	})
}

// A checkout can be busy compiling for a long time between cache reads.
type storageClients struct {
	mu    sync.Mutex
	count int
	idle  time.Duration
	timer *time.Timer
	last  time.Time
	stop  context.CancelFunc
}

func (c *storageClients) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.count == 0 && time.Since(c.last) >= c.idle {
		c.stop()
	}
}
func (c *storageClients) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context { return ctx }
func (c *storageClients) HandleRPC(context.Context, stats.RPCStats)                       {}
func (c *storageClients) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}
func (c *storageClients) HandleConn(_ context.Context, event stats.ConnStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch event.(type) {
	case *stats.ConnBegin:
		c.count++
		c.timer.Stop()
	case *stats.ConnEnd:
		c.count--
		if c.count == 0 {
			c.last = time.Now()
			c.timer.Reset(c.idle)
		}
	}
}
