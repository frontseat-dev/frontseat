// The static Linux bridge runs inside a service's private network namespace.
// Its route listeners are the same ones used by the service confiner.
package servicebridge

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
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
	if len(args) == 4 && args[0] == "probe" {
		if !Probe(context.Background(), args[1], args[2], args[3]) {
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
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if path == "" {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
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
