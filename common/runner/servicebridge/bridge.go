// The static Linux bridge runs inside a service's private network namespace.
// Its route listeners are the same ones used by the service confiner.
package servicebridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"syscall"
	"time"

	"github.com/frontseat-dev/frontseat/common/confine"
)

func Run() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == "connect" {
		conn, err := net.DialTimeout("tcp", args[1], 5*time.Second)
		if err != nil {
			os.Exit(1)
		}
		defer conn.Close()
		go func() { io.Copy(conn, os.Stdin); conn.(*net.TCPConn).CloseWrite() }()
		if _, err := io.Copy(os.Stdout, conn); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(args) >= 3 && args[0] == "bounded" {
		limit, err := time.ParseDuration(args[1])
		if err != nil || limit <= 0 {
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		cmd := exec.Command(args[2], args[3:]...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if ok, _ := Command(ctx, cmd); !ok {
			os.Exit(1)
		}
		return
	}
	if (len(args) == 4 || len(args) == 5) && args[0] == "probe" {
		limit := 2 * time.Second
		if len(args) == 5 {
			limit, _ = time.ParseDuration(args[4])
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		if !Probe(ctx, args[1], args[2], args[3]) {
			os.Exit(1)
		}
		return
	}
	if len(args) == 0 || (args[0] != "routes" && args[0] != "at") {
		fmt.Fprintln(os.Stderr, "expected service routes")
		os.Exit(2)
	}
	confine.Run()
}

// Probe checks the same loopback endpoint in the container or on the test worker.
func Probe(ctx context.Context, addr, path, body string) bool {

	if path == "" {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil || req.URL.Host != addr {
		return false
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false
	}
	if body == "" {
		return true
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	match, e := regexp.Match(body, data)
	return err == nil && e == nil && match
}

// Command reaps the entire probe group on completion or timeout. Closing
// the engine exec stream alone would leave the command in the container.
func Command(ctx context.Context, cmd *exec.Cmd) (bool, error) {
	var err error
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err = cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		if e := confine.SignalGroup(cmd.Process.Pid, syscall.SIGKILL); e != nil {
			return false, e
		}
		<-done
		return false, ctx.Err()
	}
	if e := confine.SignalGroup(cmd.Process.Pid, syscall.SIGKILL); e != nil {
		return false, e
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return err == nil, err
}
