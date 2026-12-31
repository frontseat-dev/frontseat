package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestExcerptBatchKeepsDeclarationsAndLineNumbers(t *testing.T) {
	const header = "// header\npackage p\nimport \"testing\" // inline\n"
	const first = header + "// first\nfunc TestOne(t *testing.T) {\n t.Log(\"}\")\n}\nfunc helper() { println(1) }\n"
	const second = header + "// different\nfunc TestOne(t *testing.T) {\n t.Log(func() int { return 7 }())\n}\nfunc helper() {}\n"
	const want = header + "\nfunc TestOne(t *testing.T) {\n\n}\nfunc helper() {}\n"
	for _, got := range batch(t, []string{"modfile", "--excerpt"}, first, second) {
		if string(got) != want {
			t.Fatalf("excerpt %q, want %q", got, want)
		}
	}
}

func TestExcerptPreservesFilesReadInFull(t *testing.T) {
	files := []string{
		"package p\nfunc ExampleFoo() { println(1) // Output: 1\n}\n",
		"package p\nfunc f() { println(1) }\nfunc broken(\n",
		"package p\nfunc f() {\n//go:generate echo x\n}\n",
		"package p\nfunc f() { _ = `//go:debug panicnil=1` }\n",
		"package p\nfunc f() {\n//line other.go:42\n}\n",
		"package p\nfunc f() { /*line other.go:42*/ println(1) }\n",
		"package p\n//tool:option\nfunc f() { println(1) }\n",
		"package p\n// #include <foo.h>\nimport \"C\"\nfunc f() { println(1) }\n",
	}
	for i, got := range batch(t, []string{"modfile", "--excerpt"}, files...) {
		if string(got) != files[i] {
			t.Errorf("changed %q to %q", files[i], got)
		}
	}
}

func TestExcerptMatchesGoListTest(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", []byte("module example.org/p\n\ngo 1.23\n"))
	write("p.go", []byte("package p\n"))
	list := func(data []byte, valid bool) []byte {
		t.Helper()
		write("p_test.go", data)
		cmd := exec.Command("go", "list", "-test", "-f", "{{.ImportPath}} {{.TestGoFiles}} {{.TestImports}} {{.Imports}}", ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		if (err == nil) != valid || !valid && !bytes.Contains(out, []byte("wrong signature for TestBad")) {
			t.Fatalf("go list -test: %v, %s", err, out)
		}
		return out
	}
	const prefix = "package p\nimport \"testing\"\n// helper\nfunc helper() {\n println(1)\n}\n"
	for _, tail := range []string{
		"func TestGood(t *testing.T) { t.Log(1) }\nfunc BenchmarkX(b *testing.B) {}\nfunc FuzzX(f *testing.F) {}\n",
		"func TestBad() { helper() }\n",
		"func earlier() { println(1) }; func TestBad() {}\n",
	} {
		raw := prefix + tail
		got := batch(t, []string{"modfile", "--excerpt"}, raw)[0]
		valid := !bytes.Contains([]byte(raw), []byte("TestBad"))
		if a, b := list([]byte(raw), valid), list(got, valid); !bytes.Equal(a, b) {
			t.Fatalf("original %q, excerpt %q", a, b)
		}
	}
}

func TestExcerptHandlesCarriageReturnsAndFinalComment(t *testing.T) {
	const src = "package p\r\n  // abc\rdef\r\nfunc f() { println(1) }\r\n// end"
	got := batch(t, []string{"modfile", "--excerpt"}, src)[0]
	if string(got) != "package p\r\n\nfunc f() {}\r\n" {
		t.Fatalf("got %q", got)
	}
}

func TestExcerptRejectsInvalidRequests(t *testing.T) {
	for _, args := range [][]string{{"modfile", "--bad"}, {"modfile", "--excerpt", "extra"}} {
		if serve(&bytes.Buffer{}, &bytes.Buffer{}, args) == nil {
			t.Fatal("accepted unexpected arguments")
		}
	}
	if serve(bytes.NewReader([]byte{1, 0, 0, 0}), &bytes.Buffer{}, []string{"modfile", "--excerpt"}) == nil {
		t.Fatal("accepted a truncated excerpt frame")
	}
}
