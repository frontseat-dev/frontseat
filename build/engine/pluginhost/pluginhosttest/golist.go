package pluginhosttest

import (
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
	var out strings.Builder
	for _, held := range packages {
		importPath, there := held.at(module, at)
		out.WriteString("D" + there + "\x00N" + held.name + "\x00")
		if len(held.sources) > 0 {
			out.WriteString("I" + importPath + "\x00")
		}
		for _, embedded := range held.embeds {
			out.WriteString("E" + embedded + "\x00")
		}
		for _, test := range slices.Concat(held.tests, held.xtests) {
			out.WriteString("F" + test + "\x00")
		}
		out.WriteString("\n")
	}
	return []byte(out.String())
}

// GoGraphed is what the Go plugin's evaluation of what a module is built
// of, whole, prints (`evaluate/graph/…`, plugins/go/src/graph.rs), of the
// same files as GoListed and read the same: each package of the module,
// named by the pattern listed, each built again with its tests, and its
// external tests, as the go command lists them (load.TestPackagesFor). No import is resolved here, so each package is
// said to be incomplete, as the go command says one whose imports it
// could not load: the module keeps today's actions, as a module does
// whose graph lists what it could not load.
func GoGraphed(files map[string]string, at string) []byte {
	module, packages := goPackages(files)
	var out strings.Builder
	write := func(id, forTest, name, there string, sources, embeds []string) {
		out.WriteString("P" + id + "\x00L\x00")
		if forTest != "" {
			out.WriteString("Q" + forTest + "\x00")
		}
		out.WriteString("N" + name + "\x00!\x00M" + module + "\x00m\x00D" + there + "\x00Olinux/amd64\x00")
		for _, source := range sources {
			out.WriteString("g" + source + "\x00")
		}
		// Each file it embeds is named outright: its pattern is its name.
		for _, embedded := range embeds {
			out.WriteString("e" + embedded + "\x00")
		}
		for _, embedded := range embeds {
			out.WriteString("E" + embedded + "\x00")
		}
		out.WriteString("\n")
	}
	for _, held := range packages {
		importPath, there := held.at(module, at)
		write(importPath, "", held.name, there, held.sources, held.embeds)
		test := " [" + importPath + ".test]"
		if len(held.tests) > 0 {
			tested := slices.Concat(held.sources, held.tests)
			write(importPath+test, importPath, held.name, there, tested, held.embeds)
		}
		if len(held.xtests) > 0 {
			write(importPath+"_test"+test, importPath, held.name+"_test", there, held.xtests, nil)
		}
	}
	return []byte(out.String())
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
// its packages are (GoListed).
func GoAnswered(arguments []string, files map[string]string, at string) []byte {
	if slices.Contains(arguments, "-deps") {
		return GoGraphed(files, at)
	}
	return GoListed(files, at)
}
