// Command runner serves Buildbarn on a worker-private Unix socket.
package main

import (
	"errors"
	"log"
	"net"
	"os"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/frontseat-dev/frontseat/build/grid/worker"
	"google.golang.org/grpc"
)

func main() {
	runner, err := worker.NewRunner("/worker/build")
	if err != nil {
		log.Fatal(err)
	}
	const socket = "/worker/runner"
	if info, err := os.Lstat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(socket); err != nil {
			log.Fatal(err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		log.Fatal(err)
	}
	server := grpc.NewServer()
	pb.RegisterRunnerServer(server, runner)
	log.Fatal(server.Serve(listener))
}
