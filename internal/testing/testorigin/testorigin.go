// Package testorigin gives a test an origin of downloads of its own that
// counts what it is asked: what witnesses that a download is fetched once
// for every repository and daemon of the grid. A daemon is told to rewrite
// a public site's addresses to it (Rewrites); the grid's asset service then
// fetches from it, and every fetch is counted (Asked). It serves the
// files in testdata alone, byte for byte as their site serves them, so a
// fetch of one reaches nothing beyond this machine: the crates crates.io
// serves (Crates), and the archives of a release GitHub serves (Releases),
// mojo-io's among them, which a plugin's spec fetches before it is
// published.
package testorigin

import (
	"context"
	"embed"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testlisten"
)

//go:embed testdata/*.crate testdata/*.tar.gz
var served embed.FS

// Origin is an origin of downloads a test started.
type Origin struct {
	mu    sync.Mutex
	asked map[string]int
	port  int
	site  site
}

// site is a public site an origin stands in for: what of its addresses
// are rewritten to the origin (from, to), what the origin then serves
// (path, whose two groups name a download), and the file of testdata
// that is.
type site struct {
	from, to string
	path     *regexp.Regexp
	file     func(first, second string) string
}

// crates is crates.io's downloads: a crate, by its name and version.
var crates = site{
	from: `^https://static\.crates\.io/crates/([A-Za-z0-9_-]+)/([0-9A-Za-z.+-]+)/download$`,
	to:   "/crates/$1/$2/download",
	path: regexp.MustCompile(`^/crates/([A-Za-z0-9_-]+)/([0-9A-Za-z.+-]+)/download$`),
	file: func(name, version string) string { return name + "-" + version + ".crate" },
}

// releases is the archives of GitHub's releases: an asset, by the tag
// it is of and its name.
var releases = site{
	from: `^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/releases/download/([A-Za-z0-9_.+-]+)/([A-Za-z0-9_.+-]+\.tar\.gz)$`,
	to:   "/releases/$1/$2",
	path: regexp.MustCompile(`^/releases/([A-Za-z0-9_.+-]+)/([A-Za-z0-9_.+-]+\.tar\.gz)$`),
	file: func(_, asset string) string { return asset },
}

// Crates starts an origin of the crates in testdata, on a port of this
// machine that is the test's own (testlisten.Own), since the grid's
// asset service reaches it from a container and what it asks is
// counted, and stops it when the test ends, once it has stopped serving.
func Crates(t testing.TB) *Origin {
	t.Helper()
	return start(t, crates)
}

// Releases starts an origin of the release archives in testdata, as
// Crates starts one of crates.
func Releases(t testing.TB) *Origin {
	t.Helper()
	return start(t, releases)
}

func start(t testing.TB, site site) *Origin {
	t.Helper()
	listener, err := testlisten.Own("tcp")
	if err != nil {
		t.Fatal(err)
	}
	o := &Origin{asked: map[string]int{}, port: listener.Addr().(*net.TCPAddr).Port, site: site}
	server := &http.Server{Handler: http.HandlerFunc(o.serve)}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		// What is answering is let finish, so that nothing counts a
		// download once the test has ended.
		ending, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ending)
		_ = server.Close()
		<-served
	})
	return o
}

// serve answers a download, and counts it, whether it holds the file or
// not.
func (o *Origin) serve(w http.ResponseWriter, r *http.Request) {
	found := o.site.path.FindStringSubmatch(r.URL.Path)
	if found == nil {
		http.NotFound(w, r)
		return
	}
	first, second := found[1], found[2]
	o.mu.Lock()
	o.asked[first+"@"+second]++
	o.mu.Unlock()
	content, err := served.ReadFile("testdata/" + o.site.file(first, second))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	_, _ = w.Write(content)
}

// Asked is how many times a download was asked of the origin: a crate's
// by its name and version, a release's archive by its tag and name.
func (o *Origin) Asked(first, second string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.asked[first+"@"+second]
}

// Rewrites are what a daemon is told to fetch the site's downloads from
// this origin by (its settings' grid.rewrites), as the grid's asset service
// reaches this machine.
func (o *Origin) Rewrites() map[string]string {
	at := "http://host.docker.internal:" + strconv.Itoa(o.port)
	return map[string]string{o.site.from: at + o.site.to}
}
