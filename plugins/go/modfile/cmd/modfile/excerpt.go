package main

import (
	"bytes"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// excerpt consumes one owned input frame. Like cmd/go/internal/load's
// testFuncs.load, parse the complete file and retain test signatures.
// Examples need their bodies and output comments. Frontseat also searches
// raw source for Go directives, including lines inside raw strings.
func excerpt(src []byte) []byte {
	if bytes.Contains(src, []byte("//go:")) {
		return src
	}
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return src
	}
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "C" {
			return src
		}
	}
	file := set.File(f.Package)
	for i, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		// A following declaration on the same line may have a diagnostic
		// whose column depends on this function's body.
		if strings.HasPrefix(fn.Name.Name, "Example") ||
			i+1 < len(f.Decls) && file.Line(fn.End()) == file.Line(f.Decls[i+1].Pos()) {
			return src
		}
	}
	for _, group := range f.Comments {
		for _, c := range group.List {
			if _, ok := ast.ParseDirective(c.Slash, c.Text); ok ||
				strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*line ") ||
				strings.HasPrefix(c.Text, "//extern ") || strings.HasPrefix(c.Text, "//export ") ||
				constraint.IsPlusBuild(c.Text) {
				return src
			}
		}
	}

	// Parsed Go cannot contain NUL. Mark elided bytes in place and
	// compact once, retaining newlines for subsequent diagnostics.
	for _, group := range f.Comments {
		for _, c := range group.List {
			if c.Slash < f.Name.End() || !strings.HasPrefix(c.Text, "//") {
				continue
			}
			start := file.Offset(file.LineStart(file.Line(c.Slash)))
			at := file.Offset(c.Slash)
			if len(bytes.TrimSpace(src[start:at])) == 0 {
				// The scanner strips carriage returns from Comment.Text.
				end := bytes.IndexByte(src[at:], '\n')
				if end < 0 {
					end = len(src) - at
				}
				clear(src[start : at+end])
			}
		}
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
			body := src[file.Offset(fn.Body.Lbrace)+1 : file.Offset(fn.Body.Rbrace)]
			for i, b := range body {
				if b != '\n' {
					body[i] = 0
				}
			}
		}
	}
	return slices.DeleteFunc(src, func(b byte) bool { return b == 0 })
}
