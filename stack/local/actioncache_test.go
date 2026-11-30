package local_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// cacheFiles are the files of the stack's image that say who reaches
// the grid's Action Cache: the asset service, the frontend every client
// asks, and the storage the workers write to.
const (
	assetsFile   = "image/rootfs/etc/frontseat/bb/assets.jsonnet"
	frontendFile = "image/rootfs/etc/frontseat/bb/frontend.jsonnet"
	storageFile  = "image/rootfs/etc/frontseat/bb/storage.jsonnet"
)

// listening is each address a Buildbarn file says a server listens at.
var listening = regexp.MustCompile(`listenAddresses:\s*\[([^\]]*)\]`)

// writersBesideTheWorkers returns how, reading each file through read,
// something other than a worker could write the Action Cache: the asset
// service keeping what it fetched there, which every client of it has it
// write; the frontend, which every client asks, letting a result be put;
// or the storage, which the workers write to, listening beyond the
// container's loopback. The asset service's cache is a store the service
// holds itself, of no storage another process reaches.
func writersBesideTheWorkers(read func(file string) ([]byte, error)) ([]string, error) {
	var out []string
	assets, err := read(assetsFile)
	if err != nil {
		return nil, err
	}
	if cache, found := braced(string(assets), "assetCache: {"); found && (strings.Contains(cache, "common.blobstore") || strings.Contains(cache, "grpc")) {
		out = append(out, assetsFile+" keeps the asset service's cache in the grid's storage, beside the workers' Action Cache")
	}
	frontend, err := read(frontendFile)
	if err != nil {
		return nil, err
	}
	block, found := braced(string(frontend), "actionCache: {")
	if !found || !strings.Contains(block, "putAuthorizer: { deny: {} }") {
		out = append(out, frontendFile+" lets a client put a result in the Action Cache")
	}
	storage, err := read(storageFile)
	if err != nil {
		return nil, err
	}
	for _, listed := range listening.FindAllStringSubmatch(string(storage), -1) {
		for _, address := range strings.Split(listed[1], ",") {
			if address = strings.Trim(strings.TrimSpace(address), `'"`); address != "" && !strings.HasPrefix(address, "127.0.0.1:") {
				out = append(out, storageFile+" listens at "+address+", beyond the container's loopback")
			}
		}
	}
	return out, nil
}

// braced is what the braces opened at the first of opening enclose, and
// whether there is one.
func braced(content, opening string) (string, bool) {
	at := strings.Index(content, opening)
	if at < 0 {
		return "", false
	}
	depth := 0
	for i := at + len(opening) - 1; i < len(content); i++ {
		switch content[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return content[at : i+1], true
			}
		}
	}
	return "", false
}

// Only a worker writes the grid's Action Cache: the asset service keeps
// what it fetched in a store of its own, the frontend lets no client put
// a result, and the storage the workers write to listens on the
// container's loopback alone, which nothing outside the container
// reaches.
func TestOnlyAWorkerWritesTheActionCache(t *testing.T) {
	wrong, err := writersBesideTheWorkers(ofTheStack)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrong) > 0 {
		t.Errorf("the Action Cache is written beside the workers: %s", strings.Join(wrong, "; "))
	}
	// The controls: each way found where it is written.
	for file, from := range map[string][2]string{
		assetsFile:   {"assetCache: {", "assetCache: { actionCache: common.blobstore.actionCache }, unused: {"},
		frontendFile: {"putAuthorizer: { deny: {} }", "putAuthorizer: { allow: {} }"},
		storageFile:  {"'127.0.0.1:8981'", "':8981'"},
	} {
		changed, err := writersBesideTheWorkers(func(name string) ([]byte, error) {
			content, err := ofTheStack(name)
			if name == file {
				if !strings.Contains(string(content), from[0]) {
					t.Fatalf("%s does not say %q, which the control changes", name, from[0])
				}
				content = []byte(strings.Replace(string(content), from[0], from[1], 1))
			}
			return content, err
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(changed, func(said string) bool { return strings.HasPrefix(said, file) }) {
			t.Errorf("%s written otherwise was not found: %v", file, changed)
		}
	}
}
