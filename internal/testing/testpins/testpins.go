// Package testpins gives test fixtures the tool pins this repository
// builds with, so that a fixture's tools are real, locked ones and no
// version is written down twice.
package testpins

import (
	"embed"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"

	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

// Go makes a directory a repository that Go builds: it writes mise.toml
// and mise.lock, pinning Go as this repository pins it, and a
// frontseat.yaml that lists the Go plugin and the Backstage adapter, so
// that a catalog file the fixture holds is read, and kept in step, by
// the plugin that owns its schema.
func Go(t testing.TB, dir string) {
	t.Helper()
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(filepath.Join(root, "mise.lock"))
	if err != nil {
		t.Fatal(err)
	}
	// The lock is written as mise writes one, with the lines that say
	// which format it is in: a mise that does not know the format reads
	// no lock at all, and a fixture without them would never show it.
	header, _, _ := strings.Cut(string(lock), "[[tools.")
	section := lockSection(t, string(lock), "go")
	// A worker's mise installs Go with its own installer and no plugin of
	// anyone's. A lock that names another one is of no use to a fixture,
	// and says so here rather than in every build that needs Go.
	if !strings.Contains(section, `backend = "core:go"`) {
		t.Fatal("mise.lock does not pin go through mise's own installer; mend it with: mise backends switch go && mise lock --platform linux-arm64,linux-x64,macos-arm64,macos-x64 go")
	}
	version := ""
	for _, line := range strings.Split(section, "\n") {
		if value, is := strings.CutPrefix(line, "version = "); is {
			version = strings.Trim(value, `"`)
			break
		}
	}
	if version == "" {
		t.Fatal("mise.lock pins go at no version")
	}
	testfiles.Write(t, filepath.Join(dir, "mise.toml"), "[tools]\ngo = \""+version+"\"\n")
	testfiles.Write(t, filepath.Join(dir, "mise.lock"), header+"[[tools.go]]\n"+section)
	testfiles.Write(t, filepath.Join(dir, "frontseat.yaml"), "plugins:\n  go: {}\n  backstage: {}\n")
}

// Own makes a directory a repository pinned as this one is: it holds
// this repository's mise.toml and mise.lock, whole, so that a fixture
// runs with every tool this repository builds with, as it is locked.
func Own(t testing.TB, dir string) {
	t.Helper()
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"mise.toml", "mise.lock"} {
		content, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		testfiles.Write(t, filepath.Join(dir, file), string(content))
	}
}

// Caddy adds the official native release the tests of a service run. It
// can stand alone or accompany Go's pins; the sandbox service's tests and
// the acceptance specs share the same archive checksums, never a host
// installation.
func Caddy(t testing.TB, dir string) {
	add(t, dir, "caddy", `"http:caddy"`)
}

// Node adds the pinned Node distribution (including its npm), alone or beside
// another ecosystem's pins, for the real JavaScript framework proofs.
func Node(t testing.TB, dir string) {
	add(t, dir, "node", "[tools.node")
}

// Yarn adds the pinned Yarn: its own npm package, by mise's npm backend
// as a project pins it, with the lock mise keeps of its packages beside
// mise.lock. Node, which runs it, is Own's.
func Yarn(t testing.TB, dir string) {
	add(t, dir, "yarn", "[tools.yarn")
}

// ProtocGenEs adds protoc-gen-es, Buf's generator of TypeScript: its own
// npm package, by mise's npm backend under the name a Buf template runs
// it by, with the lock mise keeps of its packages beside mise.lock. Node,
// which runs it, and Buf are Own's. This repository generates no
// TypeScript, and pins no protoc-gen-es of its own.
func ProtocGenEs(t testing.TB, dir string) {
	add(t, dir, "protoc-gen-es", "[tools.protoc-gen-es")
}

// Crossplane adds the Crossplane project's command line, which builds a
// Configuration into a package and validates its examples
// (plugins/crossplane). This repository holds no Configuration, so it
// pins none: only a fixture that builds one does.
func Crossplane(t testing.TB, dir string) {
	add(t, dir, "crossplane", "[tools.crossplane")
}

// Helm adds the pinned Helm release, alone or beside another
// ecosystem's pins, for the Helm plugin's specs: this repository holds
// no chart, and pins no Helm of its own.
func Helm(t testing.TB, dir string) {
	add(t, dir, "helm", "[tools.helm")
}

// Dotnet adds the pinned .NET SDK, Microsoft's own archive held to its
// checksum, for the .NET plugin's specs: this repository holds no .NET
// project, and pins no SDK of its own.
func Dotnet(t testing.TB, dir string) {
	add(t, dir, "dotnet", `[tools."http:dotnet"`)
}

// Uv adds the pinned uv and the Python it installs with, each its
// project's own release archive held to its checksum, for the uv and
// pytest plugins' specs: this repository holds no Python project, and
// pins neither.
func Uv(t testing.TB, dir string) {
	Python(t, dir)
	add(t, dir, "uv", `[tools."http:uv"`)
}

// Python adds the interpreter used by uv and native Node builds.
func Python(t testing.TB, dir string) {
	add(t, dir, "python", "[tools.python")
}

// Pnpm adds the pinned pnpm, its project's own release held to its
// checksum, beside Node, which runs what it installs.
func Pnpm(t testing.TB, dir string) {
	add(t, dir, "pnpm", "[tools.pnpm")
}

// Maven adds the pinned JDK and Maven, Eclipse Temurin's and Apache's
// own archives held to their checksums, Maven pinned by its name as a
// project pins it, for the Maven plugin's specs: this repository holds
// no Maven project, and pins neither.
func Maven(t testing.TB, dir string) {
	add(t, dir, "maven", `[tools."http:java"`)
}

// otherPins are the pins of the other ecosystems' tools, held by this
// package: they are built into it, and are not looked for. The lock mise
// keeps beside a mise.lock is in a directory named for mise (.mise), so
// every file is built in, those of such a directory among them.
//
//go:embed all:testdata
var otherPins embed.FS

func add(t testing.TB, dir, tool, marker string) {
	t.Helper()
	for _, file := range []string{"mise.toml", "mise.lock"} {
		pinned, err := fs.ReadFile(otherPins, path.Join("testdata", tool, file))
		if err != nil {
			t.Fatal(err)
		}
		existing, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(existing) > 0 {
			if strings.Contains(string(existing), marker) {
				t.Fatalf("fixture already pins %s", tool)
			}
			if file == "mise.lock" {
				_, section, ok := strings.Cut(string(pinned), "[[tools.")
				if !ok {
					t.Fatalf("%s fixture has no tool lock", tool)
				}
				pinned = []byte("[[tools." + section)
			}
		}
		testfiles.Write(t, filepath.Join(dir, file), string(existing)+"\n"+string(pinned))
	}
	// The lock mise keeps beside mise.lock of a tool's packages, where the
	// tool has one.
	beside := path.Join("testdata", tool, ".mise")
	err := fs.WalkDir(otherPins, beside, func(at string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(otherPins, at)
		if err != nil {
			return err
		}
		testfiles.Write(t, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(at, path.Join("testdata", tool)+"/"))), string(content))
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

// Gib pins gib for the gib plugin's specs, by its own release archives
// under the name its actions run it by. It names where gib comes from in
// a [tool_alias] table of its own, so it pins a fixture that pins nothing
// else: this repository's pins have that table already.
func Gib(t testing.TB, dir string) {
	add(t, dir, "gib", "[tools.gib")
}

// OpenAPIGenerator adds openapi-generator's own jar and the Java that
// runs it, with the variable that puts the jar on Java's class path for
// an action that names the tool, for the openapi-generator plugin's
// proofs. The Go it formats with is Go's pin.
func OpenAPIGenerator(t testing.TB, dir string) {
	add(t, dir, "openapi-generator", "[tools.openapi-generator")
}

// Sqlc pins sqlc, by its own release archives, for the specs of a
// generator an entity writes by hand in its catalog file. It names where
// sqlc comes from in a [tool_alias] table of its own, as Gib does.
func Sqlc(t testing.TB, dir string) {
	add(t, dir, "sqlc", "[tools.sqlc")
}

// DocGenerator pins protoc-gen-doc under the name doc-generator, a
// generator the Buf plugin does not know, furnished by a pin of another
// name, for the specs of a template whose generator Buf finds on PATH.
func DocGenerator(t testing.TB, dir string) {
	add(t, dir, "doc-generator", "[tools.doc-generator")
}

// ControllerGen pins controller-gen, Kubernetes' generator of deep
// copies, for the spec of a directive that runs a pinned tool in place.
func ControllerGen(t testing.TB, dir string) {
	add(t, dir, "controller-gen", "[tools.controller-gen")
}

// Protobuf makes a directory a repository of protobuf that Buf generates
// Go and Connect from, pinned as this repository pins buf, protoc-gen-go
// and protoc-gen-connect-go, and nothing else: each tool's section of
// this repository's lock, as Own gives it, whole, and the backend it
// names for it, so that a version is written down once.
func Protobuf(t testing.TB, dir string) {
	t.Helper()
	own := t.TempDir()
	Own(t, own)
	lock, err := os.ReadFile(filepath.Join(own, "mise.lock"))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(string(lock), "[[tools.")
	pins, aliases, sections := "[tools]\n", "[tool_alias]\n", header
	for _, tool := range []string{"buf", "protoc-gen-go", "protoc-gen-connect-go"} {
		section := lockSection(t, string(lock), tool)
		said := map[string]string{}
		for _, line := range strings.Split(section, "\n") {
			if key, value, is := strings.Cut(line, " = "); is && (key == "version" || key == "backend") {
				said[key] = value
			}
		}
		pins += tool + " = " + said["version"] + "\n"
		aliases += tool + " = " + said["backend"] + "\n"
		sections += "[[tools." + tool + "]]\n" + section
	}
	testfiles.Write(t, filepath.Join(dir, "mise.toml"), pins+"\n"+aliases)
	testfiles.Write(t, filepath.Join(dir, "mise.lock"), sections)
}

// lockSection is a tool's section of a lock, after its [[tools.<tool>]]
// line, up to the next tool's.
func lockSection(t testing.TB, lock, tool string) string {
	t.Helper()
	_, section, found := strings.Cut(lock, "[[tools."+tool+"]]\n")
	if !found {
		t.Fatalf("mise.lock pins no %s", tool)
	}
	if end := strings.Index(section, "\n[[tools."); end >= 0 {
		section = section[:end+1]
	}
	return section
}
