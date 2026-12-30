package services

import (
	"archive/tar"
	"context"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/moby/moby/client"
)

const programRoot = "/runtime/root"

func programCommand(p *runnerv1.RunnerProgram, command []string, service bool) []string {
	up, _ := filepath.Rel("/"+p.Directory, "/")
	args := []string{BridgePath, "at", path.Join(programRoot, p.Directory), "run", programRoot, filepath.ToSlash(up)}
	if service {
		args = append(args, confine.Program)
	}
	return append(append(args, "--"), command...)
}

// A separate anonymous volume keeps program inputs out of the socket
// volume mounted by downstream services. Stream large runtimes directly.
func (s *session) upload(ctx context.Context, id string, p *runnerv1.RunnerProgram) error {
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	setup, found, err := confine.ActionAt(root, ".")
	if err != nil {
		return err
	}
	if !found || setup.Root != "" {
		return fmt.Errorf("missing or incompatible prepared service setup in %s", p.Root)
	}
	if err := checkExecutable(root, p, setup); err != nil {
		return err
	}
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := writeProgram(writer, root)
		writer.CloseWithError(err)
		done <- err
	}()
	_, err = s.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/runtime", Content: reader})
	reader.Close()
	archiveErr := <-done
	if err != nil {
		return err
	}
	return archiveErr
}

func writeProgram(dst io.Writer, root *os.Root) error {
	out := tar.NewWriter(dst)
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h := &tar.Header{Name: path.Join("root", name)}
		switch {
		case info.IsDir():
			h.Typeflag = tar.TypeDir
			h.Mode = 0777
		case info.Mode().IsRegular():
			h.Mode = 0444
			if info.Mode()&0111 != 0 {
				h.Mode = 0555
			}
			h.Size = info.Size()
			h.Typeflag = tar.TypeReg
		case info.Mode()&fs.ModeSymlink != 0:
			if _, err := root.Stat(name); err != nil {
				return fmt.Errorf("resolve service input %s: %w", name, err)
			}
			target, err := root.Readlink(name)
			if err != nil {
				return err
			}
			if path.IsAbs(target) || !fs.ValidPath(path.Join(path.Dir(name), target)) {
				return fmt.Errorf("service input link %s leaves its prepared root", name)
			}
			h.Typeflag = tar.TypeSymlink
			h.Linkname = target
		default:
			return fmt.Errorf("unsupported service input %s", name)
		}
		if err := out.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(out, file)
		return err
	})
	if err != nil {
		return err
	}
	return out.Close()
}

// Check each parent before opening a prepared root or removing staged inputs.
func checkDirectories(names ...string) error {
	for _, name := range names {
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("expected a private service directory at %s", name)
		}
	}
	return nil
}

var errDarwin = errors.New("a macOS service executable cannot run in a Linux container")

// Inspect only the prepared command. Other artifacts in a multi-platform
// project may legitimately target different operating systems.
func checkExecutable(root *os.Root, p *runnerv1.RunnerProgram, setup confine.Action) error {
	word := p.Arguments[0]
	var candidates []string
	switch {
	case strings.HasPrefix(word, "~/"):
		candidates = []string{path.Join(setup.Home, word[2:])}
	case strings.Contains(word, "/"):
		candidates = []string{path.Join(p.Directory, word)}
	default:
		for _, v := range setup.Environment {
			if v.Name != "PATH" {
				continue
			}
			for _, dir := range strings.Split(strings.Join(v.Parts, programRoot), ":") {
				if rel, ok := strings.CutPrefix(dir, programRoot+"/"); ok {
					candidates = append(candidates, path.Join(rel, word))
				}
			}
		}
	}
	for _, name := range candidates {
		f, err := root.Open(name)
		if err != nil {
			continue
		}
		var data [4]byte
		_, err = io.ReadFull(f, data[:])
		f.Close()
		if err != nil {
			continue
		}
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			switch order.Uint32(data[:]) {
			case macho.Magic32, macho.Magic64, macho.MagicFat:
				return fmt.Errorf("%s: %w", name, errDarwin)
			}
		}
		break
	}
	return nil
}
