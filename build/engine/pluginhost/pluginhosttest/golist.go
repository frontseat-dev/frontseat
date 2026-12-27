package pluginhosttest

import (
	"bytes"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
)

// GoListed is what the Go plugin's evaluation of a module prints, as
// `go list -f` writes it there (plugins/go/src/listed.rs), for files that
// say no build constraint and embed nothing: for a test of what is
// planned from it where no go command runs. Files are the module's, by
// their paths beneath it, its go.mod among them; at is the module's
// directory as the evaluation names it, beneath the one root every
// action runs at.
//
// A package embeds each file a //go:embed line of a file that is no
// test's names outright, where the file is there: no pattern is read.
//
// A directory the go command looks in that holds a Go file is a package,
// named by the package clause of its first file that is no test's; one
// named main is a program, its target named for the last element of its
// import path. A file whose name ends _test.go is a test file, an
// external one where its package clause ends _test, listed after the
// rest, as the go command lists them. What a directory named testdata,
// one named with _ or ., or a module nested in this one holds is no
// package of it.
func GoListed(files map[string]string, at string) []byte {
	module, packages := goPackages(files)
	var out bytes.Buffer
	for _, held := range packages {
		importPath, there := held.at(module, at)
		said(&out, "D", there)
		said(&out, "N", held.name)
		if len(held.sources) > 0 {
			said(&out, "I", importPath)
		}
		for _, embedded := range held.embeds {
			said(&out, "E", embedded)
		}
		for _, tests := range [][]string{held.tests, held.xtests} {
			for _, test := range tests {
				said(&out, "F", test)
			}
		}
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// said writes one thing an evaluation says: its letter, the value and
// the NUL that ends it.
func said(out *bytes.Buffer, letter, value string) {
	out.WriteString(letter)
	out.WriteString(value)
	out.WriteByte(0)
}

// GoGraphed is what the Go plugin's evaluation of what a module is built
// of, whole, prints (`evaluate/graph/…`, plugins/go/src/graph.rs), of the
// same files as GoListed and read the same: each package of the module,
// named by the pattern listed, each built again with its tests, and its
// external tests, as the go command lists them (load.TestPackagesFor). No import is resolved here, so each package is
// said to be incomplete, as the go command says one whose imports it
// could not load: the module keeps today's actions, as a module does
// whose graph lists what it could not load.
func GoGraphed(files map[string]string, at, platform string) []byte {
	module, packages := goPackages(files)
	var out bytes.Buffer
	write := func(id, test, forTest, name, there string, sources, more, embeds []string) {
		out.WriteString("P")
		out.WriteString(id)
		out.WriteString(test)
		out.WriteString("\x00L\x00")
		if forTest != "" {
			said(&out, "Q", forTest)
		}
		said(&out, "N", name)
		out.WriteString("!\x00")
		said(&out, "M", module)
		out.WriteString("m\x00")
		said(&out, "D", there)
		said(&out, "O", platform)
		for _, files := range [][]string{sources, more} {
			for _, source := range files {
				said(&out, "g", source)
			}
		}
		// Each file it embeds is named outright: its pattern is its name.
		for _, embedded := range embeds {
			said(&out, "e", embedded)
		}
		for _, embedded := range embeds {
			said(&out, "E", embedded)
		}
		out.WriteByte('\n')
	}
	for _, held := range packages {
		importPath, there := held.at(module, at)
		write(importPath, "", "", held.name, there, held.sources, nil, held.embeds)
		test := " [" + importPath + ".test]"
		if len(held.tests) > 0 {
			write(importPath, test, importPath, held.name, there, held.sources, held.tests, held.embeds)
		}
		if len(held.xtests) > 0 {
			write(importPath+"_test", test, importPath, held.name+"_test", there, held.xtests, nil, nil)
		}
	}
	return out.Bytes()
}

// goPackage is a package of a module as GoListed and GoGraphed read it.
type goPackage struct {
	dir     string
	name    string
	sources []string
	tests   []string
	xtests  []string
	embeds  []string
}

// at is a package's import path, and its directory as an evaluation
// names it.
func (p *goPackage) at(module, at string) (importPath, there string) {
	if p.dir == "" {
		return module, at
	}
	return module + "/" + p.dir, at + "/" + p.dir
}

// goPackages reads a module's files: its path, and its packages by their
// directories, each one's files sorted.
func goPackages(files map[string]string) (string, []*goPackage) {
	module := ""
	for _, line := range strings.Split(files["go.mod"], "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			module = strings.TrimSpace(name)
		}
	}
	packages := map[string]*goPackage{}
	nested := map[string]bool{}
	for file := range files {
		if dir := path.Dir(file); path.Base(file) == "go.mod" && dir != "." {
			nested[dir] = true
		}
	}
	for file, content := range files {
		dir, name := path.Split(file)
		dir = strings.TrimSuffix(dir, "/")
		if !strings.HasSuffix(name, ".go") || passedBy(dir, name, nested) {
			continue
		}
		held := packages[dir]
		if held == nil {
			held = &goPackage{dir: dir}
			packages[dir] = held
		}
		clause := ""
		for _, line := range strings.Split(content, "\n") {
			if word, ok := strings.CutPrefix(strings.TrimSpace(line), "package "); ok {
				clause = strings.TrimSpace(word)
				break
			}
		}
		if strings.HasSuffix(name, "_test.go") {
			if strings.HasSuffix(clause, "_test") {
				held.xtests = append(held.xtests, name)
			} else {
				held.tests = append(held.tests, name)
			}
			if held.name == "" {
				held.name = strings.TrimSuffix(clause, "_test")
			}
			continue
		}
		held.sources = append(held.sources, name)
		held.name = clause
		for _, line := range strings.Split(content, "\n") {
			named, ok := strings.CutPrefix(strings.TrimSpace(line), "//go:embed ")
			if !ok {
				continue
			}
			for _, embedded := range strings.Fields(named) {
				if _, there := files[path.Join(dir, embedded)]; there && !slices.Contains(held.embeds, embedded) {
					held.embeds = append(held.embeds, embedded)
				}
			}
		}
	}
	listed := make([]*goPackage, 0, len(packages))
	for _, held := range packages {
		sort.Strings(held.sources)
		sort.Strings(held.tests)
		sort.Strings(held.xtests)
		sort.Strings(held.embeds)
		listed = append(listed, held)
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].dir < listed[j].dir })
	return module, listed
}

// passedBy says whether the go command passes a Go file by: one named
// with _ or ., or in a directory so named, named testdata, or of a
// module nested in this one.
func passedBy(dir, name string, nested map[string]bool) bool {
	if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
		return true
	}
	if dir == "" {
		return false
	}
	parts := strings.Split(dir, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, "_") || strings.HasPrefix(part, ".") || part == "testdata" || nested[strings.Join(parts[:i+1], "/")] {
			return true
		}
	}
	return false
}

// GoAnswered is what the Go plugin's evaluation run with these arguments
// prints of a module's files: what it is built of, whole (GoGraphed),
// where it asks of what its packages are built with (`-deps`); else what
// its packages are (GoListed). Where a shell runs the listing, a module's
// first listing, it says first each Go file given whose line begins
// `//go:generate` and a space or a tab (GoDirected).
func GoAnswered(arguments []string, label string, files map[string]string, at string) []byte {
	var out bytes.Buffer
	if len(arguments) > 0 && arguments[0] == "sh" {
		out.Write(GoDirected(files))
	}
	if slices.Contains(arguments, "-deps") {
		out.Write(GoGraphed(files, at, strings.Replace(path.Base(label), "-", "/", 1)))
	} else {
		out.Write(GoListed(files, at))
	}
	return out.Bytes()
}

// GoDirected is what the Go plugin's first listing of a module says, before
// any package, of each Go file of the module that holds a line the go
// command takes for a directive (`go:generate` and a space or a tab, at
// the line's start): `W`, its path as find names it beneath the module,
// and a NUL, in the order of their paths.
func GoDirected(files map[string]string) []byte {
	// Most modules hold none, and are said with nothing made.
	any := false
	for _, content := range files {
		any = any || strings.Contains(content, "//go:generate")
	}
	if !any {
		return nil
	}
	var out bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if path.Ext(name) != ".go" {
			continue
		}
		for line := range strings.SplitSeq(files[name], "\n") {
			if strings.HasPrefix(line, "//go:generate ") || strings.HasPrefix(line, "//go:generate\t") {
				said(&out, "W", "./"+name)
				break
			}
		}
	}
	return out.Bytes()
}
