package transport

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"connectrpc.com/connect/v2"

	"github.com/frontseat-dev/frontseat/sdk/go/bearer"
)

// Option changes how a Client reaches its server.
type Option struct {
	apply func(*Reach)
}

// WithToken has a Client present a token with every request it makes,
// and every tunnel it opens, as a bearer's (Authorization: Bearer): the
// token a control plane knows the caller by. It is presented to the
// server the Client is made for, and to no other origin: not to an
// address a server answers with, and not where a server redirects,
// which is never followed.
func WithToken(token string) Option {
	return Option{apply: func(r *Reach) { r.Token = token }}
}

// WithHTTPClient has a Client make its requests, and open its tunnels,
// with an HTTP client of the caller's: one its program instruments, or
// one that trusts another certificate. Without it, requests are made
// with Go's own transport and carry the trace of the context they are
// made in. The client given is not changed. A Client that presents a
// token (WithToken) follows no redirect, whatever the caller's client
// says of redirects; one that presents none follows them as the
// caller's client does.
func WithHTTPClient(client *http.Client) Option {
	return Option{apply: func(r *Reach) { r.HTTP = client }}
}

// Connection binds a Connect client and tunnel settings to one validated origin.
type Connection struct {
	API    *connect.Client
	Reach  Reach
	Server *url.URL
}

// Connect prepares a client of the server at an address: a URL of http or
// https and a host, such as http://127.0.0.1:7700, with no user, no
// path but /, no query and no fragment; a trailing / is left out.
// Nothing is asked of the server until a call is made. An address that
// is none of that is refused, and so is a Client that would present its
// token (WithToken) in clear to another machine: over http to a host
// that is not this machine's (bearer.ErrInClear). A control plane on
// another machine is named with https.
func Connect(server string, options ...Option) (*Connection, error) {
	at, err := address(server)
	if err != nil {
		return nil, err
	}
	var reach Reach
	for _, option := range options {
		if option.apply != nil {
			option.apply(&reach)
		}
	}
	if reach.Token != "" && !bearer.Private(at) {
		return nil, bearer.ErrInClear
	}
	reach.Origin = at.String()
	return &Connection{API: New(reach.Origin, reach, errorsRead), Reach: reach, Server: at}, nil
}

// address is the server an address names, or why it names none.
func address(server string) (*url.URL, error) {
	at, err := url.Parse(server)
	switch {
	case err != nil:
		return nil, fmt.Errorf("a server is named by a URL, http://host:port or https://host: %w", err)
	case at.Scheme != "http" && at.Scheme != "https":
		return nil, fmt.Errorf("a server is named by a URL of http or https, and %q is not one", server)
	case at.Host == "":
		return nil, fmt.Errorf("a server is named by a URL with a host, and %q has none", server)
	case at.User != nil:
		return nil, errors.New("a server is named with no user: a token is given with WithToken")
	case at.RawQuery != "" || at.ForceQuery || at.Fragment != "" || strings.Contains(server, "#"):
		return nil, fmt.Errorf("a server is named by its scheme, host and port alone, and %q says more", server)
	case at.Path != "" && at.Path != "/":
		return nil, fmt.Errorf("a server is named by its scheme, host and port alone, and %q names a path", server)
	}
	return &url.URL{Scheme: at.Scheme, Host: at.Host}, nil
}
