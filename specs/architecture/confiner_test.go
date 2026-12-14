package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// frontseat-confine is confine's and nothing else, so that what it does
// is what the measured record of what an action is given says
// (common/runner/given), and nothing beside the package: its directory holds main.go alone, which
// imports confine alone, by its own name, and whose main calls
// confine.Run and does nothing more, with no directive to the go command;
// and confine's holds exactly those source files, beside its tests, importing the
// standard library alone, which the Go release pins. A file
// of any other kind in either, assembly or an object to link, is refused
// too; what git ignores (a desktop's or an editor's own files) is not the
// repository's, and is passed by.
// It is read here, from the repository, and not by a test of the program,
// which is given no source to read.
func TestTheConfinerIsConfineAlone(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	program := filepath.Join(root, "cmd", "frontseat-confine")
	if files := filesIn(t, program); !slices.Equal(files, []string{"catalog-info.yaml", "go.mod", "go.sum", "main.go"}) {
		t.Fatalf("frontseat-confine's directory holds %v, want main.go alone, and its module's and its catalog's files", files)
	}
	if files := filesIn(t, filepath.Join(root, "common", "confine")); !slices.Equal(files, []string{"catalog-info.yaml", "confine.go", "confine_test.go", "doc.go", "go.mod", "go.sum", "program_test.go", "routes.go"}) {
		t.Fatalf("confine's directory holds %v, want only its two sources, their tests, its doc, and its module's and its catalog's files", files)
	}
	if err := confinerProblem(filepath.Join(program, "main.go")); err != "" {
		t.Fatal(err)
	}
	for _, source := range []string{"confine.go", "routes.go"} {
		if err := standardAlone(filepath.Join(root, "common", "confine", source)); err != "" {
			t.Fatal(err)
		}
	}
}

// standardAlone says what a file imports that is not of the standard
// library, or nothing.
func standardAlone(at string) string {
	file, err := parser.ParseFile(token.NewFileSet(), at, nil, parser.ImportsOnly)
	if err != nil {
		return err.Error()
	}
	for _, imported := range file.Imports {
		path, _ := strconv.Unquote(imported.Path.Value)
		if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
			return filepath.Base(at) + " imports " + path + ", which is not of the standard library: the program would be more than confine"
		}
	}
	return ""
}

// The program's main is held to its one shape: each other shape is
// refused, and the program as it is passes.
func TestAConfinerThatDoesMoreIsRefused(t *testing.T) {
	t.Parallel()
	good := "package main\n\nimport \"github.com/frontseat-dev/frontseat/common/confine\"\n\nfunc main() { confine.Run() }\n"
	for way, source := range map[string]string{
		"as it is":                 good,
		"importing more":           strings.Replace(good, "import \"", "import _ \"os\"\nimport \"", 1),
		"importing it as another":  strings.Replace(good, "import \"", "import c \"", 1),
		"with a directive":         strings.Replace(good, "package main", "//go:debug madvdontneed=1\npackage main", 1),
		"declaring more":           good + "\nfunc init() {}\n",
		"doing more in main":       strings.Replace(good, "{ confine.Run() }", "{ println(); confine.Run() }", 1),
		"calling another Run":      strings.Replace(good, "confine.Run()", "a.b.Run()", 1),
		"with a statement no call": strings.Replace(good, "{ confine.Run() }", "{ _ = 1 }", 1),
		"calling Run with more":    strings.Replace(good, "confine.Run()", "confine.Run(1)", 1),
		"with a line directive":    strings.Replace(good, "func main()", "/*line x.go:1*/ func main()", 1),
	} {
		at := filepath.Join(t.TempDir(), "main.go")
		if err := os.WriteFile(at, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		problem := confinerProblem(at)
		if way == "as it is" && problem != "" {
			t.Errorf("the program as it is is refused: %s", problem)
		}
		if way != "as it is" && problem == "" {
			t.Errorf("a main.go %s passed", way)
		}
	}
}

// confinerProblem says what of a main.go is more than a call of
// confine.Run, or nothing.
func confinerProblem(at string) string {
	file, err := parser.ParseFile(token.NewFileSet(), at, nil, parser.ParseComments)
	if err != nil {
		return err.Error()
	}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, "//go:") || strings.HasPrefix(comment.Text, "//line") || strings.HasPrefix(comment.Text, "/*line") {
				return "main.go holds a directive to the go command: " + comment.Text
			}
		}
	}
	if len(file.Imports) != 1 || file.Imports[0].Name != nil {
		return "main.go imports something other than confine, by its own name, alone"
	}
	if path, _ := strconv.Unquote(file.Imports[0].Path.Value); path != module+"/common/confine" {
		return "main.go imports " + path + ", not confine"
	}
	if len(file.Decls) != 2 {
		return "main.go declares more than its import and main"
	}
	main, is := file.Decls[1].(*ast.FuncDecl)
	if !is || main.Name.Name != "main" || main.Recv != nil || main.Body == nil || len(main.Body.List) != 1 {
		return "main.go's second declaration is not a main of one statement"
	}
	statement, is := main.Body.List[0].(*ast.ExprStmt)
	if !is {
		return "main's one statement is not a call"
	}
	run, is := statement.X.(*ast.CallExpr)
	if !is || len(run.Args) != 0 {
		return "main's one statement is not a call of nothing"
	}
	selector, is := run.Fun.(*ast.SelectorExpr)
	if !is || selector.Sel.Name != "Run" {
		return "main calls something other than Run"
	}
	if name, is := selector.X.(*ast.Ident); !is || name.Name != "confine" {
		return "main calls a Run other than confine's"
	}
	return ""
}

// filesIn are the names of the files of a directory, of every kind, but
// those git ignores, which are no part of the repository.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if root := repositoryRoot(t); !checkout(root) {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		matcher := untracked(t, root)
		var out []string
		for _, entry := range entries {
			if !matcher.Match(append(strings.Split(filepath.ToSlash(rel), "/"), entry.Name()), entry.IsDir()) {
				out = append(out, entry.Name())
			}
		}
		return out
	}
	asked := exec.Command("git", "-C", dir, "check-ignore", "--stdin")
	asked.Stdin = strings.NewReader(strings.Join(names, "\n") + "\n")
	said, err := asked.Output()
	// check-ignore exits 1 where nothing is ignored.
	if err != nil {
		if exit, is := err.(*exec.ExitError); !is || exit.ExitCode() != 1 {
			t.Fatalf("asking git what it ignores in %s: %v", dir, err)
		}
	}
	ignored := strings.Fields(string(said))
	var out []string
	for _, name := range names {
		if !slices.Contains(ignored, name) {
			out = append(out, name)
		}
	}
	return out
}
