package download

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type archiveStore struct {
	puts  int
	saved execution.Digest
}

func (s *archiveStore) LookupArchive(context.Context, string) (execution.Digest, error) {
	return s.saved, nil
}
func (s *archiveStore) StoreArchive(_ context.Context, _ string, file string, d execution.Digest) error {
	b, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	if string(b) != "abc" {
		panic("unverified bytes published")
	}
	s.puts++
	s.saved = d
	return nil
}
func TestDirectArchiveVerifiesBeforePublishing(t *testing.T) {
	store := &archiveStore{}
	client, err := Direct(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const url = "https://registry.npmjs.org/pkg/-/pkg-1.tgz"
	body := "bad"
	asks := 0
	client.direct.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		asks++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	sum := sha512.Sum512([]byte("abc"))
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	for _, u := range []string{"https://other.example.org/pkg/-/pkg-1.tgz", "https://registry.npmjs.org:1234/pkg/-/pkg-1.tgz"} {
		if _, err := client.Fetch(t.Context(), u, integrity); err == nil {
			t.Fatal("unexpected origin accepted")
		}
	}
	if asks != 0 {
		t.Fatal("unexpected origin contacted")
	}
	if _, err := client.Fetch(t.Context(), url, integrity); !errors.Is(err, ErrIntegrity) || store.puts != 0 {
		t.Fatalf("corrupt package: %v", err)
	}
	body = "abc"
	for range 2 {
		client.Forget()
		got, err := client.Fetch(t.Context(), url, integrity)
		if err != nil || got.Hash != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || got.Size != 3 {
			t.Fatalf("valid package: %v %v", got, err)
		}
	}
	if asks != 2 || store.puts != 1 {
		t.Fatalf("asks=%d puts=%d", asks, store.puts)
	}
}

func TestDirectNeverBypassesRegistryRewrite(t *testing.T) {
	c, err := Direct(&archiveStore{}, []Rewrite{{From: "^https://registry[.]npmjs[.]org/", To: "https://mirror/"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.direct.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		t.Error("contacted network")
		return nil, errors.New("unexpected request")
	})
	_, err = c.Fetch(t.Context(), "https://registry.npmjs.org/pkg/-/pkg-1.tgz", "sha512-"+base64.StdEncoding.EncodeToString(make([]byte, 64)))
	if err == nil || !strings.Contains(err.Error(), "rewrite") {
		t.Fatal(err)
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
