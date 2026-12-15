// Package registry reads what an image holds from a mirror of the
// registry it is named by, where no container runtime is there to be
// asked (image.Started), as under a gateway over Kubernetes: what it is
// started with (Started), and whether it holds anything beneath a
// directory (Holding).
//
// It reads from the mirror given for an image's registry and from
// nowhere else: an image of any other registry is refused by name before
// anything is asked, so that what a client of the grid names is no
// address the runner asks. Nothing is asked in the clear but a mirror
// given so. What it reads is bounded, and given a time. A failure says
// what failed, and never what a server answered, nor the image or the
// mirror's address: either may hold a credential.
package registry

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

const (
	// most is the most bytes a manifest, an index or a configuration
	// is read to.
	most = 4 << 20
	// mostLayers is the most bytes an image's layers are, as stored, for
	// Holding to read them, and mostUnpacked the most they unpack to.
	mostLayers   = 2 << 30
	mostUnpacked = 8 << 30
	// within is how long one reading is given, as the container
	// runtime is given for one answer (image.Started).
	within = 3 * time.Minute
)

// dockerHub are the names Docker Hub is reached by besides the one an
// image is named by, docker.io.
var dockerHub = map[string]bool{"index.docker.io": true, "registry-1.docker.io": true}

// repositoryPath is a path a mirror holds a registry's repositories
// beneath: components as a repository's are written.
var repositoryPath = regexp.MustCompile(`^(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)*/?$`)

var (
	errLarge = errors.New("its answer is larger than is read")
	errClear = errors.New("a request in the clear to another than a mirror given in the clear is not sent")
)

// Configuration is what an image's own configuration says it is started
// with.
type Configuration struct {
	// Entrypoint is what runs, and Command what it is given where a
	// sandbox names no arguments of its own.
	Entrypoint, Command []string
	// Environment is what the image sets.
	Environment map[string]string
}

// Reader reads images from the mirrors of their registries.
type Reader struct {
	// mirrors are, by the registry an image is named by (docker.io),
	// where it is read.
	mirrors map[string]*url.URL
	// base is what asks; remote's own where it is nil. within is how
	// long one reading is given; zero for within.
	base   http.RoundTripper
	within time.Duration

	mu sync.Mutex
	// held is what Holding found, by an image's digest and a directory.
	held map[[2]string]bool
}

// New is a reader of an image of each registry mirrors names from its
// mirror, a URL of http or https of a host and, where it has one, the
// path the mirror holds that registry's repositories beneath
// (docker.io=https://mirror.example/dockerhub). Docker Hub is docker.io,
// whichever of its names it is given by. A mirror refused is not
// repeated.
func New(mirrors map[string]string) (*Reader, error) {
	r := &Reader{mirrors: map[string]*url.URL{}, held: map[[2]string]bool{}}
	for registry, mirror := range mirrors {
		if _, err := name.NewRegistry(registry, name.StrictValidation); err != nil || registry != strings.ToLower(registry) {
			return nil, errors.New("registry: a mirror is given for what is no registry's name, as an image names it (docker.io)")
		}
		if dockerHub[registry] {
			registry = "docker.io"
		}
		u, err := url.Parse(mirror)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || !repositoryPath.MatchString(u.Path) {
			return nil, fmt.Errorf("registry: the mirror of %s is no URL of http or https, of a host and a path of a repository's characters alone", registry)
		}
		if _, twice := r.mirrors[registry]; twice {
			return nil, fmt.Errorf("registry: %s is given two mirrors", registry)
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
	ctx, cancel := context.WithTimeout(ctx, r.time())
	defer cancel()
	img, err := r.image(ctx, image, most)
	if err != nil {
		return Configuration{}, err
	}
	manifest, err := img.Manifest()
	if err != nil {
		return Configuration{}, said("reading the image's manifest", err)
	}
	if manifest.Config.Size > most {
		return Configuration{}, fmt.Errorf("registry: the image's configuration is said to be larger than the %d bytes that are read", most)
	}
	file, err := img.ConfigFile()
	if err != nil {
		return Configuration{}, said("reading the image's configuration", err)
	}
	environment := map[string]string{}
	for _, each := range file.Config.Env {
		key, value, _ := strings.Cut(each, "=")
		environment[key] = value
	}
	return Configuration{Entrypoint: file.Config.Entrypoint, Command: file.Config.Cmd, Environment: environment}, nil
}

// Holding says which of directories, absolute paths, the image holds
// anything beneath, as a container of it sees them: each layer laid over
// those before it, what a later one whites out gone, and a link on the
// way to the directory followed within the image. It is the index of the
// first that does, or -1 where none does. What it found is kept by the
// image's digest for the next asking.
func (r *Reader) Holding(ctx context.Context, image string, dirs []string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, r.time())
	defer cancel()
	img, err := r.image(ctx, image, mostLayers)
	if err != nil {
		return 0, err
	}
	digest, err := img.Digest()
	if err != nil {
		return 0, said("reading the image's manifest", err)
	}
	if at, known := r.known(digest.String(), dirs); known {
		return at, nil
	}
	manifest, err := img.Manifest()
	if err != nil {
		return 0, said("reading the image's manifest", err)
	}
	var stored int64
	for _, layer := range manifest.Layers {
		stored += layer.Size
	}
	if stored > mostLayers {
		return 0, fmt.Errorf("registry: the image's layers are said to be larger than the %d bytes that are read", int64(mostLayers))
	}
	layers, err := img.Layers()
	if err != nil {
		return 0, said("reading the image's layers", err)
	}
	t := tree{files: map[string]bool{}, links: map[string]string{}}
	left := int64(mostUnpacked)
	for _, layer := range layers {
		if err := t.lay(layer, &left); err != nil {
			return 0, err
		}
	}
	found := -1
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, dir := range dirs {
		holds := t.holds(dir)
		r.held[[2]string{digest.String(), dir}] = holds
		if holds && found < 0 {
			found = i
		}
	}
	return found, nil
}

// known is what Holding found of each directory of an image before,
// where it found each.
func (r *Reader) known(digest string, dirs []string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := -1
	for i, dir := range dirs {
		holds, ok := r.held[[2]string{digest, dir}]
		if !ok {
			return 0, false
		}
		if holds && found < 0 {
			found = i
		}
	}
	return found, true
}

func (r *Reader) time() time.Duration {
	if r.within > 0 {
		return r.within
	}
	return within
}

// image is an image as its mirror holds it, each answer read to at most
// a manifest's bytes, or a blob's to limit.
func (r *Reader) image(ctx context.Context, image string, limit int64) (v1.Image, error) {
	ref, mirror, err := r.located(image)
	if err != nil {
		return nil, err
	}
	base := r.base
	if base == nil {
		base = remote.DefaultTransport
	}
	img, err := remote.Image(ref, remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: runtime.GOARCH}),
		remote.WithTransport(guarded{base: base, mirror: mirror, blobs: limit}))
	if err != nil {
		return nil, said("reading the image's manifest", err)
	}
	return img, nil
}

// located is where an image is read from: its mirror, beneath the
// mirror's path, by its digest or its tag. An image of a registry no
// mirror is given for is refused, by the registry's name, which holds no
// credential.
func (r *Reader) located(image string) (name.Reference, *url.URL, error) {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return nil, nil, errors.New("registry: what is to be read is not an image's reference, as Docker reads one")
	}
	named = reference.TagNameOnly(named)
	registry, repository := reference.Domain(named), reference.Path(named)
	if dockerHub[registry] {
		registry = "docker.io"
	}
	mirror, ok := r.mirrors[registry]
	if !ok {
		return nil, nil, fmt.Errorf("registry: an image of %s is not read: an image is read from a mirror alone, and none is given for that registry", registry)
	}
	if prefix := strings.Trim(mirror.Path, "/"); prefix != "" {
		repository = prefix + "/" + repository
	}
	var options []name.Option
	if mirror.Scheme == "http" {
		options = append(options, name.Insecure)
	}
	at := mirror.Host + "/" + repository
	var ref name.Reference
	if digested, ok := named.(reference.Digested); ok {
		ref, err = name.NewDigest(at+"@"+digested.Digest().String(), options...)
	} else {
		ref, err = name.NewTag(at+":"+named.(reference.Tagged).Tag(), options...)
	}
	if err != nil {
		return nil, nil, errors.New("registry: the image is not named as its mirror holds one")
	}
	return ref, mirror, nil
}

// guarded asks what it is asked through base, nothing in the clear but
// the mirror given in the clear, and reads each answer to its bound: a
// blob's to blobs, anything else's to most, refusing one that says it is
// larger before reading it.
type guarded struct {
	base   http.RoundTripper
	mirror *url.URL
	blobs  int64
}

func (g guarded) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" && (request.URL.Scheme != g.mirror.Scheme || request.URL.Host != g.mirror.Host) {
		return nil, errClear
	}
	response, err := g.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	limit := int64(most)
	if strings.Contains(request.URL.Path, "/blobs/") && g.blobs > most {
		limit = g.blobs
	}
	if response.ContentLength > limit {
		response.Body.Close()
		return nil, errLarge
	}
	response.Body = &bounded{ReadCloser: response.Body, left: limit}
	return response, nil
}

// bounded is a body read to at most left bytes: a byte more is errLarge.
type bounded struct {
	io.ReadCloser
	left int64
}

func (b *bounded) Read(p []byte) (int, error) {
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return 0, errLarge
	}
	return n, err
}

// said is what failed, as this package says it: what a server answered
// is not repeated, nor where it was asked.
func said(what string, err error) error {
	var answered *transport.Error
	var reached *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("registry: %s: it took longer than it is given", what)
	case errors.Is(err, errLarge):
		return fmt.Errorf("registry: %s: %w", what, errLarge)
	case errors.Is(err, errClear):
		return fmt.Errorf("registry: %s: %w", what, errClear)
	case errors.As(err, &answered):
		return fmt.Errorf("registry: %s: the mirror answered %d", what, answered.StatusCode)
	case errors.As(err, &reached):
		return fmt.Errorf("registry: %s: the mirror could not be reached", what)
	}
	return fmt.Errorf("registry: %s failed", what)
}

// tree is what an image's layers hold, laid one over another: every
// path, and where each link leads.
type tree struct {
	files map[string]bool
	links map[string]string
}

// lay lays a layer over the tree: what it whites out goes, then what it
// holds is added, unpacking no more than left bytes.
func (t *tree) lay(layer v1.Layer, left *int64) error {
	unpacked, err := layer.Uncompressed()
	if err != nil {
		return said("reading the image's layers", err)
	}
	defer unpacked.Close()
	read := tar.NewReader(&counted{r: unpacked, left: left})
	added := map[string]*tar.Header{}
	var gone, emptied []string
	for {
		header, err := read.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return said("reading the image's layers", err)
		}
		at := path.Clean("/" + header.Name)
		dir, base := path.Split(at)
		switch {
		case base == ".wh..wh..opq":
			emptied = append(emptied, path.Clean(dir))
		case strings.HasPrefix(base, ".wh."):
			gone = append(gone, path.Join(dir, strings.TrimPrefix(base, ".wh.")))
		default:
			added[at] = header
		}
	}
	for _, dir := range emptied {
		t.drop(dir, false)
	}
	for _, at := range gone {
		t.drop(at, true)
	}
	for at, header := range added {
		t.files[at] = true
		delete(t.links, at)
		if header.Typeflag == tar.TypeSymlink {
			t.links[at] = header.Linkname
		}
	}
	return nil
}

// drop removes what is beneath a path, and the path itself where self.
func (t *tree) drop(at string, self bool) {
	for each := range t.files {
		if (self && each == at) || beneath(each, at) {
			delete(t.files, each)
			delete(t.links, each)
		}
	}
}

// holds is whether anything is beneath a directory, the links on the way
// to it followed.
func (t *tree) holds(dir string) bool {
	resolved := t.resolve(path.Clean(dir))
	for each := range t.files {
		if beneath(each, resolved) {
			return true
		}
	}
	return false
}

// resolve follows the links on the way to a path within the tree, as a
// container's are: a link's target is read from the directory it is in,
// and at most 40 are followed.
func (t *tree) resolve(at string) string {
	for range 40 {
		parts := strings.Split(strings.TrimPrefix(at, "/"), "/")
		followed := false
		for i := range parts {
			prefix := "/" + path.Join(parts[:i+1]...)
			target, ok := t.links[prefix]
			if !ok {
				continue
			}
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(prefix), target)
			}
			at = path.Clean("/" + path.Join(append([]string{target}, parts[i+1:]...)...))
			followed = true
			break
		}
		if !followed {
			break
		}
	}
	return at
}

// beneath is whether a path is strictly beneath a directory.
func beneath(at, dir string) bool {
	if dir == "/" {
		return at != "/"
	}
	return strings.HasPrefix(at, dir+"/")
}

// counted is what is unpacked, read to at most left bytes over every
// layer.
type counted struct {
	r    io.Reader
	left *int64
}

func (c *counted) Read(p []byte) (int, error) {
	if *c.left <= 0 {
		return 0, errLarge
	}
	if int64(len(p)) > *c.left {
		p = p[:*c.left]
	}
	n, err := c.r.Read(p)
	*c.left -= int64(n)
	return n, err
}
