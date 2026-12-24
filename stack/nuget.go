package stack

import (
	"errors"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A feed is a public URL passed as a container argument and written to
// a NuGet configuration file. Accept only literal DNS labels and path
// components, with no credentials, escapes, query or fragment.
var feedName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
var feedPath = regexp.MustCompile(`^/[a-zA-Z0-9._+/-]+$`)

func nugetHost(source string) (string, error) {
	if source == "" {
		return "", nil
	}
	invalid := errors.New("--nuget-source requires an HTTPS NuGet V3 index URL with a DNS name and a plain path, without credentials, query or fragment")
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || source != "https://"+u.Host+u.Path ||
		!feedPath.MatchString(u.Path) || path.Clean(u.Path) != u.Path {
		return "", invalid
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || !feedName.MatchString(host) || strings.HasSuffix(u.Host, ":") {
		return "", invalid
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", invalid
	}
	return net.JoinHostPort(host, strconv.Itoa(int(n))), nil
}

// The pool mounts these machine settings for fetch slots. A fresh SDK
// home supplies its own nuget.org source, so disable it by name and
// give the mirror a distinct key.
func (i Init) nuget() error {
	config := filepath.Join(i.State, "bb", "NuGet", "Config", "nuget.config")
	if i.NuGetSource == "" {
		// The settings are on the persistent volume. The worker and host
		// list come from the fresh container image on every up.
		if err := os.Remove(config); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	host, err := nugetHost(i.NuGetSource)
	if err != nil {
		return err
	}
	hosts := filepath.Join(i.Config, "egress-hosts")
	list, err := os.ReadFile(hosts)
	if err != nil {
		return err
	}
	if !slices.Contains(strings.Fields(string(list)), host) {
		if err := os.WriteFile(hosts, append(list, "\n"+host+"\n"...), 0o644); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		return err
	}
	settings := `<configuration>
  <packageSources>
    <add key="nuget-proxy" value="` + i.NuGetSource + `" protocolVersion="3" />
  </packageSources>
  <auditSources>
    <add key="nuget-proxy" value="` + i.NuGetSource + `" protocolVersion="3" />
  </auditSources>
  <disabledPackageSources>
    <add key="nuget.org" value="true" />
  </disabledPackageSources>
</configuration>
`
	return os.WriteFile(config, []byte(settings), 0o644)
}
