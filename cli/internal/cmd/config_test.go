package cmd

import (
	"strings"
	"testing"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// The CLI selects the existing API profile and leaves the default to the daemon.
func TestConfigSelectsTheAPIProfile(t *testing.T) {
	g := &graphed{}
	if _, _, err := asking(t, g, "build", "gateway", "--config", "staging"); err == nil || !strings.Contains(err.Error(), "expected development or production") || len(g.built) != 0 {
		t.Fatalf("a profile nobody defined: %v, and asked for %v", err, g.built)
	}
	for _, c := range []struct {
		args []string
		want typev1.Profile
	}{
		{[]string{"build", "gateway"}, typev1.Profile_PROFILE_UNSPECIFIED},
		{[]string{"build", "gateway", "--config", "development"}, typev1.Profile_PROFILE_DEVELOPMENT},
		{[]string{"build", "gateway", "--config", "production"}, typev1.Profile_PROFILE_PRODUCTION},
	} {
		g := &graphed{}
		if _, _, err := asking(t, g, c.args...); err != nil || len(g.built) != 1 || g.built[0].GetConfig() != c.want {
			t.Errorf("%v: %v, asked for %v, want %v", c.args, err, g.built, c.want)
		}
	}
}
