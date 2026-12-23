package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// Storybook / The CLI renders a static site from its hidden configuration.
// The fixture checks both HTML entry points and the indexed story. The
// package scripts fail if invoked.
func TestStorybookBuildsTheStaticSiteAndTracksItsHiddenConfiguration(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, storybook: {}, backstage: {}", "storybook")
	const (
		site   = "//web:storybook.compile"
		check  = "//web:custom.verify"
		config = "web/.storybook/main.js"
	)
	workspace.write(config, workspace.file(config)+"\n// "+nonce(spec)+"\n")
	verify := func() *Build { return workspace.build(of(check)) }
	first := verify()
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", first.diagnostics(), first.printed(site), first.printed(check))
	spec.Expect(first.cameFrom(site)).To(Equal("executed"))
	verify().ranNothingSince(first)

	// Configuration is executable. A change under .storybook must be seen
	// by the next build even if every story is unchanged.
	workspace.write(config, "throw Error('changed Storybook config "+nonce(spec)+"');\n")
	changed := verify()
	spec.Expect(changed.outcomeOf(site)).To(Equal("failed"), changed.diagnostics())
	spec.Expect(changed.printed(site)).To(ContainSubstring("changed Storybook config"))
}
