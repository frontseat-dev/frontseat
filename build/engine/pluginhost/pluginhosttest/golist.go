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
// import path. A file whose name ends _test.go is a test file. What a
// directory named testdata, one named with _ or ., or a module nested
// in this one holds is no package of it.
func GoListed(files map[string]string, at string) []byte {
	module := ""
	for _, line := range strings.Split(files["go.mod"], "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			module = strings.TrimSpace(name)
		}
	}
	type listed struct {
		name    string
		sources []string
		tests   []string
		embeds  []string
	}
	packages := map[string]*listed{}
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
			held = &listed{}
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
			held.tests = append(held.tests, name)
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
	directories := make([]string, 0, len(packages))
	for dir := range packages {
		directories = append(directories, dir)
	}
	sort.Strings(directories)
	var out strings.Builder
	for _, dir := range directories {
		held := packages[dir]
		sort.Strings(held.tests)
		importPath, there := module, at
		if dir != "" {
			importPath, there = module+"/"+dir, at+"/"+dir
		}
		out.WriteString("D" + there + "\x00N" + held.name + "\x00")
		if len(held.sources) > 0 {
			out.WriteString("I" + importPath + "\x00")
		}
		sort.Strings(held.embeds)
		for _, embedded := range held.embeds {
			out.WriteString("E" + embedded + "\x00")
		}
		for _, test := range held.tests {
			out.WriteString("F" + test + "\x00")
		}
		out.WriteString("\n")
	}
	return []byte(out.String())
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
