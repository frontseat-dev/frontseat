package stack

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testFeed = "https://packages.example.org:8443/nuget/public/v3/index.json"

func TestNuGetSourceReachesOnlyTheStackItWasRequestedFor(t *testing.T) {
	r, s, _ := stackOf(t, "")
	s.NuGetSource = testFeed
	if err := s.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.ran[len(r.ran)-3:], []string{"--nuget-source", testFeed, "/init"}) {
		t.Fatalf("stack arguments %q", r.ran)
	}
	i, _ := initIn(t, "cpu memory")
	i.Config = t.TempDir()
	hostFile := filepath.Join(i.Config, "egress-hosts")
	if err := os.WriteFile(hostFile, []byte("api.nuget.org:443\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	i.NuGetSource = testFeed
	if err := i.Run([]string{"/init"}); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(i.State, "bb/NuGet/Config/nuget.config")
	content := read(t, cfg)
	if !strings.Contains(content, testFeed) || !strings.Contains(content, `key="nuget.org" value="true"`) {
		t.Fatalf("NuGet configuration %s", content)
	}
	var cfgXML struct {
		Audit []struct {
			Key      string `xml:"key,attr"`
			Value    string `xml:"value,attr"`
			Protocol string `xml:"protocolVersion,attr"`
		} `xml:"auditSources>add"`
	}
	if err := xml.Unmarshal([]byte(content), &cfgXML); err != nil {
		t.Fatal(err)
	}
	if len(cfgXML.Audit) != 1 || cfgXML.Audit[0].Key != "nuget-proxy" || cfgXML.Audit[0].Value != testFeed || cfgXML.Audit[0].Protocol != "3" {
		t.Fatalf("unexpected audit sources: %+v", cfgXML.Audit)
	}
	if got := read(t, hostFile); strings.Count(got, "packages.example.org:8443") != 1 || !strings.Contains(got, "api.nuget.org:443") {
		t.Fatalf("egress hosts %q", got)
	}
	next, _ := initIn(t, "cpu memory")
	next.State = i.State
	if err := next.Run([]string{"/init"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatalf("settings survived on the volume: %v", err)
	}
}

func TestInvalidNuGetSourceLeavesRunningStackAlone(t *testing.T) {
	for _, source := range []string{
		"http://feed.example/index.json", "https://user:secret@feed.example/index.json",
		"https://feed.example/index.json?token=secret", "https://feed.example/index.json#secret",
		"https://feed.example:65536/index.json", "https://127.0.0.1/index.json",
		"https://feed.example/../index.json", "https://feed.example/\nother.example:443",
	} {
		r, s, built := stackOf(t, "")
		s.NuGetSource = source
		err := s.Up(t.Context())
		if err == nil || !strings.Contains(err.Error(), "--nuget-source") || strings.Contains(err.Error(), "secret") || len(*built)+len(r.done) != 0 {
			t.Errorf("source %q got %v, built %v, runtime %v", source, err, *built, r.done)
		}
	}
}
