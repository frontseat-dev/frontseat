package frontseat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	credentialv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/credential/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/credential/v1alpha1/credentialv1alpha1connect"
	"github.com/frontseat-dev/frontseat/sdk/go/bearer"
)

// keeping is a control plane that keeps credentials, lists them a page
// at a time and counts what it is asked.
type keeping struct {
	credentialv1alpha1connect.UnimplementedCredentialServiceHandler
	set, pages atomic.Int32
}

func (k *keeping) SetCredential(context.Context, *credentialv1.SetCredentialRequest) (*credentialv1.SetCredentialResponse, error) {
	k.set.Add(1)
	return &credentialv1.SetCredentialResponse{}, nil
}

func (k *keeping) ListCredentials(_ context.Context, r *credentialv1.ListCredentialsRequest) (*credentialv1.ListCredentialsResponse, error) {
	k.pages.Add(1)
	if r.GetPageToken() == "" {
		return &credentialv1.ListCredentialsResponse{Credentials: []*credentialv1.Credential{{Host: "a.example", Username: "a"}, {Host: "b.example", Username: "b"}}, NextPageToken: "more"}, nil
	}
	return &credentialv1.ListCredentialsResponse{Credentials: []*credentialv1.Credential{{Host: "c.example", Username: "c"}}}, nil
}

func keptBy(t *testing.T, k *keeping) string {
	t.Helper()
	api := connect.NewServer()
	credentialv1alpha1connect.RegisterCredentialServiceHandler(api, k)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// A credential's secret is sent where no one on the way reads it alone,
// whether or not the client presents a token: one for a control plane
// over http on another machine is refused before anything is sent. The
// control is the same credential for a control plane on this machine,
// which is kept.
func TestACredentialIsNotSentInClearToAnotherMachine(t *testing.T) {
	far := client(t, "http://frontseat.example:7700")
	if err := far.Credentials().Set(context.Background(), Credential{Host: "forge.example", Username: "me", Secret: "s3cret"}); !errors.Is(err, bearer.ErrInClear) {
		t.Errorf("a credential for a control plane over http on another machine: %v, want it refused, ErrInClear", err)
	}
	k := &keeping{}
	near := client(t, keptBy(t, k))
	if err := near.Credentials().Set(context.Background(), Credential{Host: "forge.example", Username: "me", Secret: "s3cret"}); err != nil || k.set.Load() != 1 {
		t.Errorf("the control: a credential for a control plane on this machine: %v, kept %d times", err, k.set.Load())
	}
}

// Credentials are listed a page at a time, as they are read: one read
// to its end asks for every page, and one left after its first asks for
// the first alone.
func TestCredentialsAreListedAPageAtATimeAsTheyAreRead(t *testing.T) {
	k := &keeping{}
	credentials := client(t, keptBy(t, k)).Credentials()
	all, err := Collect(credentials.List(context.Background()))
	var hosts []string
	for _, each := range all {
		hosts = append(hosts, each.Host)
	}
	if err != nil || !slices.Equal(hosts, []string{"a.example", "b.example", "c.example"}) || k.pages.Load() != 2 {
		t.Errorf("read %v, %v over %d pages, want three over two", hosts, err, k.pages.Load())
	}
	k.pages.Store(0)
	for range credentials.List(context.Background()) {
		break
	}
	if k.pages.Load() != 1 {
		t.Errorf("a list left after its first asked for %d pages, want one", k.pages.Load())
	}
}
