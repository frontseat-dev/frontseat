package protocol

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

func TestSharedWorkerBudget(t *testing.T) {
	l := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	RegisterBudget(server)
	go server.Serve(l)
	t.Cleanup(server.Stop)
	connect := func() *grpc.ClientConn {
		conn, err := grpc.NewClient("passthrough:///worker", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, second := connect(), connect()
	capacity := Resources{CPU: 4, Memory: 8 << 30}
	take := func(c *grpc.ClientConn, cpu, mem int64) func() {
		_, release, err := capacity.Reserve(ctx, c, Resources{cpu, mem << 30})
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	release := take(first, 2, 6)
	defer release()
	for _, need := range []Resources{{3, 1 << 30}, {1, 3 << 30}} {
		wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		_, done, err := capacity.Reserve(wait, second, need)
		if err == nil {
			done()
			t.Fatal("exceeded budget", need)
		}
		if wait.Err() != context.DeadlineExceeded {
			t.Fatal(err)
		}
		stop()
	}
	larger := Resources{CPU: 8, Memory: 16 << 30}
	wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, done, err := larger.Reserve(wait, second, Resources{6, 1 << 30}); err == nil {
		done()
		t.Error("second checkout overrode the active budget")
	}
	take(second, 2, 2)()
	first.Close()
	take(second, 4, 8)()
	take(second, 8, 12)()
}
