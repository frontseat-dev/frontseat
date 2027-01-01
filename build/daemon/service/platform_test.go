package service

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
)

func TestExecutionPlatformIsIndependentOfShippingTargets(t *testing.T) {
	for isa, want := range map[string]string{"aarch64": "linux/arm64", "x86-64": "linux/amd64", "": ""} {
		b := builds{platform: map[string]string{"OSFamily": "Linux", "ISA": isa}, platforms: map[string]map[string]string{"darwin/arm64": {}}}
		if got := b.executionPlatform(); got != want {
			t.Errorf("ISA %q gave %q, want %q", isa, got, want)
		}
	}
}

func TestObservationIsSeparateFromWorkerRouting(t *testing.T) {
	for _, cfg := range []configuration{
		{Platform: map[string]string{"observe": ""}},
		{Platform: map[string]string{"fixedRoot": "/claimed"}},
		{Platforms: map[string]map[string]string{"linux/arm64": {"fixedRoot": "/claimed"}}},
		{Platforms: map[string]map[string]string{"linux/amd64": {"observe": ""}}},
	} {
		if _, err := cfg.workerPlatforms(); err == nil {
			t.Fatalf("accepted invalid platform settings %v %v", cfg.Platform, cfg.Platforms)
		}
	}
	for _, observed := range []bool{false, true} {
		platform := map[string]string{"OSFamily": "linux"}
		want := ""
		if observed {
			platform[execution.ObserveProperty] = execution.ObserveVersion
			want = execution.HeldRoot
		}
		cfg := configuration{Platform: platform, Platforms: map[string]map[string]string{"linux/arm64": platform}}
		root, err := cfg.workerPlatforms()
		if err != nil || root != want {
			t.Fatalf("root %q, error %v", root, err)
		}
		for _, p := range []map[string]string{cfg.Platform, cfg.Platforms["linux/arm64"]} {
			if len(p) != 1 || p["OSFamily"] != "linux" {
				t.Fatalf("worker properties %v", p)
			}
		}
		if observed && platform["observe"] != execution.ObserveVersion {
			t.Fatal("modified caller settings")
		}
		cfg.Platforms["linux/arm64"] = map[string]string{"observe": "v1"}
		if _, err := cfg.workerPlatforms(); err == nil {
			t.Fatal("accepted conflicting observation settings")
		}
	}
}

func TestObservedMacWorkerRoot(t *testing.T) {
	mac := execution.Recorded(map[string]string{"OSFamily": "darwin", "ISA": "aarch64"}, "")
	cfg := configuration{Platform: mac, Platforms: map[string]map[string]string{"darwin/arm64": mac}}
	root, err := cfg.workerPlatforms()
	if err != nil || root != "/private/tmp/frontseat-grid.noindex/build/action/root" {
		t.Fatalf("Mac worker root %q, error %v", root, err)
	}
	cfg = configuration{Platform: mac, Platforms: map[string]map[string]string{"linux/arm64": execution.Recorded(map[string]string{"OSFamily": "linux"}, "")}}
	if _, err := cfg.workerPlatforms(); err == nil {
		t.Fatal("accepted two different fixed roots for one evaluation")
	}
}
