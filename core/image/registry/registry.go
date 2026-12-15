// Package registry reads what an image is started with from the registry
// it is named by, through a mirror where one is given for that registry,
// as a container runtime would pull it: where no runtime is there to be
// asked (image.Started), as under a gateway over Kubernetes.
package registry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"

	"github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Configuration is what an image's own configuration says it is started
// with.
type Configuration struct {
	// Entrypoint is what runs, and Command what it is given where a
	// sandbox names no arguments of its own.
	Entrypoint, Command []string
	// Environment is what the image sets.
	Environment map[string]string
	// User is the user it runs as, and WorkingDirectory where, as the
	// image says them; empty where it says none.
	User, WorkingDirectory string
}

// Reader reads an image's configuration from its registry.
type Reader struct {
	// mirrors are, by the registry an image is named by (docker.io),
	// where it is read in that registry's place.
	mirrors map[string]*url.URL
	// transport is what asks; remote's own where it is nil.
	transport http.RoundTripper
}

// New is a reader that reads an image of each registry mirrors names
// from its mirror, a URL of http or https, whose path, where it has
// one, is what the mirror holds the registry's repositories beneath
// (docker.io=https://mirror.example/dockerhub), and an image of any
// other registry from that registry. A mirror refused is not repeated:
// its URL may hold a credential.
func New(mirrors map[string]string) (*Reader, error) {
	r := &Reader{mirrors: map[string]*url.URL{}}
	for registry, mirror := range mirrors {
		if _, err := name.NewRegistry(registry, name.StrictValidation); err != nil || registry != strings.ToLower(registry) {
			return nil, errors.New("registry: a mirror is given for what is no registry's name, as an image names it (docker.io)")
		}
		u, err := url.Parse(mirror)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return nil, fmt.Errorf("registry: the mirror of %s is no URL of http or https, of a host and a path alone", registry)
		}
		r.mirrors[registry] = u
	}
	return r, nil
}

// Started reads what an image is started with: the configuration of the
// image for linux and this program's architecture, where its reference
// names an index of several, as the gateway's runtime on the nodes this
// program runs beside would choose it. An image named by no tag nor
// digest is its latest, as a runtime pulls it.
func (r *Reader) Started(ctx context.Context, image string) (Configuration, error) {
	ref, err := r.located(image)
	if err != nil {
		return Configuration{}, err
	}
	options := []remote.Option{remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: runtime.GOARCH})}
	if r.transport != nil {
		options = append(options, remote.WithTransport(r.transport))
	}
	img, err := remote.Image(ref, options...)
	if err != nil {
		return Configuration{}, fmt.Errorf("registry: reading %s: %w", image, err)
	}
	file, err := img.ConfigFile()
	if err != nil {
		return Configuration{}, fmt.Errorf("registry: the configuration of %s: %w", image, err)
	}
	config := file.Config
	environment := map[string]string{}
	for _, each := range config.Env {
		key, value, _ := strings.Cut(each, "=")
		environment[key] = value
	}
	return Configuration{Entrypoint: config.Entrypoint, Command: config.Cmd, Environment: environment, User: config.User, WorkingDirectory: config.WorkingDir}, nil
}

// located is where an image is read from: its mirror's, beneath the
// mirror's path, where one is given for its registry, and its registry
// otherwise, by its digest or its tag. A registry is read over https, and
// a mirror as its URL says.
func (r *Reader) located(image string) (name.Reference, error) {
	// What is refused is not repeated: a reference may hold a credential.
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return nil, errors.New("registry: what is to be read is not an image's reference, as Docker reads one")
	}
	named = reference.TagNameOnly(named)
	registry, repository := reference.Domain(named), reference.Path(named)
	var options []name.Option
	if mirror, ok := r.mirrors[registry]; ok {
		registry = mirror.Host
		if prefix := strings.Trim(mirror.Path, "/"); prefix != "" {
			repository = prefix + "/" + repository
		}
		if mirror.Scheme == "http" {
			options = append(options, name.Insecure)
		}
	}
	at := registry + "/" + repository
	if digested, ok := named.(reference.Digested); ok {
		return name.NewDigest(at+"@"+digested.Digest().String(), options...)
	}
	return name.NewTag(at+":"+named.(reference.Tagged).Tag(), options...)
}
