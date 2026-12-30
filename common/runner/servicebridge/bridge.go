// The static Linux bridge runs inside a service's private network namespace.
// Its route listeners are the same ones used by the service confiner.
package servicebridge

import (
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
		if args[2] == "" {
			c, err := net.DialTimeout("tcp", args[1], time.Second)
			if err != nil {
				os.Exit(1)
			}
			c.Close()
			return
		}
		client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Get("http://" + args[1] + args[2])
		if err != nil {
			os.Exit(1)
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			os.Exit(1)
		}
		if args[3] != "" {
			body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			match, e := regexp.Match(args[3], body)
			if err != nil || e != nil || !match {
				os.Exit(1)
			}
		}
		return
	}
	if len(args) == 0 || (args[0] != "routes" && args[0] != "at") {
		fmt.Fprintln(os.Stderr, "expected service routes")
		os.Exit(2)
	}
	confine.Run()
}
