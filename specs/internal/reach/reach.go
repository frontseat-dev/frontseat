// Package reach reads what the functions of one directory of Go source
// name, from the source: for each function and method declared there,
// and each variable of the package, the names its declaration says. A
// name is read by its spelling alone, so a method is every method of
// that name, whatever its receiver, and a local variable that shares a
// declared name is taken for it: what reach says a function reaches is
// never less than what it does, and may be more.
//
// The gate reads by it which specs read the repository whole (gate
// chosen), and the architecture test which functions read the
// repository's root at all.
package reach

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WholeTree is the one function of the build specs (specs/checkout) that
// copies the repository whole into a spec's workspace: a spec that
// reaches it reads every file of the repository a clone holds.
const WholeTree = "ownCheckout"

// Package is what the declarations of one directory name.
type Package struct {
	// named is, by each declared name, what its declarations name: an
	// identifier by its spelling, and a selector of an identifier as it
	// is written (testmodule.Root) beside its two names.
	named map[string]map[string]bool
	// Tests are the package's top-level tests, by name, sorted.
	Tests []string
}

// Read reads every Go file of a directory, and none beneath it: its
// tests' too, where tests says so.
func Read(dir string, tests bool) (Package, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return Package{}, err
	}
	read := Package{named: map[string]map[string]bool{}}
	for _, name := range files {
		if !tests && strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			return Package{}, err
		}
		if err := read.add(name, source); err != nil {
			return Package{}, err
		}
	}
	slices.Sort(read.Tests)
	return read, nil
}

// Source is Read of files given by name and content: a fixture's.
func Source(files map[string]string) (Package, error) {
	read := Package{named: map[string]map[string]bool{}}
	for name, content := range files {
		if err := read.add(name, []byte(content)); err != nil {
			return Package{}, err
		}
	}
	slices.Sort(read.Tests)
	return read, nil
}

func (p *Package) add(name string, source []byte) error {
	file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, declared := range file.Decls {
		switch declared := declared.(type) {
		case *ast.FuncDecl:
			p.names(declared.Name.Name, declared)
			if declared.Recv == nil && isTest(declared) {
				p.Tests = append(p.Tests, declared.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range declared.Specs {
				if values, ok := spec.(*ast.ValueSpec); ok {
					for _, each := range values.Names {
						p.names(each.Name, values)
					}
				}
			}
		}
	}
	return nil
}

// names adds what a declaration names to a name's.
func (p *Package) names(name string, declaration ast.Node) {
	named := p.named[name]
	if named == nil {
		named = map[string]bool{}
		p.named[name] = named
	}
	ast.Inspect(declaration, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.Ident:
			named[node.Name] = true
		case *ast.SelectorExpr:
			if of, ok := node.X.(*ast.Ident); ok {
				named[of.Name+"."+node.Sel.Name] = true
			}

		}
		return true
	})
}

// isTest is whether a function is a test as go test finds one: named
// Test, then nothing or what does not begin in lower case, given a
// *testing.T alone.
func isTest(function *ast.FuncDecl) bool {
	rest, ok := strings.CutPrefix(function.Name.Name, "Test")
	if first, _ := utf8.DecodeRuneInString(rest); !ok || (rest != "" && unicode.IsLower(first)) {
		return false
	}
	params := function.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	selector, ok := star.X.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "T"
}

// Reaches is whether a declared name, or what it names of what is
// declared, through any number of them, names what is asked: a declared
// name or a selector as written (testmodule.Root).
func (p Package) Reaches(from, asked string) bool {
	seen := map[string]bool{from: true}
	for next := []string{from}; len(next) > 0; {
		name := next[len(next)-1]
		next = next[:len(next)-1]
		for each := range p.named[name] {
			if each == asked {
				return true
			}
			if _, declared := p.named[each]; declared && !seen[each] {
				seen[each] = true
				next = append(next, each)
			}
		}
	}
	return false
}

// Naming is, sorted, each declared name whose own declarations name any
// of what is asked.
func (p Package) Naming(asked ...string) []string {
	var out []string
	for name, named := range p.named {
		if slices.ContainsFunc(asked, func(each string) bool { return named[each] }) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
