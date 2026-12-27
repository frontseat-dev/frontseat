package architecture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	"go/ast"
	"go/parser"
	"go/token"

	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"strings"
	"sync"
	"testing"
)

// repositoryFiles are the files of the repository as git sees them: what
// it tracks, and what it would track, that is on disk. In a test action,
// which is given the repository's source and no .git, they are the files
// it was given that the repository's .gitignore files do not name.
func repositoryFiles(t *testing.T, root string) []string {
	t.Helper()
	listings.mu.Lock()
	defer listings.mu.Unlock()
	if files, listed := listings.of[root]; listed {
		return slices.Clone(files)
	}
	files := listedFiles(t, root)
	listings.of[root] = files
	return slices.Clone(files)
}

// listings are the files of each root asked for, listed once: a dozen
// rules read the repository's, beside each other, and nothing of it
// changes while they run.
var listings = struct {
	mu sync.Mutex
	of map[string][]string
}{of: map[string][]string{}}

// listedFiles lists the files beneath root (repositoryFiles).
func listedFiles(t *testing.T, root string) []string {
	t.Helper()
	if !checkout(root) {
		return untracked(t, root).files(t, root)
	}
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, file := range strings.Split(string(raw), "\x00") {
		if file == "" || slices.Contains(out, file) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root, file)); err == nil && info.Mode().IsRegular() {
			out = append(out, file)
		}
	}
	return out
}

// goTestFiles gives each Go test file of the repository, beside its
// source, leaving out fixtures, which are no test of this repository.
func goTestFiles(t *testing.T, root string, each func(file string, source []byte)) {
	t.Helper()
	for _, file := range repositoryFiles(t, root) {
		if !strings.HasSuffix(file, "_test.go") || slices.Contains(strings.Split(file, "/"), "testdata") {
			continue
		}
		source, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		each(file, source)
	}
}

// fixture reports whether a file is a test's own: what it names is the
// fixture's, and not a path of this repository.
func fixture(file string) bool {
	return strings.HasSuffix(file, "_test.go") || slices.Contains(strings.Split(file, "/"), "testdata")
}

// formerTops are top-level directories the repository had and has no
// more: a path beneath one is one of this repository as it was, and is
// not there.
var formerTops = []string{"local", "server"}

// tops are the top-level directories a path of the repository begins
// with: those its files are beneath, read from the files so that none is
// written out here, but the hidden ones, and those it had (formerTops).
func tops(files []string) []string {
	out := slices.Clone(formerTops)
	for _, file := range files {
		if top, _, beneath := strings.Cut(file, "/"); beneath && !strings.HasPrefix(top, ".") && !slices.Contains(out, top) {
			out = append(out, top)
		}
	}
	slices.Sort(out)
	return out
}

// aPath is a path of the repository as text writes it: one of its
// top-level directories and what is beneath it, standing alone, not part
// of another path, an address or a list in braces.
func aPath(tops []string) *regexp.Regexp {
	quoted := make([]string, len(tops))
	for i, top := range tops {
		quoted[i] = regexp.QuoteMeta(top)
	}
	return regexp.MustCompile(`(?:^|[^\w./@{,-])(?:\./)?((?:` + strings.Join(quoted, "|") + `)/[\w./@-]*)`)
}

// namedAbsent returns each path of the repository a text names that is
// not there, but those the allowed name for that file: a name itself,
// or, written with a slash after it, a directory and all beneath it. What
// stands for a pattern (`*`, `{`, `<`, `$`, `%` after it) names no one path; `/...`
// after a directory is go's, and names the directory.
func namedAbsent(file string, content []byte, aPath *regexp.Regexp, there func(string) bool, allowed map[string][]string) []string {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	var out []string
	text := string(content)
	for _, match := range aPath.FindAllStringSubmatchIndex(text, -1) {
		named := text[match[2]:match[3]]
		if next := text[match[3]:min(match[3]+1, len(text))]; next != "" && strings.ContainsAny(next, "*{<$%") {
			continue
		}
		named = strings.TrimSuffix(strings.TrimRight(named, "."), "/...")
		named = strings.TrimRight(named, "/.")
		elsewhere := slices.ContainsFunc(allowed[file], func(name string) bool {
			return name == named || strings.HasSuffix(name, "/") && beneath(named, strings.TrimSuffix(name, "/"))
		})
		if strings.Contains(named, "..") || there(named) || elsewhere || slices.Contains(out, named) {
			continue
		}
		out = append(out, named)
	}
	return out
}

// namedElsewhere are names that read as a path of this repository and
// are not, each in the one file that writes it: a path of another
// repository, or of a directory the file stands for, or a fixture a
// program writes.
var namedElsewhere = map[string][]string{
	// Example project paths and dependencies' own internal packages.
	"build/engine/config/config.go":       {"internal/db"},
	"docs/configuration.md":               {"internal/db"},
	"build/engine/pluginhost/compiled.go": {"internal/version.GetWazeroVersion"},
	"common/git/git.go":                   {"internal/hostgit"},
	"plugins/go/src/composition_tests.rs": {"internal/ledger"},
	"plugins/go/src/go_command_tests.rs":  {"internal/deep/d.go"},
	"grid/buildbarn/Dockerfile":           {"internal/action"},
	// The fixture repository the forge writes for a test.
	"internal/testing/testforge/generated.go": {"api/buf.gen.lib.yaml", "api/buf.gen.yaml", "api/gen/go/go.mod", "api/gen/go/go.sum", "api/gen/go/keep.go", "api/hello/v1/hello.proto"},
	"internal/testing/testforge/testforge.go": {"docs/guide.md"},
	// An output of a Buf workspace, as the Buf plugin's tests spell one.
	"plugins/buf/src/manifest.rs": {"api/gen/go"},
	// Words that read as paths: local, git and linked.
	"plugins/npm/README.md": {"local/git/linked"},
	// The programs of a fixture module, where Go keeps a module's (cmd/),
	// and the go command's own; its vet, as go doc names it; and the
	// directories of a fixture repository.
	"plugins/go/src/programs.rs":    {"cmd/"},
	"plugins/go/src/actions.rs":     {"cmd/vet", "build/testkit", "sandbox/testkit"},
	"sdk/plugin/src/diagnostics.rs": {"cmd/vet"},
	// The fixture Backstage repository of the Backstage plugin's tests.
	"plugins/backstage/src/packages.rs": {"plugins/hello", "plugins/hello-react", "plugins/hello-backend", "plugins/hello-backend/package.json", "plugins/hello/package.json", "plugins/hello-react/src/Greeting.tsx", "plugins/hello/catalog-info.yaml"},
	// The Remote Execution API's protos, copied in, and what names them:
	// by their path in the Buf module of copied-in protos
	// (api/third-party-proto), not in this repository; and the instance
	// name of the API's own example.
	"api/buf.gen.observe.yaml":        {"build/bazel"},
	"api/third-party-proto/README.md": {"build/bazel/remote/execution/v2/remote_execution.proto", "build/bazel/semver/semver.proto"},
	"api/third-party-proto/build/bazel/remote/execution/v2/remote_execution.proto": {"build/bazel/semver/semver.proto", "server/instance"},
	"api/third-party-proto/buildbarn/inputrootaccess/inputrootaccess.proto":        {"build/bazel/remote/execution/v2/remote_execution.proto"},
	// GitHub's command line, as mise's lock names where it comes from.
	"mise.lock": {"cli/cli"},
}

// N3: every path of this repository that a file names is there: a doc, a
// comment, a catalog file, a task, a message a person reads. What a test
// names is its fixture's.
func TestEveryPathAFileNamesIsThere(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	files := repositoryFiles(t, root)
	there := held(files)
	paths := aPath(tops(files))
	for _, file := range files {
		if fixture(file) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, absent := range namedAbsent(file, content, paths, there, namedElsewhere) {
			t.Errorf("%s names %s, which is not there", file, absent)
		}
	}
	for _, stale := range allowedForNothing(root, files, namedElsewhere) {
		t.Errorf("namedElsewhere allows %s", stale)
	}
}

// allowedForNothing says of each name a list allows a file that it
// allows nothing: the file is not there, or no longer names it.
func allowedForNothing(root string, files []string, allowed map[string][]string) []string {
	var out []string
	for file, names := range allowed {
		if !slices.Contains(files, file) {
			out = append(out, "names in "+file+", which is not there")
		}
		content, _ := os.ReadFile(filepath.Join(root, file))
		for _, name := range names {
			if !bytes.Contains(content, []byte(name)) {
				out = append(out, name+" in "+file+", which no longer names it")
			}
		}
	}
	slices.Sort(out)
	return out
}

// held returns whether a path is a file of the repository, or a directory
// of its files, as git spells them: what git ignores, a build left, or a
// name another case of which the disk would find, is not there.
func held(files []string) func(string) bool {
	paths := map[string]bool{}
	for _, file := range files {
		for at := file; at != "." && at != "/"; at = path.Dir(at) {
			paths[at] = true
		}
	}
	return func(named string) bool { return paths[named] }
}

// What the repository holds is what git holds of it: a file a build
// left, or git ignores, is not; nor is a name in another case, which a
// disk that folds case would find; a directory of its files is.
func TestAPathIsThereWhereGitHoldsIt(t *testing.T) {
	t.Parallel()
	there := held([]string{"build/daemon/service/build.go", "docs/index.md"})
	for named, want := range map[string]bool{
		"build/daemon/service/build.go": true,
		"build/daemon/service":          true,
		"build":                         true,
		"docs/index.md":                 true,
		"Build/daemon/service/build.go": false,
		"docs/Index.md":                 false,
		"dist/bin/frontseat":            false,
		"build/daemo":                   false,
	} {
		if got := there(named); got != want {
			t.Errorf("%s is there: %v, want %v", named, got, want)
		}
	}
}

func TestAPathNamedButAbsentIsFound(t *testing.T) {
	t.Parallel()
	there := func(named string) bool { return named == "build/daemon/service" || named == "docs/index.md" }
	// The top-level directories are read from the files, with those the
	// repository had: a hidden one is none, nor a file at the top.
	found := tops([]string{"build/daemon/service/build.go", "docs/index.md", "cli/go.mod", ".github/workflows/ci.yml", "AGENTS.md"})
	if want := []string{"build", "cli", "docs", "local", "server"}; !slices.Equal(found, want) {
		t.Fatalf("the top-level directories are %v, want %v", found, want)
	}
	paths := aPath(found)
	cases := map[string]string{
		"see docs/rulings/tests.md.":                          "docs/rulings/tests.md",
		"`build/daemon/service/` and `server/gone`":           "server/gone",
		"go test ./build/daemon/service/... ./cli/...":        "cli",
		"(docs/local-development.md says how)":                "docs/local-development.md",
		"docs/index.md, build/daemon/service, plugins/<name>": "",
		"github.com/frontseat-dev/frontseat/server/gone":      "",
		"genproto/googleapis/{api/annotations,rpc/x}":         "",
		"plugins/*/Cargo.toml and /var/lib/x-local/y":         "",
		"frontseat-local/openshell, cmd/../server/../etc":     "",
		"`build/daemon/gone` and core/poll":                   "build/daemon/gone",
		"local/ports said them once":                          "local/ports",
	}
	for text, want := range cases {
		if got := strings.Join(namedAbsent("f", []byte(text), paths, there, nil), " "); got != want {
			t.Errorf("%q: found %q absent, want %q", text, got, want)
		}
	}
	// The control: what is allowed for a file is allowed for it alone.
	allowed := map[string][]string{"f": {"server/gone"}}
	if got := namedAbsent("f", []byte("server/gone"), paths, there, allowed); len(got) != 0 {
		t.Errorf("an allowed name was found absent: %q", got)
	}
	if got := namedAbsent("g", []byte("server/gone"), paths, there, allowed); len(got) != 1 {
		t.Errorf("a name allowed in another file was not found absent in this one: %q", got)
	}
	// A directory allowed, with its slash, allows all beneath it, and
	// nothing beside it.
	beneathIt := map[string][]string{"f": {"cli/cmd/"}}
	if got := strings.Join(namedAbsent("f", []byte("cli/cmd/serve/main.go, cli/cmd and cli/cmdline"), paths, there, beneathIt), " "); got != "cli/cmdline" {
		t.Errorf("beside a directory allowed, found %q absent", got)
	}
}

// pluginNames are the plugins of the Cargo workspace, by the name of
// their directory beneath plugins/: cargo's word.
func pluginNames(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, p := range cargoPackages(t, root) {
		rel, err := filepath.Rel(root, filepath.Dir(p.ManifestPath))
		if err != nil {
			t.Fatal(err)
		}
		if dir := filepath.ToSlash(rel); path.Dir(dir) == "plugins" {
			out = append(out, path.Base(dir))
		}
	}
	slices.Sort(out)
	return out
}

// listed says where the tasks write out a list of the repository's own
// parts: a Go package pattern over many (`/...`), a glob beneath a module
// that is not a top-level directory, more than one package to one go
// command (a glob is none), or a plugin by any of its names, in a command
// or in what a task reads or makes.
func listed(commands, paths, modules, plugins []string) []string {
	var out []string
	look := func(field string) {
		if strings.HasSuffix(field, "/...") {
			out = append(out, field+" lists packages")
		}
		for _, dir := range modules {
			if strings.Contains(dir, "/") && strings.HasPrefix(strings.TrimPrefix(field, "./"), dir+"/") && strings.Contains(field, "*") {
				out = append(out, field+" lists the files of the module "+dir)
			}
		}
		for _, plugin := range plugins {
			for _, name := range []string{"plugins/" + plugin, "frontseat-plugin-" + plugin, "frontseat_plugin_" + strings.ReplaceAll(plugin, "-", "_"), plugin + ".wasm"} {
				if strings.Contains(field, name) && !strings.Contains(field, name+"-") && !strings.Contains(field, name+"_") {
					out = append(out, field+" names the plugin "+plugin)
				}
			}
		}
	}
	for _, command := range commands {
		fields := strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n\"',[]=", r) })
		packages := 0
		for i, field := range fields {
			if field == "-args" {
				break
			}
			look(field)
			if strings.HasPrefix(field, "./") && !strings.Contains(field, "*") && !(i > 0 && fields[i-1] == "run") {
				packages++
			}
		}
		if packages > 1 {
			out = append(out, fmt.Sprintf("%q names %d packages", command, packages))
		}
	}
	for _, each := range paths {
		look(each)
	}
	return out
}

// N4: mise.toml writes out no list of the repository's modules, packages
// or plugins: the gates read go.work and the source
// (specs/cmd/gate), the plugins are the Cargo workspace's
// (prepare). A task names a program it runs and the one package a test
// run is of. Every task of this repository's mise.toml is read as mise
// reads it: each command it runs, and what it reads and makes.
func TestMiseWritesOutNoModuleOrPlugin(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	cmd := exec.Command("mise", "tasks", "ls", "--json")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var tasks []struct {
		Name, Source     string
		Run              []json.RawMessage
		Sources, Outputs []string
	}
	if err := json.Unmarshal(raw, &tasks); err != nil {
		t.Fatal(err)
	}
	var commands, paths []string
	read := 0
	for _, task := range tasks {
		if task.Source != filepath.Join(root, "mise.toml") {
			continue
		}
		read++
		for _, each := range task.Run {
			// A step that runs another task ({task = "build"}) is no command.
			var command string
			if json.Unmarshal(each, &command) == nil {
				commands = append(commands, command)
			}
		}
		paths = append(append(paths, task.Sources...), task.Outputs...)
	}
	if read == 0 || len(commands) == 0 {
		t.Fatalf("mise read no task of %s", filepath.Join(root, "mise.toml"))
	}
	// And the file as it is written, whatever mise makes of it: its
	// environment, its variables and anything else, comments aside.
	content, err := os.ReadFile(filepath.Join(root, "mise.toml"))
	if err != nil {
		t.Fatal(err)
	}
	paths = append(paths, written(string(content))...)
	for _, problem := range listed(commands, paths, workspaceModules(t, root), pluginNames(t, root)) {
		t.Errorf("mise.toml: %s", problem)
	}
	for _, problem := range taskFiles(repositoryFiles(t, root), string(content)) {
		t.Errorf("%s", problem)
	}
}

// written returns the words of a TOML file as it is written, but its
// comments: what lists the repository's parts in a value mise reads
// otherwise than as a task (an environment, a variable) is found there.
func written(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		out = append(out, strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" \t\"',[]={}", r) })...)
	}
	return out
}

// taskFiles refuses tasks kept elsewhere than mise.toml, which this check
// does not read: a directory of file tasks mise finds by itself, or files
// mise.toml includes. Every task is in mise.toml.
func taskFiles(files []string, content string) []string {
	var out []string
	for _, file := range files {
		for _, tasks := range []string{"mise-tasks/", ".mise-tasks/", "mise/tasks/", ".mise/tasks/", ".config/mise/tasks/"} {
			if strings.HasPrefix(file, tasks) || strings.Contains(file, "/"+tasks) {
				out = append(out, file+" is a task kept outside mise.toml")
			}
		}
	}
	for _, word := range written(content) {
		if word == "task_config" || word == "[task_config]" || word == "includes" {
			out = append(out, "mise.toml includes tasks from elsewhere ("+word+")")
		}
	}
	return out
}

func TestATaskKeptOutsideMiseOrAListWrittenAnywhereInItIsFound(t *testing.T) {
	t.Parallel()
	if got := taskFiles([]string{"mise.toml", "docs/tasks/x.md", "stack"}, "[tasks.a]\nrun = \"x\"\n# includes = [\"elsewhere\"]\n"); len(got) != 0 {
		t.Errorf("refused %q", got)
	}
	for _, each := range []struct {
		files   []string
		content string
	}{
		{[]string{"mise-tasks/build"}, ""},
		{[]string{".mise/tasks/check"}, ""},
		{[]string{"local/.mise-tasks/up"}, ""},
		{nil, "[task_config]\nincludes = [\"tasks\"]\n"},
	} {
		if got := taskFiles(each.files, each.content); len(got) == 0 {
			t.Errorf("%q %q: not refused", each.files, each.content)
		}
	}
	modules, plugins := []string{"core/telemetry"}, []string{"go"}
	for _, content := range []string{
		"[env]\nPLUGINS = \"plugins/go\"\n",
		"[vars]\npackages = \"./core/telemetry/...\"\n",
		"[env]\nX = { value = \"frontseat-plugin-go\" }\n",
	} {
		if got := listed(nil, written(content), modules, plugins); len(got) == 0 {
			t.Errorf("%q: not refused", content)
		}
	}
	if got := listed(nil, written("# plugins/go and ./core/telemetry/...\n[env]\nX = \"plugins/**\"\n"), modules, plugins); len(got) != 0 {
		t.Errorf("a comment or a glob of every plugin was refused: %q", got)
	}
}

func TestAListOfModulesOrPluginsInMiseIsFound(t *testing.T) {
	t.Parallel()
	modules := []string{"cli", "core/telemetry", "specs"}
	plugins := []string{"go", "cargo"}
	allowed := [][2][]string{
		{{"go run ./specs/cmd/gate test -except specs/build -- -count=1 -race"}},
		{{"go run ./specs/cmd/gate go-test -count=1 -run TestCompare ./specs/compare/ -args -compare ./x/..."}},
		{nil, {"cli/**", "internal/**", "plugins/**", "go.work", "dist/plugins"}},
		{{"go run ./specs/cmd/prepare-modules -dist dist/plugins"}},
		{{"cargo build -p frontseat-plugin"}},
		{{"jscpd --ignore './api/gen/**,./target/**' ."}},
	}
	for _, each := range allowed {
		if got := listed(each[0], each[1], modules, plugins); len(got) != 0 {
			t.Errorf("%q: refused %q", each, got)
		}
	}
	refused := [][2][]string{
		{{"go vet ./cli/... ./specs/..."}},
		{nil, {"core/telemetry/**/*.go"}},
		{{"go test -count=1 ./sandbox/ ./build/daemon/service/"}},
		{{"cargo build -p frontseat-plugin-go"}},
		{{"cp target/wasm32-wasip1/release/frontseat_plugin_cargo.wasm dist/plugins/cargo.wasm"}},
		{nil, {"dist/plugins/go.wasm"}},
		{{"cp -r plugins/go x"}},
		// A command of several lines is one command, every line of it read.
		{{"mkdir -p dist\ngo test ./cli/..."}},
	}
	for _, each := range refused {
		if got := listed(each[0], each[1], modules, plugins); len(got) == 0 {
			t.Errorf("%q: not refused", each)
		}
	}
}

// reservations returns the directories that hold nothing but what
// reserves them: a Go package whose files that are no test declare
// nothing (a doc.go, or a file that is its package clause alone), or a
// directory of a README or a .gitkeep alone with nothing beneath it. A
// package of tests alone is a package of tests. read gives a file's
// content.
func reservations(files []string, read func(string) []byte) []string {
	held := map[string][]string{}
	beneath := map[string]bool{}
	for _, file := range files {
		if fixture(file) && !strings.HasSuffix(file, "_test.go") {
			continue
		}
		dir := path.Dir(file)
		held[dir] = append(held[dir], path.Base(file))
		for parent := path.Dir(dir); ; parent = path.Dir(parent) {
			beneath[parent] = true
			if parent == "." || parent == "/" {
				break
			}
		}
	}
	var out []string
	for dir, names := range held {
		code, empty, tests, marks, other := false, false, false, false, false
		for _, name := range names {
			switch {
			case strings.HasSuffix(name, "_test.go"):
				tests = true
			case strings.HasSuffix(name, ".go"):
				if declares(read(path.Join(dir, name))) {
					code = true
				} else {
					empty = true
				}
			case strings.HasPrefix(strings.ToLower(name), "readme") || name == ".gitkeep":
				marks = true
			default:
				other = true
			}
		}
		if empty && !code && !tests || marks && !code && !empty && !tests && !other && !beneath[dir] {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out
}

// declares reports whether a Go file declares anything beside its
// package clause and imports. One that cannot be read declares, so that
// what cannot be parsed is the compiler's to refuse.
func declares(source []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "", source, parser.SkipObjectResolution)
	if err != nil {
		return true
	}
	for _, declared := range file.Decls {
		if general, ok := declared.(*ast.GenDecl); ok && general.Tok == token.IMPORT {
			continue
		}
		return true
	}
	return false
}

// N7: nothing is reserved. A package that declares nothing, or a
// directory that holds only a README or a .gitkeep, is a promise of code
// that is not there.
func TestNothingIsReserved(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	read := func(file string) []byte {
		content, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	for _, dir := range reservations(repositoryFiles(t, root), read) {
		t.Errorf("%s holds nothing but what reserves it", dir)
	}
}

func TestAReservationIsFound(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		"a/a.go":   "package a\n\nfunc A() {}\n",
		"k/k.go":   "// Package k is k.\npackage k\n\nimport _ \"embed\"\n",
		"l/doc.go": "package l\n",
		"l/l.go":   "package l\n\nvar L = 1\n",
	}
	read := func(file string) []byte {
		if content, ok := contents[file]; ok {
			return []byte(content)
		}
		if path.Base(file) == "doc.go" {
			return []byte("// Package x is x.\npackage x\n")
		}
		return []byte("package x\n\nvar X = 1\n")
	}
	files := []string{
		"a/doc.go", "a/a.go", // a package
		"b/doc.go", "b/b_test.go", // a package of tests
		"c/README.md", "c/d/d.go", // a README over what is beneath it
		"e/README.md", "e/schema.json", // a README beside what it describes
		"f/doc.go",             // reserved
		"g/README.md",          // reserved
		"h/doc.go", "h/i/i.go", // an umbrella doc over packages: reserved
		"j/testdata/README.md", // a fixture's
		"k/k.go",               // a package clause and an import alone: reserved
		"l/doc.go", "l/l.go",   // a doc and a declaration
		"m/.gitkeep",                // reserved
		"n/.gitkeep", "n/README.md", // reserved
	}
	if got, want := strings.Join(reservations(files, read), " "), "f g h k m n"; got != want {
		t.Errorf("found %q reserved, want %q", got, want)
	}
}

// anOccasion is a word that names how a test came to be, not what it holds.
var anOccasion = []string{"review", "poc", "proof"}

// occasioned reports whether a test file is named for an occasion.
func occasioned(file string) bool {
	name := path.Base(file)
	if !strings.HasSuffix(name, "_test.go") && !strings.HasSuffix(name, "_tests.rs") {
		return false
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		if slices.Contains(anOccasion, word) {
			return true
		}
	}
	return false
}

// A test file is named for its subject, never for the occasion it was
// written on (a review, a proof of concept, a proof).
func TestATestFileIsNamedForItsSubject(t *testing.T) {
	t.Parallel()
	files := repositoryFiles(t, repositoryRoot(t))
	for _, file := range files {
		if occasioned(file) {
			t.Errorf("%s is named for an occasion (%v): name it for what it holds", file, anOccasion)
		}
	}
}

func TestATestFileNamedForAnOccasionIsFound(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]bool{
		"a/inputs_review_test.go": true,
		"a/review_parts_test.go":  true,
		"a/route_poc_test.go":     true,
		"a/proof_test.go":         true,
		"a/x_review_tests.rs":     true,
		"a/reviewer_test.go":      false,
		"a/proofread_test.go":     false,
		"a/review.go":             false,
		"a/inputs_test.go":        false,
		"a/review/inputs_test.go": false,
	} {
		if got := occasioned(file); got != want {
			t.Errorf("%s: named for an occasion %v, want %v", file, got, want)
		}
	}
}

// What this repository must say twice, because a tool reads it where it
// is and nowhere else, says the same: Rust and the wasm standard library
// it links are one release, every go directive and the Go image the
// stack's worker is built with are the Go mise pins, and the TechDocs
// image is one image wherever a task runs it.
func TestWhatIsSaidTwiceAgrees(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	cmd := exec.Command("mise", "ls", "--current", "--json")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var tools map[string][]struct {
		Requested string `json:"requested_version"`
	}
	if err := json.Unmarshal(raw, &tools); err != nil {
		t.Fatal(err)
	}
	pinned := func(tool string) string {
		if len(tools[tool]) != 1 || tools[tool][0].Requested == "" {
			t.Fatalf("mise pins %s %v times, want once", tool, tools[tool])
		}
		return tools[tool][0].Requested
	}
	if rust, std := pinned("http:rust"), pinned("http:rust-std-wasm32-wasip1"); rust != std {
		t.Errorf("mise pins Rust %s and its wasm standard library %s: they are one release", rust, std)
	}
	golang := pinned("go")
	var work struct{ Go string }
	goJSON(t, root, &work, "work", "edit", "-json")
	if work.Go != golang {
		t.Errorf("go.work says go %s, and mise pins %s", work.Go, golang)
	}
	for _, dir := range workspaceModules(t, root) {
		var mod struct{ Go string }
		goJSON(t, filepath.Join(root, dir), &mod, "mod", "edit", "-json")
		if mod.Go != golang {
			t.Errorf("%s/go.mod says go %s, and mise pins %s", dir, mod.Go, golang)
		}
	}
	content, err := os.ReadFile(filepath.Join(root, "mise.toml"))
	if err != nil {
		t.Fatal(err)
	}
	images := regexp.MustCompile(`spotify/techdocs@sha256:[0-9a-f]{64}`).FindAllString(string(content), -1)
	if len(slices.Compact(slices.Sorted(slices.Values(images)))) > 1 {
		t.Errorf("mise.toml runs TechDocs as %d images: %v", len(slices.Compact(slices.Sorted(slices.Values(images)))), images)
	}
}

// Only arguments that supply plugin names count. A fixture directory, a
// source path or an unrelated append may happen to have a plugin's name.
func fixturePluginArguments(c *ast.CallExpr) []ast.Expr {
	switch fun := c.Fun.(type) {
	case *ast.Ident:
		if fun.Name == "loadPlugins" {
			return c.Args
		}
	case *ast.SelectorExpr:
		switch fun.Sel.Name {
		case "plugins", "Plugin":
			return c.Args
		case "fixtureWorkspace":
			return append(slices.Clone(c.Args[:1]), c.Args[2:]...)
		case "npmWorkspace", "mountedWith", "loading", "mavenWorkspace":
			return c.Args[1:]
		case "npmFixture", "pnpmWorkspace", "uvWorkspace":
			return c.Args[2:]
		case "yarnWorkspaceOn":
			return c.Args[4:]
		case "lists":
			return c.Args[1:2]
		}
	}
	return nil
}

// Engine conformance runs every plugin. Other packages name the ones they use.
func TestPluginInputsMatchWhatTestsLoad(t *testing.T) {
	root := repositoryRoot(t)
	plugins, err := testmodule.Crates(root)
	if err != nil {
		t.Fatal(err)
	}
	const examples = "//sdk/plugin:cargo.compile/wasm32-wasip1-examples"
	pluginInput := func(name string) string { return "//plugins/" + name + ":cargo.package/wasm32-wasip1" }
	all := []string{examples}
	for _, name := range plugins {
		all = append(all, pluginInput(name))
	}
	files := repositoryFiles(t, root)
	var daemon, fixtures []string
	for _, file := range files {
		fixture := path.Dir(file) == "specs/build" && strings.HasSuffix(file, "_test.go") || file == "specs/buildtest/buildtest.go"
		if !fixture && (!strings.HasPrefix(file, "build/daemon/") || !strings.HasSuffix(file, "_test.go")) {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for call := range ast.Preorder(tree) {
			c, ok := call.(*ast.CallExpr)
			if !ok {
				continue
			}
			if fixture {
				for _, arg := range fixturePluginArguments(c) {
					for node := range ast.Preorder(arg) {
						lit, ok := node.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						name, err := strconv.Unquote(lit.Value)
						if err == nil && slices.Contains(plugins, name) {
							fixtures = append(fixtures, pluginInput(name))
						}
					}
				}
				if method, ok := c.Fun.(*ast.SelectorExpr); ok && method.Sel.Name == "SDKExample" {
					fixtures = append(fixtures, examples)
				}
				continue
			}
			method, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			pkg, ok := method.X.(*ast.Ident)
			if !ok || pkg.Name != "testmodule" {
				continue
			}
			switch method.Sel.Name {
			case "Plugin", "PluginOrExit":
				name, ok := c.Args[0].(*ast.BasicLit)
				if !ok || name.Kind != token.STRING {
					t.Fatalf("%s must name its plugin", file)
				}
				daemon = append(daemon, pluginInput(strings.Trim(name.Value, "\"")))
			case "SDKExample":
				daemon = append(daemon, examples)
			case "Plugins", "PluginsIn":
				t.Fatalf("%s loads every plugin", file)
			}
		}
	}
	slices.Sort(daemon)
	slices.Sort(fixtures)
	slices.Sort(all)
	expected := map[string][]string{"build/daemon": slices.Compact(daemon), "build/engine": all, "specs": slices.Compact(fixtures)}
	actions := map[string]string{"build/daemon": "go.test/service", "build/engine": "go.test/pluginhost", "specs": "go.test/build"}
	for dir, want := range expected {
		content, err := os.ReadFile(filepath.Join(root, dir, "catalog-info.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		entries, err := entitiesIn(content)
		if err != nil || len(entries) != 1 {
			t.Fatalf("%s: expected one component (%v)", dir, err)
		}
		var got []string
		for _, input := range entries[0].Spec.Frontseat.Test.InputsByAction[actions[dir]] {
			if strings.HasPrefix(input, "//") {
				got = append(got, input)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s declares %v, tests load %v", dir, got, want)
		}
	}
}

// The public checkout can build Backstage projects without shipping a portal.
func TestBuildDoesNotPackageThePortal(t *testing.T) {
	root := repositoryRoot(t)
	// Upgraded checkouts can still hold ignored local configuration or installs.
	for _, name := range []string{".gitignore", ".frontseatignore"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(strings.Split(string(data), "\n"), "/portal/") {
			t.Errorf("%s must exclude credentials left in the retired app directory", name)
		}
	}
	for _, file := range repositoryFiles(t, root) {
		if strings.HasPrefix(file, "portal/") {
			t.Errorf("Build includes a portal file: %s", file)
		}
	}
	for _, name := range []string{"grid/buildbarn/compose.yaml", "catalog-info.yaml"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if os.IsNotExist(err) && strings.HasPrefix(name, "stack/") {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(data)), "portal") {
			t.Errorf("%s still includes the portal", name)
		}
	}
}
