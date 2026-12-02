package local_test

import (
	"slices"
	"strings"
	"testing"
)

// registries are the hosts each public container registry a base image
// is pulled from serves its manifests and blobs from, as each was seen
// to from here: a pull reaches each, so the stack's egress slots let it.
var registries = map[string][]string{
	"Docker Hub": {"index.docker.io", "auth.docker.io", "production.cloudfront.docker.com", "production.cloudflare.docker.com"},
	"ghcr.io":    {"ghcr.io", "pkg-containers.githubusercontent.com"},
	"quay.io":    {"quay.io", "cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io"},
	"cgr.dev":    {"cgr.dev", "9236a389bd48b984df91adc1bc924620.r2.cloudflarestorage.com"},
	"gcr.io":     {"gcr.io"},
}

// unreached returns each registry host the egress hosts file does not
// let a slot reach, at 443.
func unreached(egress string) []string {
	listed := strings.Fields(egress)
	var out []string
	for _, hosts := range registries {
		for _, host := range hosts {
			if !slices.Contains(listed, host+":443") {
				out = append(out, host)
			}
		}
	}
	slices.Sort(out)
	return out
}

// The stack's egress hosts list every host each public container
// registry in registries was seen to serve a pull from. That a registry
// still serves from them is held by nothing here: no registry is pulled
// from, and one may move its storage.
func TestTheEgressHostsListTheHostsEachRegistryWasSeenToServeFrom(t *testing.T) {
	content, err := ofTheStack("image/rootfs/etc/frontseat/egress-hosts")
	if err != nil {
		t.Fatal(err)
	}
	if missing := unreached(string(content)); len(missing) > 0 {
		t.Errorf("the egress slots do not reach %v", missing)
	}
	// The control: a host taken out is found.
	without := strings.ReplaceAll(string(content), "cdn02.quay.io:443\n", "")
	if missing := unreached(without); !slices.Equal(missing, []string{"cdn02.quay.io"}) {
		t.Errorf("a host taken out was found as %v, want cdn02.quay.io", missing)
	}
}
