package checkout_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/specs/buildtest"
	. "github.com/onsi/gomega"
	"go.yaml.in/yaml/v4"
)

type checkout struct {
	*testing.T
	*WithT
	root   string
	client *buildclient.Client
}

// ownCheckout is this repository as a clone of it would hold it once what
// is here is committed: every file git tracks or would track, uncommitted
// ones included, leaving out only what the repository's own .gitignore
// files name, never what this machine's git is told to ignore. Nothing a
// build left behind is in it. Its frontseat.yaml, .frontseatignore and
// catalog files are what the daemon reads; the spec writes nothing. The
// daemon and directory are released with the spec.
func ownCheckout(t *testing.T) *checkout {
	t.Helper()
	testgrid.Address(t)
	spec := NewWithT(t)
	root, err := testmodule.Root()
	spec.Expect(err).NotTo(HaveOccurred())
	listing := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-per-directory=.gitignore")
	listing.Dir = root
	listed, err := listing.Output()
	spec.Expect(err).NotTo(HaveOccurred())
	directory := t.TempDir()
	for _, name := range strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
		from, to := filepath.Join(root, name), filepath.Join(directory, name)
		info, err := os.Lstat(from)
		if errors.Is(err, os.ErrNotExist) {
			continue // listed, then deleted, and not yet committed as gone
		}
		spec.Expect(err).NotTo(HaveOccurred())
		spec.Expect(os.MkdirAll(filepath.Dir(to), 0o755)).To(Succeed())
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(from)
			spec.Expect(err).NotTo(HaveOccurred())
			spec.Expect(os.Symlink(target, to)).To(Succeed())
			continue
		}
		content, err := os.ReadFile(from)
		spec.Expect(err).NotTo(HaveOccurred())
		spec.Expect(os.WriteFile(to, content, info.Mode().Perm())).To(Succeed())
	}

	manifest, err := os.ReadFile(filepath.Join(directory, "frontseat.yaml"))
	spec.Expect(err).NotTo(HaveOccurred())
	var config struct{ Plugins map[string]any }
	spec.Expect(yaml.Unmarshal(manifest, &config)).To(Succeed())
	names := slices.Sorted(maps.Keys(config.Plugins))
	spec.Expect(names).NotTo(BeEmpty())
	address := buildtest.MountedWith(t, directory, buildtest.Options{PluginNames: names})
	client, err := buildclient.New(address)
	spec.Expect(err).NotTo(HaveOccurred())
	return &checkout{t, spec, directory, client}
}

// edit changes an existing file, preserving the checkout's permissions.
func (c *checkout) edit(name string, change func(string) string) {
	c.Helper()
	at := filepath.Join(c.root, name)
	content, err := os.ReadFile(at)
	c.Expect(err).NotTo(HaveOccurred())
	c.Expect(os.WriteFile(at, []byte(change(string(content))), 0644)).To(Succeed())
}

type result struct {
	*buildv1.Build
	actions map[string]*buildv1.ActionResult
}

func (c *checkout) compile(target string) result {
	c.Helper()
	return c.run(5*time.Minute, buildclient.BuildRequest{Targets: []string{target}, Only: []string{"compile"}})
}

// Fetch the completed action list once, including every page.
func (c *checkout) run(limit time.Duration, request buildclient.BuildRequest) result {
	c.Helper()
	ctx, cancel := context.WithTimeout(c.Context(), limit)
	defer cancel()
	build, err := c.client.Build(ctx, request)
	c.Expect(err).NotTo(HaveOccurred())
	ended, err := build.Wait(ctx)
	if err != nil {
		_, _ = build.Cancel(c.Context())
		c.Fatal(err)
	}
	actions := map[string]*buildv1.ActionResult{}
	for action, err := range build.Actions(ctx) {
		c.Expect(err).NotTo(HaveOccurred())
		actions[action.GetLabel()] = action
		if action.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED {
			c.Logf("%s: %s", action.GetLabel(), action.GetMessage())
			for line, err := range build.Logs(ctx, action.GetLabel()) {
				c.Expect(err).NotTo(HaveOccurred())
				c.Log(line.GetText())
			}
		}
	}
	return result{ended, actions}
}

func (c *checkout) successful(r result) {
	c.Helper()
	c.Expect(r.GetExitCode()).To(Equal(buildv1.ExitCode_EXIT_CODE_SUCCESS), r.GetFailure())
}
