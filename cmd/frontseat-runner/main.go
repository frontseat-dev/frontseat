// Command frontseat-runner keeps the grid's runner sandboxes and runs
// what each runs. Told `pool`, it keeps one OpenShell sandbox for each slot
// of the worker (package runner, Pool); told `serve`, it is the runner in
// one, which runs each action the worker sends it, confined, and nothing
// else (package runner, Confined); the local stack runs it so. Otherwise
// it is the runner of the workers that run tests with services: a runner
// sandbox for each action, and a sandbox for each service it names, each
// one the OpenShell gateway makes. It is told by its flags alone.
//
//	frontseat-runner pool --gateway https://127.0.0.1:8090 --identity DIR \
//	  --image IMAGE --bb /var/lib/frontseat/bb --slots /var/lib/frontseat/worker \
//	  --count 8 --egress 2 --hosts /etc/frontseat/egress-hosts
//	frontseat-runner serve --listen /slot/listen --build /slot/build [--confiner /bb/frontseat-confine]
//	frontseat-runner given
//	frontseat-runner --compute kubernetes --claim CLAIM --node NODE --claim-root /claim \
//	  --worker /claim/worker --bb /claim/bb --sandbox-user 10001 \
//	  --registry-mirror docker.io=https://mirror/dockerhub ...
//
// Over Kubernetes (--compute kubernetes) the gateway is to take what a
// sandbox's driver configuration says (OpenShell's allow_driver_config =
// true): every directory a sandbox is given is a sub_path of the claim,
// and the sandbox is pinned to the claim's node, that way.
//
// Told `given`, it prints what an action its runners start is given, as a
// worker of it advertises it (the platform property given): the record
// it was built with, saying the version of Landlock this kernel confines
// an action by.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/frontseat-dev/frontseat/grid/runner"
)

// registries collects a flag given once for each registry, as
// REGISTRY=ADDRESS. What is mistaken is kept, and said once every flag is
// read, by the mistake alone: the flag package repeats the value a Set
// refuses, and an address may hold a credential.
type registries struct {
	flag    string
	given   map[string]string
	mistake string
}

func (r *registries) String() string { return "" }

func (r *registries) Set(v string) error {
	from, to, ok := strings.Cut(v, "=")
	switch {
	case r.mistake != "":
	case !ok || from == "" || to == "":
		r.mistake = "an entry is not REGISTRY=ADDRESS"
	case r.given[from] != "":
		r.mistake = "a registry is given twice"
	default:
		r.given[from] = to
	}
	return nil
}

// mistaken says what is mistaken of what a flag was given, naming none
// of it, or nothing.
func (r *registries) mistaken() error {
	if r.mistake == "" {
		return nil
	}
	return fmt.Errorf("--%s: %s", r.flag, r.mistake)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "pool" {
		os.Exit(pool(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(serve(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "ready" {
		os.Exit(ready(os.Args[2:]))
	}
	if len(os.Args) == 2 && os.Args[1] == "given" {
		fmt.Println(runner.Given())
		os.Exit(0)
	}
	var config runner.Config
	given, mirrors := &registries{flag: "registry", given: map[string]string{}}, &registries{flag: "registry-mirror", given: map[string]string{}}
	flag.StringVar(&config.Socket, "socket", "", "where it listens, in a directory of its own in the worker's, which only the worker may enter")
	flag.StringVar(&config.Worker, "worker", "", "the worker's directory, as the runner sees it")
	flag.StringVar(&config.Host, "worker-host", "", "the worker's directory, as the container runtime sees it")
	flag.StringVar(&config.Image, "image", "", "the image actions run in")
	flag.StringVar(&config.Gateway, "gateway", "", "the OpenShell gateway that makes every sandbox, as a URL")
	flag.StringVar(&config.Identity, "identity", "", "the directory holding what the gateway is known by and knows this program by: ca.crt, tls.crt and tls.key")
	flag.StringVar(&config.Runtime, "runtime", "", "the command line of the gateway's container runtime (podman), asked what an image is started with; not given with --compute kubernetes")
	flag.StringVar(&config.Compute, "compute", "", "the gateway's compute driver: kubernetes, whose sandboxes are given every directory from a node-local claim (--claim, --node, --claim-root) and whose images are read from their registries (--registry-mirror); not given, the container runtime --runtime names")
	flag.StringVar(&config.Claim, "claim", "", "with --compute kubernetes, the node-local persistent volume claim every directory a sandbox is given is of")
	flag.StringVar(&config.ClaimRoot, "claim-root", "", "with --compute kubernetes, the claim's root as the runner sees it, beneath which --worker and --bb are")
	flag.StringVar(&config.Node, "node", "", "with --compute kubernetes, the node the claim's volume is local to, as its label kubernetes.io/hostname names it, which every sandbox is pinned to by that label")
	flag.Var(mirrors, "registry-mirror", "with --compute kubernetes, a registry and the mirror its images are read from, as HOST=URL (docker.io=https://mirror.example/dockerhub); give it once for each; an image of a registry none is given for is not read")
	flag.IntVar(&config.SandboxUser, "sandbox-user", 0, "with --compute kubernetes, the user every sandbox's workload runs as (OpenShell's 10001), whose what the runner makes for a sandbox to write is")
	flag.StringVar(&config.Advertised, "advertised-image", "", "the container-image its workers advertise, where that is a name and no image (docker://frontseat.dev/workers/v1): a program prepared under it is run in --image; not given, a program is prepared under --image's own name")
	flag.StringVar(&config.BB, "bb", "", "the directory the runner and the confiners are in, as the container runtime sees it")
	flag.IntVar(&config.Makings, "makings", runner.Makings, "how many sandboxes it asks the gateway for, or to remove, at once; the rest wait their turn")
	flag.Var(given, "registry", "a registry an image may come from and the proxy's address for it, as registry=proxy; give it once for each; without any, images are pulled from their registries")
	flag.StringVar(&config.State, "state", "", "the directory it keeps what is its own in: the sandbox service's records and the socket it is asked on")
	flag.Parse()
	for _, r := range []*registries{given, mirrors} {
		if err := r.mistaken(); err != nil {
			fmt.Fprintln(os.Stderr, "frontseat-runner:", err)
			os.Exit(2)
		}
	}
	config.Registries = given.given
	if len(mirrors.given) > 0 {
		config.Mirrors = mirrors.given
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runner.Serve(ctx, config); err != nil {
		log.Fatal(err)
	}
}

// ready says whether the grid has its workers (frontseat-runner ready):
// it asks the scheduler once, and returns 0 where every worker is
// there, and 1, saying how many are, where not.
func ready(arguments []string) int {
	options := flag.NewFlagSet("frontseat-runner ready", flag.ContinueOnError)
	scheduler := options.String("scheduler", "", "where the grid's scheduler says its state, as HOST:PORT")
	workers := options.Int("workers", 0, "how many workers the grid is to have, over all its queues")
	if err := options.Parse(arguments); err != nil {
		return 2
	}
	if *scheduler == "" || *workers < 1 || options.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "frontseat-runner ready: --scheduler and --workers are given, and nothing else")
		return 2
	}
	if err := runner.Ready(context.Background(), *scheduler, *workers); err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-runner ready:", err)
		return 1
	}
	return 0
}

// serve is the runner of a runner sandbox (frontseat-runner serve): it
// answers the worker on the socket at --listen, running each action in
// the build directory --build names, until it is stopped, and returns its
// exit status.
func serve(arguments []string) int {
	options := flag.NewFlagSet("frontseat-runner serve", flag.ContinueOnError)
	listen := options.String("listen", "", "the socket the worker asks it on")
	build := options.String("build", "", "the slot's build directory, which the worker's paths are relative to")
	shm := options.Bool("private-shm", false, "the runner has a private /dev/shm tmpfs to clear between actions")
	private := options.Bool("private-temporaries", false, "that /tmp is this runner's alone: an action writes all of it, and it is emptied whole between two")
	confiner := options.String("confiner", "", "the confiner it starts around every command, which it holds from before it serves; frontseat-confine beside it, at /bb, where it is not given")
	if err := options.Parse(arguments); err != nil {
		return 2
	}
	if *listen == "" || *build == "" || options.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "frontseat-runner serve: --listen and --build are given, --confiner, --private-temporaries and --private-shm may be, and nothing else")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runner.ServeConfined(ctx, *listen, &runner.Confined{Build: *build, Confiner: *confiner, PrivateTemporaries: *private, PrivateSHM: *shm}); err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-runner serve:", err)
		return 1
	}
	return 0
}

// pool keeps the grid's runner sandboxes (frontseat-runner pool): one
// for each slot of the worker, made by an OpenShell gateway, until it is
// stopped, and returns its exit status.
func pool(arguments []string) int {
	options := flag.NewFlagSet("frontseat-runner pool", flag.ContinueOnError)
	gateway := options.String("gateway", "", "the OpenShell gateway that makes the sandboxes, as https://HOST:PORT")
	identity := options.String("identity", "", "the directory holding what the gateway is known by and knows this program by: ca.crt, tls.crt and tls.key")
	image := options.String("image", "", "the runner image each sandbox is made of, by its digest")
	bb := options.String("bb", "", "the directory holding the runner and the confiners, as the gateway's host has it")
	slots := options.String("slots", "", "the worker's directory holding each slot's, by its number from one, as the gateway's host has it")
	count := options.Int("count", 0, "how many slots the worker has, numbered from one")
	egress := options.Int("egress", 0, "how many of the last slots reach the hosts --hosts names")
	listed := options.String("hosts", "", "a file of the hosts an egress slot reaches, one NAME:PORT a line")
	if err := options.Parse(arguments); err != nil || options.NArg() > 0 {
		return 2
	}
	for name, given := range map[string]string{"--gateway": *gateway, "--identity": *identity, "--image": *image, "--bb": *bb, "--slots": *slots, "--hosts": *listed} {
		if given == "" {
			fmt.Fprintf(os.Stderr, "frontseat-runner pool: %s is not given\n", name)
			return 2
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	read, err := os.ReadFile(*listed)
	if err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-runner pool:", err)
		return 1
	}
	hosts, err := runner.EgressHosts(string(read))
	if err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-runner pool:", err)
		return 1
	}
	p := runner.Pool{Image: *image, BB: *bb, Slots: *slots, Count: *count, Egress: *egress, Hosts: hosts}
	if err := runner.KeepPool(ctx, *gateway, *identity, p); err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-runner pool:", err)
		return 1
	}
	return 0
}
