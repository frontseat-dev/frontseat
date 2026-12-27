package download

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// ArchiveStore stores verified files in the execution CAS. The private
// embedded cache also remembers the mapping across daemon restarts.
type ArchiveStore interface {
	LookupArchive(context.Context, string) (execution.Digest, error)
	StoreArchive(context.Context, string, string, execution.Digest) error
}

type direct struct {
	store ArchiveStore
	http  http.Client
	slots chan struct{}
}

// Direct handles public npm archives when there is no Remote Asset service.
// Never turn a plugin-supplied address into an arbitrary daemon request.
func Direct(store ArchiveStore, rewrites []Rewrite) (*Client, error) {
	compiled, err := rules(rewrites)
	if err != nil {
		return nil, err
	}
	open, shut := context.WithCancel(context.Background())
	return &Client{rewrites: compiled, open: open, shut: shut, direct: &direct{store: store, slots: make(chan struct{}, 16), http: http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}}, nil
}

func (d *direct) fetch(ctx context.Context, url, integrity string) (execution.Digest, error) {
	var zero execution.Digest
	if !strings.HasPrefix(url, "https://registry.npmjs.org/") || !strings.HasSuffix(url, ".tgz") || !strings.Contains(url, "/-/") || strings.ContainsAny(url, "%?#\\") || !strings.HasPrefix(integrity, "sha512-") {
		return zero, fmt.Errorf("only locked public npm tarballs can be downloaded without grid.assets")
	}
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	case <-ctx.Done():
		return zero, ctx.Err()
	}
	if held, err := d.store.LookupArchive(ctx, integrity); err != nil || held.Hash != "" {
		return held, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return zero, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := d.http.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return zero, fmt.Errorf("npm registry returned HTTP %d", resp.StatusCode)
	}
	file, err := os.CreateTemp("", "frontseat-archive-")
	if err != nil {
		return zero, err
	}
	defer os.Remove(file.Name())
	lock, cas := sha512.New(), sha256.New()
	// Stream through both checksums and bound scratch use on a bad response.
	const limit = 1 << 30
	n, err := io.Copy(io.MultiWriter(file, lock, cas), io.LimitReader(resp.Body, limit+1))
	closeErr := file.Close()
	if err != nil {
		return zero, err
	}
	if closeErr != nil {
		return zero, closeErr
	}
	if n > limit {
		return zero, fmt.Errorf("npm archive exceeds 1 GiB")
	}
	if "sha512-"+base64.StdEncoding.EncodeToString(lock.Sum(nil)) != integrity {
		return zero, fmt.Errorf("%w: locked npm archive failed SHA-512 verification", ErrIntegrity)
	}
	got := execution.Digest{Hash: hex.EncodeToString(cas.Sum(nil)), Size: n}
	if err := d.store.StoreArchive(ctx, integrity, file.Name(), got); err != nil {
		return zero, err
	}
	return got, nil
}
