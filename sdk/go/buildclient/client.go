// Package buildclient connects to a Frontseat build daemon.
package buildclient

import (
	"iter"
	"net/http"

	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	"github.com/frontseat-dev/frontseat/sdk/go/internal/transport"
)

// Option configures the connection to a single server.
type Option = transport.Option

// WithToken sends a bearer token to the configured origin only.
func WithToken(token string) Option { return transport.WithToken(token) }

// WithHTTPClient uses the supplied HTTP client without modifying it.
func WithHTTPClient(client *http.Client) Option { return transport.WithHTTPClient(client) }

// Error describes an RPC failure, including its canonical code and service reason.
type Error = transport.Error

// Reason returns the service reason and domain carried by err.
func Reason(err error) (reason, domain string) { return transport.Reason(err) }

// Collect gathers items in order, returning partial results on failure.
func Collect[T any](seq iter.Seq2[T, error]) ([]T, error) { return transport.Collect(seq) }

// Client runs operations against a single build daemon.
type Client struct {
	builds   buildv1alpha1connect.BuildServiceClient
	releases buildv1alpha1connect.ReleaseServiceClient
	runs     buildv1alpha1connect.RunServiceClient
	graph    buildv1alpha1connect.GraphServiceClient
}

// New validates the daemon address without contacting it.
func New(server string, options ...Option) (*Client, error) {
	connection, err := transport.Connect(server, options...)
	if err != nil {
		return nil, err
	}
	return &Client{
		builds:   buildv1alpha1connect.NewBuildServiceClient(connection.API),
		releases: buildv1alpha1connect.NewReleaseServiceClient(connection.API),
		runs:     buildv1alpha1connect.NewRunServiceClient(connection.API),
		graph:    buildv1alpha1connect.NewGraphServiceClient(connection.API),
	}, nil
}
