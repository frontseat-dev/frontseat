package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMetadataMatchesGoAndKeepsOriginLines(t *testing.T) {
	const raw = "module \"example.org/\\x61pp\"\n\ngo 1.23\nrequire (\n example.org/lib v1.2\n)\nreplace example.org/lib => \"../my lib\"\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "mod", "edit", "-json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var native struct {
		Module  struct{ Path string }
		Require []struct{ Path, Version string }
		Replace []struct{ New struct{ Path string } }
	}
	if err := json.Unmarshal(out, &native); err != nil {
		t.Fatal(err)
	}
	m := parse([]byte(raw))
	if m.Path != native.Module.Path || m.Line != 1 || m.Go != "1.23" || len(m.Require) != 1 || len(m.Replace) != 1 ||
		m.Require[0].Path != native.Require[0].Path || m.Require[0].Version != native.Require[0].Version || m.Require[0].Line != 5 ||
		m.Replace[0].Target != native.Replace[0].New.Path || m.Replace[0].Line != 7 {
		t.Fatalf("metadata %+v differs from go mod edit %s", m, out)
	}
}

func TestDuplicateModuleFailsAtSecondDirective(t *testing.T) {
	m := parse([]byte("module a\nmodule b\n"))
	if m.Error == "" || m.Line != 2 {
		t.Fatalf("%+v", m)
	}
}

func TestModuleMustNameAPath(t *testing.T) {
	if m := parse([]byte(`module ""`)); m.Error == "" {
		t.Fatalf("empty module accepted: %+v", m)
	}
	if m := parse([]byte(`module "example.org/app"`)); m.Error != "" {
		t.Fatal(m.Error)
	}
}

func batch(t *testing.T, args []string, files ...string) [][]byte {
	t.Helper()
	var input, output bytes.Buffer
	for _, file := range files {
		input.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(file))))
		input.WriteString(file)
	}
	if err := serve(&input, &output, args); err != nil {
		t.Fatal(err)
	}
	var values [][]byte
	for output.Len() != 0 {
		size := binary.LittleEndian.Uint32(output.Next(4))
		values = append(values, output.Next(int(size)))
	}
	if len(values) != len(files) {
		t.Fatal("wrong reply count")
	}
	return values
}

func TestEachManifestIsIndependentOfItsBatch(t *testing.T) {
	const file = "module example.org/app"
	first := batch(t, nil, file)
	together := batch(t, nil, "module a", file, "invalid")
	changed := batch(t, nil, "module b", file, "module c")
	if !bytes.Equal(first[0], together[1]) || !bytes.Equal(first[0], changed[1]) {
		t.Fatal("a neighbor affected the result")
	}
	if serve(bytes.NewReader([]byte{2, 0, 0, 0, 1}), &bytes.Buffer{}, nil) == nil {
		t.Fatal("accepted truncated input")
	}
}
