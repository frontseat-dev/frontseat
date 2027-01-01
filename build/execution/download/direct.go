package download

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/frontseat-dev/frontseat/build/execution"
)

type direct struct {
	grid     execution.Executor
	platform map[string]string
	slots    chan struct{}
}

// Direct uses the grid's ordinary exact action cache when it has no
// Remote Asset service. The worker sees only the chosen registry and
// the lock entry. Its command is independent of the consuming project.
func Direct(grid execution.Executor, platform map[string]string, config Config) (*Client, error) {
	compiled, err := rules(config.Rewrites)
	if err != nil {
		return nil, err
	}
	for _, rule := range compiled {
		if !validMirror(rule.to) {
			return nil, fmt.Errorf("invalid download mirror: use a fixed HTTP(S) host and a plain path")
		}
	}
	network := execution.Reaching(platform)
	delete(network, execution.ObserveProperty)
	delete(network, execution.FixedRootProperty)
	open, shut := context.WithCancel(context.Background())
	return &Client{rewrites: compiled, open: open, shut: shut, access: config.Access,
		direct: &direct{grid: grid, platform: network, slots: make(chan struct{}, 16)}}, nil
}

// Public origins are restricted even on a trusted embedded worker. Other
// origins require the grid's asset service. A mirror can only replace
// a supported URL.
var (
	npmArchive     = regexp.MustCompile(`^https://registry[.]npmjs[.]org/(@[A-Za-z0-9_~+-][A-Za-z0-9_.~+-]*/)?[A-Za-z0-9_~+-][A-Za-z0-9_.~+-]*/-/[A-Za-z0-9_~+-][A-Za-z0-9_.~+-]*[.]tgz$`)
	crateArchive   = regexp.MustCompile(`^https://static[.]crates[.]io/crates/[A-Za-z0-9_][A-Za-z0-9_-]*/[0-9]+[.][0-9]+[.][0-9]+(-[0-9A-Za-z-]+([.][0-9A-Za-z-]+)*)?([+][0-9A-Za-z-]+([.][0-9A-Za-z-]+)*)?/download$`)
	releaseArchive = regexp.MustCompile(`^https://github[.]com/frontseat-dev/frontseat-maven/releases/download/v[0-9.]+/mojo-io-[0-9.]+[.]tar[.]gz$`)
)

// The operator owns the authority. Captures can only fill in path
// components. Check both the template and the expansion, since a pattern
// can match only part of the original URL.
var mirrorHost = regexp.MustCompile(`^[A-Za-z0-9-]+([.][A-Za-z0-9-]+)*$`)
var mirrorPath = regexp.MustCompile(`^/[a-zA-Z0-9$_.@+~{}/-]*$`)

func validMirror(route string) bool {
	u, err := url.Parse(route)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.ContainsAny(route, "%?#\\") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Is6() != strings.HasPrefix(u.Host, "[") {
			return false
		}
	} else {
		// curl also recognises historical numeric IPv4 spellings.
		tail := host[strings.LastIndexByte(host, '.')+1:]
		if strings.HasPrefix(u.Host, "[") || !mirrorHost.MatchString(host) || tail[0] >= '0' && tail[0] <= '9' {
			return false
		}
	}
	return mirrorPath.MatchString(u.Path) && (path.Clean(u.Path) == u.Path || path.Clean(u.Path)+"/" == u.Path)
}

// Check the declaration before sharing a result by its effective URL.
func allowed(original, route, integrity string) error {
	if integrity == "" {
		return fmt.Errorf("a download without a whole-file checksum requires grid.assets")
	}
	switch {
	case strings.HasPrefix(integrity, "sha512-") && npmArchive.MatchString(original):
	case named.MatchString(integrity) && (crateArchive.MatchString(original) || releaseArchive.MatchString(original)):
	default:
		return fmt.Errorf("unsupported download origin or checksum: configure grid.assets")
	}
	if original != route && !validMirror(route) {
		return fmt.Errorf("invalid download mirror: expected a plain HTTP(S) archive URL")
	}
	return nil
}

func (d *direct) fetch(ctx context.Context, original, route, integrity string) (execution.Digest, error) {
	var zero execution.Digest
	algorithm, expected := "256", integrity
	if encoded, ok := strings.CutPrefix(integrity, "sha512-"); ok {
		// Client.ask has validated the SRI and its length.
		raw, _ := base64.StdEncoding.DecodeString(encoded)
		algorithm, expected = "512", hex.EncodeToString(raw)
	}
	redirect := "none"
	if original == route && releaseArchive.MatchString(route) {
		redirect = "github"
	}
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	case <-ctx.Done():
		return zero, ctx.Err()
	}
	result, err := d.grid.Execute(ctx, execution.Action{
		Label: "download " + site(original), Platform: d.platform,
		Arguments:   []string{"/bin/sh", "-c", verify, "sh", route, algorithm, expected, redirect},
		Environment: map[string]string{"PATH": "/usr/bin:/bin"},
		Outputs:     []string{"archive"},
	})
	if err != nil {
		return zero, err
	}
	if result.ExitCode == 42 {
		return zero, fmt.Errorf("%s: %w: archive differs from lockfile checksum", site(original), ErrIntegrity)
	}
	if result.ExitCode != 0 {
		return zero, fmt.Errorf("%s: worker download failed (exit %d): %s", site(original), result.ExitCode, strings.TrimSpace(string(result.Stderr)))
	}
	file := result.Outputs["archive"]
	if file.Directory || file.Executable || !file.Digest.Valid() || file.Digest.Size < 0 || file.Digest.Size > 1<<30 {
		return zero, fmt.Errorf("%s: worker did not return a valid archive", site(original))
	}
	if algorithm == "256" && file.Digest.Hash != expected {
		return zero, fmt.Errorf("%s: %w: cached archive differs from lockfile checksum", site(original), ErrIntegrity)
	}
	return file.Digest, nil
}

// Only the verified file is a declared output. Do not follow a registry
// redirect or consult user configuration. GitHub releases have one
// signed redirect, used inside the worker and never printed.
const verify = `set -eu
# Bound chunked transfers on curl versions that trust Content-Length.
ulimit -f 2097152
get() {
  curl -q --silent --globoff --max-time 300 --max-filesize 1073741824 --proto '=http,https' \
    --write-out '%{http_code} %{redirect_url}' --output partial -- "$1" || { echo 'registry request failed' >&2; exit 1; }
}
reply=$(get "$1")
if [ "$4" = github ]; then
  case "$reply" in
    "302 https://release-assets.githubusercontent.com/"*) reply=$(get "${reply#* }");;
  esac
fi
code=${reply%% *}
[ "$code" = 200 ] || { echo "registry returned HTTP $code" >&2; exit 1; }
[ "$(wc -c < partial)" -le 1073741824 ] || { echo 'archive exceeds 1 GiB' >&2; exit 1; }
if command -v "sha$2sum" >/dev/null; then
  sum=$("sha$2sum" partial)
else
  sum=$(shasum -a "$2" partial)
fi
[ "${sum%% *}" = "$3" ] || exit 42
mv partial archive`
