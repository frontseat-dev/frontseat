package protocol

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/buildbarn/bb-remote-execution/pkg/resources"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Resources counts cores and bytes for the entire process tree.
type Resources resources.Amount

// All checkouts using one private storage socket share this queue. Only
// reservations cross the socket. Execution stays in the checkout daemon.
type budget struct {
	mu    sync.Mutex
	pool  resources.Pool
	queue []*reservation
}

type reservation struct {
	limit, cost Resources
	ready       chan struct{}
}

func (b *budget) admit() {
	for len(b.queue) > 0 {
		r := b.queue[0]
		if !b.pool.TryAcquire(resources.Amount(r.limit), resources.Amount(r.cost)) {
			return
		}
		b.queue[0] = nil
		b.queue = b.queue[1:]
		close(r.ready)
	}
}

func (b *budget) acquire(ctx context.Context, limit, cost Resources) (func(), error) {
	// Estimates larger than this host run alone. Never wait for capacity
	// that cannot exist.
	r := &reservation{limit, cost, make(chan struct{})}
	b.mu.Lock()
	b.queue = append(b.queue, r)
	b.admit()
	b.mu.Unlock()
	release := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		select {
		case <-r.ready:
			b.pool.Release(resources.Amount(r.limit), resources.Amount(r.cost))
		default:
			for i, q := range b.queue {
				if q == r {
					b.queue = append(b.queue[:i], b.queue[i+1:]...)
					break
				}
			}
		}
		b.admit()
	}
	select {
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-r.ready:
		return release, nil
	}
}

const workerService = "frontseat.internal.Worker"

var reserveStream = grpc.StreamDesc{StreamName: "Reserve", ServerStreams: true, Handler: serveReservation}

// RegisterBudget adds a private streaming RPC to the existing local socket.
// The server sends one acknowledgement after admission. Closing the stream
// releases the reservation, including when the client process dies.
func RegisterBudget(server *grpc.Server) {
	server.RegisterService(&grpc.ServiceDesc{ServiceName: workerService, HandlerType: (*any)(nil), Streams: []grpc.StreamDesc{reserveStream}}, &budget{})
}

func serveReservation(owner any, s grpc.ServerStream) error {
	if err := s.RecvMsg(&emptypb.Empty{}); err != nil {
		return err
	}
	ctx := s.Context()
	read := func(name string) int64 {
		v := metadata.ValueFromIncomingContext(ctx, name)
		if len(v) != 1 {
			return 0
		}
		n, err := strconv.ParseInt(v[0], 10, 64)
		if err != nil {
			return 0
		}
		return n
	}
	limit := Resources{read("worker-cpu"), read("worker-memory")}
	cost := Resources{read("action-cpu"), read("action-memory")}
	if min(limit.CPU, limit.Memory, cost.CPU, cost.Memory) <= 0 {
		return status.Error(codes.InvalidArgument, "invalid worker reservation")
	}
	release, err := owner.(*budget).acquire(ctx, limit, cost)
	if err != nil {
		return err
	}
	defer release()
	if err := s.SendMsg(&emptypb.Empty{}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// Reserve holds capacity until release. Losing the connection cancels the action.
func (r Resources) Reserve(ctx context.Context, conn *grpc.ClientConn, cost Resources) (context.Context, func(), error) {
	if cost == (Resources{}) {
		cost = Resources(resources.Default())
	}
	decimal := func(n int64) string { return strconv.FormatInt(n, 10) }
	// Cancellation during teardown must not free capacity until the runner
	// has actually stopped its subprocesses.
	lease, end := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, end)
	lease = metadata.AppendToOutgoingContext(lease, "worker-cpu", decimal(r.CPU), "worker-memory", decimal(r.Memory), "action-cpu", decimal(cost.CPU), "action-memory", decimal(cost.Memory))
	stream, err := conn.NewStream(lease, &reserveStream, "/"+workerService+"/Reserve")
	if err == nil {
		err = stream.SendMsg(&emptypb.Empty{})
	}
	if err == nil {
		err = stream.CloseSend()
	}
	if err == nil {
		err = stream.RecvMsg(&emptypb.Empty{})
	}
	stop()
	if err != nil || ctx.Err() != nil {
		end()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if status.Code(err) == codes.Unimplemented {
			return nil, nil, fmt.Errorf("local storage is running an older Frontseat without worker reservations, stop the older daemons before building: %w", err)
		}
		return nil, nil, fmt.Errorf("reserve local worker: %w", err)
	}
	run, cancel := context.WithCancel(ctx)
	go func() { stream.RecvMsg(&emptypb.Empty{}); cancel() }()
	return run, func() { cancel(); end() }, nil
}
