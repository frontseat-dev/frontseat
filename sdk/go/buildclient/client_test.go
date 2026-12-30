package buildclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
)

type graphFixture struct {
	buildv1alpha1connect.UnimplementedGraphServiceHandler
}

func (graphFixture) ListEntities(context.Context, *buildv1.ListEntitiesRequest) (*buildv1.ListEntitiesResponse, error) {
	return &buildv1.ListEntitiesResponse{Entities: []*buildv1.Entity{{}}}, nil
}

func TestGraphUsesTheDaemonToken(t *testing.T) {
	api := connect.NewServer()
	buildv1alpha1connect.RegisterGraphServiceHandler(api, graphFixture{})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer daemon-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	for _, token := range []string{"", "invalid", "daemon-token"} {
		client, err := New(server.URL, WithToken(token))
		if err != nil {
			t.Fatal(err)
		}
		entities, err := Collect(client.Entities(t.Context()))
		if token == "daemon-token" {
			if err != nil || len(entities) != 1 {
				t.Fatalf("authorized query: %v, %v", entities, err)
			}
		} else if len(entities) != 0 || connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Errorf("unauthorized query: %v, %v", entities, err)
		}
	}
}

type checkoutFixture struct {
	buildv1alpha1connect.UnimplementedBuildServiceHandler
}

func (checkoutFixture) CreateBuild(_ context.Context, req *buildv1.CreateBuildRequest) (*buildv1.CreateBuildResponse, error) {
	if !req.GetRecordCheckout() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "missing checkout request")
	}
	return &buildv1.CreateBuildResponse{Build: &buildv1.Build{Id: "build_snapshot"}}, nil
}

func TestCommittedBuildRequestsReachTheDaemon(t *testing.T) {
	api := connect.NewServer()
	buildv1alpha1connect.RegisterBuildServiceHandler(api, checkoutFixture{})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, api)
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	build, err := client.Build(t.Context(), BuildRequest{RecordCheckout: true})
	if err != nil || build.ID() != "build_snapshot" {
		t.Fatal(err)
	}
}
