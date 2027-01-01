package download

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type worker func(context.Context, execution.Action) (execution.Result, error)

func (w worker) Execute(ctx context.Context, a execution.Action) (execution.Result, error) {
	return w(ctx, a)
}

const crateURL = "https://static.crates.io/crates/example-sys/1.2.3-rc.1+build.2/download"
const npmURL = "https://registry.npmjs.org/@acme/pkg/-/pkg-1.tgz"
const crateHash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

func runDownload(t *testing.T) worker {
	return func(ctx context.Context, a execution.Action) (execution.Result, error) {
		if a.Platform[execution.NetworkProperty] != execution.Egress || a.Platform[execution.ObserveProperty] != "" || a.Observed || a.Platform["worker"] != "test" || !slices.Equal(a.Outputs, []string{"archive"}) {
			return execution.Result{}, fmt.Errorf("wrong action %+v", a)
		}
		cmd := exec.CommandContext(ctx, a.Arguments[0], a.Arguments[1:]...)
		cmd.Dir = t.TempDir()
		cmd.Env = []string{}
		for k, v := range a.Environment {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		file, readErr := os.ReadFile(filepath.Join(cmd.Dir, "archive"))
		if err != nil {
			if !os.IsNotExist(readErr) {
				t.Error("unverified bytes published")
			}
			return execution.Result{ExitCode: cmd.ProcessState.ExitCode(), Stderr: out}, nil
		}
		if readErr != nil {
			return execution.Result{}, readErr
		}
		d := execution.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256(file)), Size: int64(len(file))}
		return execution.Result{Outputs: map[string]execution.Held{"archive": {Digest: d}}}, nil
	}
}

func TestDirectArchiveVerifiesBeforePublishing(t *testing.T) {
	sum := sha512.Sum512([]byte("abc"))
	for url, lock := range map[string]string{npmURL: "sha512-" + base64.StdEncoding.EncodeToString(sum[:]), crateURL: crateHash} {
		t.Run(url, func(t *testing.T) {
			var calls atomic.Int32
			mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/private/download" {
					t.Error("unexpected path", r.URL.Path)
				}
				switch calls.Add(1) {
				case 1:
					http.Redirect(w, r, "/elsewhere", http.StatusFound)
				case 2:
					fmt.Fprint(w, "bad")
				default:
					fmt.Fprint(w, "abc")
				}
			}))
			defer mirror.Close()
			grid := runDownload(t)
			client, err := Direct(grid, execution.Recorded(map[string]string{"worker": "test"}, execution.HeldRoot), Config{Rewrites: []Rewrite{{From: "^https://.*$", To: mirror.URL + "/private/download"}}})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if _, err := client.Fetch(t.Context(), url, lock); err == nil || errors.Is(err, ErrIntegrity) || calls.Load() != 1 {
				t.Fatalf("redirect: %v, calls=%d", err, calls.Load())
			}
			if _, err := client.Fetch(t.Context(), url, lock); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("wrong integrity: %v", err)
			}
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Go(func() {
					alias := strings.Replace(strings.Replace(url, "example-sys", fmt.Sprintf("example-%d", i), 1), "@acme", fmt.Sprintf("@acme%d", i), 1)
					got, err := client.Fetch(t.Context(), alias, lock)
					if err != nil || got.Hash != crateHash || got.Size != 3 {
						t.Errorf("got %v: %v", got, err)
					}
				})
			}
			wg.Wait()
			if calls.Load() != 3 {
				t.Errorf("got %d requests", calls.Load())
			}
			if _, err := client.Fetch(t.Context(), url, lock); err != nil || calls.Load() != 3 {
				t.Fatalf("warm hit %v after %d requests", err, calls.Load())
			}
			client.Forget()
			if _, err := client.Fetch(t.Context(), url, lock); err != nil || calls.Load() != 4 {
				t.Fatalf("after eviction: %v calls=%d", err, calls.Load())
			}
		})
	}
}

func TestDirectNeverBypassesRegistryRewrite(t *testing.T) {
	for _, target := range []string{"https://user:secret@mirror/pkg", "https://mirror/pkg?token=secret", "file:///secret", "https://mirror/../secret", "https://2130706433/secret", "https://mir ror/secret", "https://mirror:/secret", "http://mirror/\nsecret"} {
		c, err := Direct(worker(func(context.Context, execution.Action) (execution.Result, error) {
			t.Error("sent an invalid mirror to a worker")
			return execution.Result{}, nil
		}), nil, Config{Rewrites: []Rewrite{{From: "^https://.*$", To: target}}})
		if err == nil {
			_, err = c.Fetch(t.Context(), crateURL, crateHash)
			c.Close()
		}
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid mirror: %v", err)
		}
	}
}

func TestWorkerDownloadRequiresALockedPublicArchive(t *testing.T) {
	var calls atomic.Int32
	c, err := Direct(worker(func(_ context.Context, a execution.Action) (execution.Result, error) {
		calls.Add(1)
		return execution.Result{Outputs: map[string]execution.Held{"archive": {Digest: execution.Digest{Hash: strings.Repeat("1", 64), Size: 3}}}}, nil
	}), nil, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, url := range []string{crateURL + "?key=x", strings.Replace(crateURL, ".io/", ".io:443/", 1), strings.Replace(crateURL, "example-sys", "..", 1), strings.Replace(crateURL, "example-sys", "a%2fb", 1), npmURL, "https://other.example/pkg"} {
		if _, err := c.Fetch(t.Context(), url, crateHash); err == nil {
			t.Errorf("accepted %s", url)
		}
	}
	for _, sum := range []string{"", "bad", "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))} {
		if _, err := c.Fetch(t.Context(), crateURL, sum); err == nil {
			t.Errorf("accepted %s", sum)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("untrusted URL or pin reached the worker")
	}
	if _, err := c.Fetch(t.Context(), crateURL, crateHash); !errors.Is(err, ErrIntegrity) || calls.Load() != 1 {
		t.Fatalf("wrong cached digest: %v", err)
	}
}

func TestAssetIntegrityIsDistinctFromInfrastructureFailure(t *testing.T) {
	for msg, want := range map[string]bool{"Fetched content did not match checksum.sri qualifier": true, "server unavailable": false} {
		err := assetFailure("https://registry.npmjs.org/", status.New(codes.Internal, msg))
		if errors.Is(err, ErrIntegrity) != want {
			t.Fatal(err)
		}
	}
}

func crateResult() execution.Result {
	return execution.Result{Outputs: map[string]execution.Held{"archive": {Digest: execution.Digest{Hash: crateHash, Size: 3}}}}
}

func mirroredClient(t *testing.T, grid worker) *Client {
	t.Helper()
	c, err := Direct(grid, nil, Config{Rewrites: []Rewrite{{From: "^https://.*$", To: "https://mirror/pkg"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestWorkerDownloadChecksRouteBeforeCacheLookup(t *testing.T) {
	var calls atomic.Int32
	grid := worker(func(_ context.Context, a execution.Action) (execution.Result, error) {
		calls.Add(1)
		if !slices.Contains(a.Arguments, "https://mirror/pkg") {
			t.Error("did not use mirror")
		}
		return crateResult(), nil
	})
	c := mirroredClient(t, grid)
	for _, u := range []string{crateURL, strings.Replace(crateURL, "example-sys", "other", 1)} {
		if _, err := c.Fetch(t.Context(), u, crateHash); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("same mirror and pin reached worker %d times", calls.Load())
	}
	if _, err := c.Fetch(t.Context(), "https://other.example/untrusted", crateHash); err == nil {
		t.Error("mirror hid an unapproved URL")
	}
	if c, err := Direct(grid, nil, Config{Rewrites: []Rewrite{{From: "^https://([^/]+)/.*$", To: "https://$1/pkg"}}}); err == nil {
		c.Close()
		t.Error("allowed repository content to choose the mirror host")
	}
}

func TestWorkerDownloadRechecksGridAuthorization(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	write := func(token string) {
		if err := os.WriteFile(file, []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("aaa.bbb.ccc")
	var calls atomic.Int32
	grid := worker(func(_ context.Context, a execution.Action) (execution.Result, error) {
		if strings.Contains(fmt.Sprint(a), "aaa.bbb.ccc") {
			t.Error("grid token sent to worker")
		}
		if calls.Add(1) == 2 {
			write("ddd.eee.fff")
		}
		return crateResult(), nil
	})
	config := Config{}
	config.Access.Token = file
	c, err := Direct(grid, nil, config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Fetch(t.Context(), crateURL, crateHash); err != nil {
		t.Fatal(err)
	}
	write("xxx.yyy.zzz")
	if _, err := c.Fetch(t.Context(), crateURL, crateHash); err == nil {
		t.Error("accepted result across token change during lookup")
	}
	if _, err := c.Fetch(t.Context(), crateURL, crateHash); err != nil || calls.Load() != 3 {
		t.Errorf("fresh lookup: %v after %d calls", err, calls.Load())
	}
}

func TestWorkerDownloadSharesAnActiveRequestAfterWaiterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		grid := worker(func(ctx context.Context, a execution.Action) (execution.Result, error) {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return execution.Result{}, ctx.Err()
			case <-release:
			}
			return crateResult(), nil
		})
		c := mirroredClient(t, grid)
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		ask := func(ctx context.Context, url string) <-chan error {
			ready := make(chan error, 1)
			go func() { _, err := c.Fetch(ctx, url, crateHash); ready <- err }()
			synctest.Wait()
			return ready
		}
		one := ask(first, crateURL)
		two := ask(t.Context(), strings.Replace(crateURL, "example-sys", "alias", 1))
		cancel()
		if err := <-one; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled waiter: %v", err)
		}
		close(release)
		if err := <-two; err != nil || calls.Load() != 1 {
			t.Errorf("remaining waiter: %v after %d requests", err, calls.Load())
		}
	})
}
