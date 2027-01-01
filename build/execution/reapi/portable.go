package reapi

import (
	"fmt"
	"path"
	"slices"
	"strings"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

const setupFile = ".frontseat/action.sh"

// Keep the working directory and output paths in the REAPI command. Only
// the worker knows the absolute path at which it materializes the root.
func (g *Grid) portable(a execution.Action) bool {
	// A worker advertising the confiner's given digest consumes ActionFile
	// itself. Running the script as well would redirect its private TMPDIR
	// onto the input mount, which may discard file permissions.
	return a.Told != nil && len(a.Prepared) == 0 &&
		a.Platform[execution.RunnerProperty] == "" && a.Platform["given"] == ""
}

// setupPath names the file whose contents determine the command's environment.
func (g *Grid) setupPath(a execution.Action) string {
	if a.Told == nil {
		return ""
	}
	if g.portable(a) {
		return setupFile
	}
	return confine.ActionFile
}

func (g *Grid) wireCommand(a execution.Action) *repb.Command {
	return g.wireAction(a).Command()
}

// Both REAPI dispatch and observed lookup must hash the same command.
func (g *Grid) wireAction(a execution.Action) execution.Action {
	if g.portable(a) {
		up := setupFile
		if wd := path.Clean(a.WorkingDirectory); wd != "." {
			up = strings.Repeat("../", 1+strings.Count(wd, "/")) + setupFile
		}
		prefix := append([]string{"/bin/sh", up}, toolTrees(a)...)
		a.Arguments = append(prefix, a.Arguments...)
		a.Environment = nil
	}
	return a
}

// Darwin may reuse a cached executable without repeating adjacent lookups.
// Bind every shared installation to both the exact and observed command keys.
func toolTrees(a execution.Action) []string {
	if !a.Observed || a.Changes || !strings.EqualFold(a.Platform["OSFamily"], "darwin") {
		return nil
	}
	var trees []string
	for _, at := range keys(a.Held) {
		h := a.Held[at]
		if h.Directory && strings.HasPrefix(at, confine.MiseInstalls+"/") {
			trees = append(trees, fmt.Sprintf("--cas-tree=%s/%d:%s", h.Digest.Hash, h.Digest.Size, at))
		}
	}
	return trees
}

// Shell syntax comes only from Frontseat. Pass argv unchanged and keep
// environment values in the input tree, out of the command line.
func literal(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func setupScript(a execution.Action, setup confine.Action) ([]byte, error) {
	if wd := path.Clean(a.WorkingDirectory); path.IsAbs(wd) || wd == ".." || strings.HasPrefix(wd, "../") {
		return nil, fmt.Errorf("%s: working directory outside the action root", a.Label)
	}
	root := a.Platform[execution.FixedRootProperty]
	if setup.Root != "" && setup.Root != root {
		return nil, fmt.Errorf("%s requires a fixed root %q, worker platform specifies %q", a.Label, setup.Root, root)
	}
	if root != "" && a.Platform[execution.ObserveProperty] != execution.ObserveVersion {
		return nil, fmt.Errorf("%s requires a recording worker for fixed root %q", a.Label, root)
	}
	if len(a.Arguments) == 0 || a.Arguments[0] == "" || strings.HasPrefix(a.Arguments[0], "-") || strings.Contains(a.Arguments[0], "=") {
		return nil, fmt.Errorf("%s: invalid executable", a.Label)
	}
	var b strings.Builder
	b.WriteString(`set -eu
PATH=/usr/bin:/bin
export PATH
root=$(cd -P "${0%/*}/.." && pwd -P)
`)
	if n := len(toolTrees(a)); n > 0 {
		fmt.Fprintf(&b, "shift %d\n", n)
	}
	if root != "" {
		fmt.Fprintf(&b, "test \"$root\" = %s || { echo 'unexpected fixed root' >&2; exit 1; }\n", literal(root))
	}
	// Refuse symlink parents before setup can create or delete anything.
	checked := map[string]bool{}
	check := func(dir string) {
		p := ""
		for _, part := range strings.Split(path.Clean(dir), "/") {
			p = path.Join(p, part)
			if !checked[p] {
				fmt.Fprintf(&b, "test ! -L \"$root\"/%s\n", literal(p))
				checked[p] = true
			}
		}
	}
	for _, file := range setup.Cleared {
		check(path.Dir(file))
		fmt.Fprintf(&b, "rm -rf \"$root\"/%s\n", literal(file))
	}
	for _, dir := range []string{setup.Home, setup.Temporary} {
		dir = path.Clean(dir)
		check(dir)
		fmt.Fprintf(&b, "mkdir -p -m 700 \"$root\"/%s\n", literal(dir))
	}
	if setup.SayRoot {
		b.WriteString("printf '%s\\n' \"$root\"\n")
	}
	env := map[string]string{}
	for name, value := range a.Environment {
		env[name] = literal(value)
	}
	env["HOME"] = `"$root"/` + literal(setup.Home)
	env["TMPDIR"] = `"$root"/` + literal(setup.Temporary)
	for _, v := range setup.Environment {
		if v.Parts == nil {
			delete(env, v.Name)
			continue
		}
		parts := make([]string, len(v.Parts))
		for i, s := range v.Parts {
			parts[i] = literal(s)
		}
		env[v.Name] = strings.Join(parts, `"$root"`)
	}
	if root == execution.HeldRoot && !setup.SayRoot {
		// The environment query above must keep TMPDIR under the root
		// it prints so derived values can be relocated by tools.exported.
		// The Linux recording slot owns a private /tmp. Its input mount
		// cannot represent POSIX modes. Like the confiner, override the
		// staged TMPDIR after merging the environment. Never adopt a
		// directory or link left by a previous invocation.
		fmt.Fprintf(&b, "mkdir -m 700 %s\n", literal(confine.RootTemporary))
		env["TMPDIR"] = literal(confine.RootTemporary)
	}
	env["PWD"] = `"$PWD"`
	if setup.NoTests == 0 {
		b.WriteString("exec ")
	} else {
		b.WriteString("code=0\n")
	}
	b.WriteString("/usr/bin/env -i")
	if a.Platform[execution.NetworkProperty] == execution.Egress {
		// The worker supplies mirror routes after dispatch. Keep explicit
		// action values and removals authoritative, even for empty values.
		for _, name := range []string{
			"MISE_URL_REPLACEMENTS", "GOPROXY", "MAVEN_ARGS",
			"npm_config_registry", "YARN_NPM_REGISTRY_SERVER", "YARN_UNSAFE_HTTP_WHITELIST",
		} {
			if _, set := env[name]; set || slices.ContainsFunc(setup.Environment, func(v confine.Variable) bool { return v.Name == name }) {
				continue
			}
			// One quoted assignment when present, no argument when unset.
			fmt.Fprintf(&b, ` ${%[1]s+"%[1]s=$%[1]s"}`, name)
		}
	}
	for _, name := range keys(env) {
		if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "=\x00") {
			return nil, fmt.Errorf("%s: invalid environment name", a.Label)
		}
		fmt.Fprintf(&b, " %s=%s", literal(name), env[name])
	}
	b.WriteString(` "$@"`)
	if setup.NoTests != 0 {
		fmt.Fprintf(&b, ` || code=$?
test ! -L "$root/.frontseat"
rm -rf "$root/%s"
# env can report 125-127 for a launch failure. A signal can also
# appear as an exit status above 128. Never cache either as success.
if test "$code" -eq %d && test "$code" -lt 125; then
  mkdir -p "$root/.frontseat"
  set -C
  printf '%%s' "$code" >"$root/%s"
else
  exit "$code"
fi
`, confine.IdleMark, setup.NoTests, confine.IdleMark)
	}
	if strings.ContainsRune(b.String(), 0) {
		return nil, fmt.Errorf("%s: invalid environment value", a.Label)
	}
	return []byte(b.String()), nil
}
