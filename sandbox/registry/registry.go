// Package registry reads what an image holds from a mirror of the
// registry it is named by, where no container runtime is there to be
// asked (image.Started), as under a gateway over Kubernetes: what it is
// started with and the volumes it declares (Started), and what it holds
// beneath a directory (Holding).
//
// It reads from the mirror given for an image's registry and from
// nowhere else: an image of any other registry is refused by name before
// anything is asked, and no request reaches another host than the
// mirror's, whatever a manifest (a layer's urls), a redirect or a token's
// realm names, so that what a client of the grid names is no address the
// runner asks. The mirror is asked as it was given, over https or in the
// clear. What it reads is bounded, and given a time; a layer is read
// whole, so that its digest is checked. A failure says what failed, and
// never what a server answered, nor the image or the mirror's address:
// either may hold a credential.
package registry

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/klauspost/compress/zstd"
)

const (
	// most is the most bytes a manifest, an index or a configuration
	// is read to.
	most = 4 << 20
	// mostLayers is the most bytes an image's layers are, as stored, for
	// Holding to read them, mostUnpacked the most they unpack to, and
	// mostEntries the most entries they hold.
	mostLayers   = 2 << 30
	mostUnpacked = 8 << 30
	mostEntries  = 1 << 20
	// within is how long one reading is given, as the container
	// runtime is given for one answer (image.Started).
	within = 3 * time.Minute
	// remembered is how many images Holding keeps what it found of.
	remembered = 64
)

// dockerHub are the names Docker Hub is reached by besides the one an
// image is named by, docker.io.
var dockerHub = map[string]bool{"index.docker.io": true, "registry-1.docker.io": true}

// repositoryPath is a path a mirror holds a registry's repositories
// beneath: components as a repository's are written.
var repositoryPath = regexp.MustCompile(`^(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)*/?$`)

// ErrRefused is what a reading is refused with that asking again would
// not mend: an image of a registry no mirror is given for, one that
// cannot be named so, one larger than is read or holding more entries, a
// request to another host than the mirror's, or what the mirror refused.
// A failure that is not it, as a mirror not reached or a reading out of
// time, may be mended.
var ErrRefused = errors.New("refused")

var (
	errLarge   = fmt.Errorf("its answer is larger than is read: %w", ErrRefused)
	errForeign = fmt.Errorf("a request to another host than the mirror's is not sent: %w", ErrRefused)
	errEntries = fmt.Errorf("the image's layers hold more entries than are read: %w", ErrRefused)
)

// Configuration is what an image's own configuration says it is started
// with.
type Configuration struct {
	// Entrypoint is what runs, and Command what it is given where a
	// sandbox names no arguments of its own.
	Entrypoint, Command []string
	// Environment is what the image sets.
	Environment map[string]string
	// Volumes are the paths the configuration declares a volume at, as
	// it writes them, in order; none where it declares none. A
	// container runtime makes a directory of its own at each that no
	// mount of its sandbox covers.
	Volumes []string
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
	// entries is the most entries an image's layers are read to hold;
	// zero for mostEntries.
	entries int64

	mu sync.Mutex
	// held is what Holding found of each directory of an image, by its
	// digest, for the images last asked after (order, the latest first).
	held  map[string]*list.Element
	order *list.List
}

// found is what Holding found of an image's directories.
type found struct {
	digest string
	dirs   map[string]Held
}

// Held is what an image holds beneath a directory, as a container of it
// sees it.
type Held struct {
	// Content is whether anything beneath it is no directory: a file, a
	// link or any other entry.
	Content bool
	// Directories are, where it holds directories alone, each of them,
	// as a clean path from it, every directory before those beneath it;
	// none where it holds content.
	Directories []string
}

// New is a reader of an image of each registry mirrors names from its
// mirror, a URL of http or https of a host and, where it has one, the
// path the mirror holds that registry's repositories beneath
// (docker.io=https://mirror.example/dockerhub). Docker Hub is docker.io,
// whichever of its names it is given by. A mirror refused is not
// repeated.
func New(mirrors map[string]string) (*Reader, error) {
	r := &Reader{mirrors: map[string]*url.URL{}, held: map[string]*list.Element{}, order: list.New()}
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
		return Configuration{}, fmt.Errorf("registry: the image's configuration is said to be larger than the %d bytes that are read: %w", most, ErrRefused)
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
	return Configuration{Entrypoint: file.Config.Entrypoint, Command: file.Config.Cmd, Environment: environment, Volumes: slices.Sorted(maps.Keys(file.Config.Volumes))}, nil
}

// Holding says what an image holds beneath each of directories, absolute
// paths, as a container of it sees them: each layer laid over those
// before it, what a later one whites out gone, and a link on the way to
// a path followed within the image. What it found is kept by the image's
// digest, for the images last asked after.
func (r *Reader) Holding(ctx context.Context, image string, dirs []string) ([]Held, error) {
	ctx, cancel := context.WithTimeout(ctx, r.time())
	defer cancel()
	img, err := r.image(ctx, image, mostLayers)
	if err != nil {
		return nil, err
	}
	digest, err := img.Digest()
	if err != nil {
		return nil, said("reading the image's manifest", err)
	}
	if held, known := r.known(digest.String(), dirs); known {
		return held, nil
	}
	manifest, err := img.Manifest()
	if err != nil {
		return nil, said("reading the image's manifest", err)
	}
	var stored int64
	for _, layer := range manifest.Layers {
		stored += layer.Size
	}
	if stored > mostLayers {
		return nil, fmt.Errorf("registry: the image's layers are said to be larger than the %d bytes that are read: %w", int64(mostLayers), ErrRefused)
	}
	layers, err := img.Layers()
	if err != nil {
		return nil, said("reading the image's layers", err)
	}
	entries := r.entries
	if entries <= 0 {
		entries = mostEntries
	}
	t := &tree{root: &node{children: map[string]*node{}}, unpacked: mostUnpacked, entries: entries}
	for _, layer := range layers {
		if err := t.lay(ctx, layer); err != nil {
			return nil, err
		}
	}
	beneath := map[string]Held{}
	for _, dir := range dirs {
		beneath[dir] = t.beneath(dir)
	}
	r.remember(digest.String(), beneath)
	held, _ := answer(beneath, dirs)
	return held, nil
}

// known is what Holding found of each directory of an image before,
// where it found each.
func (r *Reader) known(digest string, dirs []string) ([]Held, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	element, ok := r.held[digest]
	if !ok {
		return nil, false
	}
	r.order.MoveToFront(element)
	return answer(element.Value.(*found).dirs, dirs)
}

// answer is what was found of each of dirs, each its own copy, where
// each was found.
func answer(found map[string]Held, dirs []string) ([]Held, bool) {
	held := make([]Held, len(dirs))
	for i, dir := range dirs {
		each, ok := found[dir]
		if !ok {
			return nil, false
		}
		held[i] = Held{Content: each.Content, Directories: slices.Clone(each.Directories)}
	}
	return held, true
}

// remember keeps what Holding found of an image, forgetting the image
// asked after longest ago beyond so many.
func (r *Reader) remember(digest string, beneath map[string]Held) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if element, ok := r.held[digest]; ok {
		maps.Copy(element.Value.(*found).dirs, beneath)
		r.order.MoveToFront(element)
		return
	}
	r.held[digest] = r.order.PushFront(&found{digest: digest, dirs: beneath})
	for r.order.Len() > remembered {
		oldest := r.order.Back()
		r.order.Remove(oldest)
		delete(r.held, oldest.Value.(*found).digest)
	}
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
		return nil, nil, fmt.Errorf("registry: what is to be read is not an image's reference, as Docker reads one: %w", ErrRefused)
	}
	named = reference.TagNameOnly(named)
	registry, repository := reference.Domain(named), reference.Path(named)
	if dockerHub[registry] {
		registry = "docker.io"
	}
	mirror, ok := r.mirrors[registry]
	if !ok {
		return nil, nil, fmt.Errorf("registry: an image of %s is not read: an image is read from a mirror alone, and none is given for that registry: %w", registry, ErrRefused)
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
		return nil, nil, fmt.Errorf("registry: the image is not named as its mirror holds one: %w", ErrRefused)
	}
	return ref, mirror, nil
}

// guarded asks the mirror alone, as it was given: a request to another
// host is refused, whatever named it, and one to the mirror's host is
// sent over the mirror's scheme, which the registry's client takes to be
// http for a host of a private network given over https. Each answer is
// read to its bound: a blob's to blobs, anything else's to most, one that
// says it is larger refused before it is read.
type guarded struct {
	base   http.RoundTripper
	mirror *url.URL
	blobs  int64
}

func (g guarded) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != g.mirror.Host {
		return nil, errForeign
	}
	if request.URL.Scheme != g.mirror.Scheme {
		request = request.Clone(request.Context())
		request.URL.Scheme = g.mirror.Scheme
	}
	response, err := g.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	limit := int64(most)
	if blob(request.URL.Path) && g.blobs > most {
		limit = g.blobs
	}
	if response.ContentLength > limit {
		response.Body.Close()
		return nil, errLarge
	}
	response.Body = &bounded{ReadCloser: response.Body, left: limit}
	return response, nil
}

// blob is whether a registry's path names a blob: …/blobs/<digest>.
func blob(at string) bool {
	segments := strings.Split(strings.TrimSuffix(at, "/"), "/")
	return len(segments) >= 2 && segments[len(segments)-2] == "blobs"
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
// is not repeated, nor where it was asked. What asking again would not
// mend is ErrRefused.
func said(what string, err error) error {
	var answered *transport.Error
	var reached *net.OpError
	switch {
	case errors.Is(err, ErrRefused):
		return fmt.Errorf("registry: %s: %w", what, refusal(err))
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("registry: %s: it took longer than it is given", what)
	case errors.As(err, &answered) && answered.StatusCode >= 400 && answered.StatusCode < 500 && answered.StatusCode != http.StatusTooManyRequests:
		return fmt.Errorf("registry: %s: the mirror answered %d: %w", what, answered.StatusCode, ErrRefused)
	case errors.As(err, &answered):
		return fmt.Errorf("registry: %s: the mirror answered %d", what, answered.StatusCode)
	case errors.As(err, &reached):
		return fmt.Errorf("registry: %s: the mirror could not be reached", what)
	}
	return fmt.Errorf("registry: %s failed", what)
}

// refusal is which of this package's refusals an error is.
func refusal(err error) error {
	for _, each := range []error{errLarge, errForeign, errEntries} {
		if errors.Is(err, each) {
			return each
		}
	}
	return ErrRefused
}

// node is a path of an image's tree: a directory and what it holds, or a
// link and where it leads, or a file.
type node struct {
	children map[string]*node
	link     string
	isLink   bool
}

// tree is what an image's layers hold, laid one over another, and what
// is left to read of them.
type tree struct {
	root              *node
	unpacked, entries int64
}

// added is an entry a layer adds: where, and whether it is a directory or
// a link and where that leads.
type added struct {
	at        string
	directory bool
	link      string
	isLink    bool
}

// lay lays a layer over the tree: what it whites out goes, then what it
// holds is added, each where its directory is once the links on the way
// are followed. The layer is read whole, as it is stored, so that the
// registry's client checks its digest; between two of its entries the
// time given is looked at.
func (t *tree) lay(ctx context.Context, layer v1.Layer) error {
	stored, err := layer.Compressed()
	if err != nil {
		return said("reading the image's layers", err)
	}
	defer stored.Close()
	buffered := bufio.NewReader(stored)
	unpacked, err := unpack(buffered)
	if err != nil {
		return said("reading the image's layers", err)
	}
	defer unpacked.Close()
	read := tar.NewReader(&counted{r: unpacked, left: &t.unpacked})
	var adds []added
	var gone, emptied []string
	for {
		if err := ctx.Err(); err != nil {
			return said("reading the image's layers", err)
		}
		header, err := read.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return said("reading the image's layers", err)
		}
		if t.entries--; t.entries < 0 {
			return said("reading the image's layers", errEntries)
		}
		at := path.Clean("/" + header.Name)
		dir, base := path.Split(at)
		switch {
		case base == ".wh..wh..opq":
			emptied = append(emptied, path.Clean(dir))
		case strings.HasPrefix(base, ".wh."):
			gone = append(gone, path.Join(dir, strings.TrimPrefix(base, ".wh.")))
		default:
			adds = append(adds, added{at: at, directory: header.Typeflag == tar.TypeDir, isLink: header.Typeflag == tar.TypeSymlink, link: header.Linkname})
		}
	}
	// What follows the archive is read to the end of what is stored,
	// whose digest is checked there.
	if _, err := io.Copy(io.Discard, unpacked); err != nil {
		return said("reading the image's layers", err)
	}
	if _, err := io.Copy(io.Discard, buffered); err != nil {
		return said("reading the image's layers", err)
	}
	t.apply(emptied, gone, adds)
	return nil
}

// apply lays what one layer holds over the tree: the directories it
// empties, then what it whites out, then what it adds. Each removal is of
// the one node it names, in time of the path to it.
func (t *tree) apply(emptied, gone []string, adds []added) {
	for _, dir := range emptied {
		if n := t.find(dir); n != nil && n.children != nil {
			clear(n.children)
		}
	}
	for _, at := range gone {
		if parent := t.find(path.Dir(at)); parent != nil && parent.children != nil {
			delete(parent.children, path.Base(at))
		}
	}
	for _, each := range adds {
		t.add(each)
	}
}

// unpack is what a layer stored gzipped, zstd-compressed or as it is
// holds, to be closed once read.
func unpack(stored *bufio.Reader) (io.ReadCloser, error) {
	magic, _ := stored.Peek(4)
	switch {
	case len(magic) >= 2 && magic[0] == 0x1f && magic[1] == 0x8b:
		return gzip.NewReader(stored)
	case len(magic) == 4 && magic[0] == 0x28 && magic[1] == 0xb5 && magic[2] == 0x2f && magic[3] == 0xfd:
		decoder, err := zstd.NewReader(stored, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		return decoder.IOReadCloser(), nil
	}
	return io.NopCloser(stored), nil
}

// walk is the node of a directory of the tree, the links on the way to it
// followed, made where it is not there where make; nil where it is not
// there, or is no directory, and is not made, or where more than 40
// links are followed.
func (t *tree) walk(at string, make bool) *node {
	parts := components(at)
	n, walked := t.root, []string(nil)
	for hops := 0; len(parts) > 0; {
		part := parts[0]
		parts = parts[1:]
		next, ok := n.children[part]
		if ok && next.isLink {
			if hops++; hops > 40 {
				return nil
			}
			// A link's target is read from the directory it is in: the
			// walk starts again from the root, along it.
			target := next.link
			if !path.IsAbs(target) {
				target = path.Join("/"+path.Join(walked...), target)
			}
			parts = append(components(target), parts...)
			n, walked = t.root, nil
			continue
		}
		if !ok || next.children == nil {
			if !make {
				return nil
			}
			next = &node{children: map[string]*node{}}
			n.children[part] = next
		}
		n, walked = next, append(walked, part)
	}
	return n
}

// components are the names of a path from the root, none of them . or ..
// once it is cleaned from the root.
func components(at string) []string {
	cleaned := strings.Trim(path.Clean("/"+at), "/")
	if cleaned == "" {
		return nil
	}
	return strings.Split(cleaned, "/")
}

// find is the node of a directory, the links on the way followed, or nil.
func (t *tree) find(at string) *node { return t.walk(at, false) }

// add puts an entry where its directory is, the links on the way to it
// followed, in place of what was there: a directory laid over one keeps
// what that held.
func (t *tree) add(each added) {
	if each.at == "/" {
		return
	}
	parent := t.walk(path.Dir(each.at), true)
	if parent == nil {
		return
	}
	base := path.Base(each.at)
	if each.directory {
		if old, ok := parent.children[base]; ok && old.children != nil {
			return
		}
		parent.children[base] = &node{children: map[string]*node{}}
		return
	}
	parent.children[base] = &node{isLink: each.isLink, link: each.link}
}

// beneath is what is beneath a directory, the links on the way to it
// followed: content where anything beneath it is no directory, and
// otherwise every directory beneath it, in order of their names, each
// before those it holds.
func (t *tree) beneath(dir string) Held {
	var held Held
	var walk func(n *node, at string) bool
	walk = func(n *node, at string) bool {
		for _, name := range slices.Sorted(maps.Keys(n.children)) {
			child := n.children[name]
			if child.children == nil {
				return false
			}
			held.Directories = append(held.Directories, path.Join(at, name))
			if !walk(child, path.Join(at, name)) {
				return false
			}
		}
		return true
	}
	if n := t.find(path.Clean(dir)); n != nil && !walk(n, "") {
		return Held{Content: true}
	}
	return held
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
