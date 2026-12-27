package program

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// Write into a fresh root before bringing any worker trees (which may
// contain symlinks). Never replace an earlier input, even on a file
// system that folds names differently from the grid.
func writeInputs(ctx context.Context, root string, staged execution.Action) error {
	write := func(name string, content []byte, executable bool) error {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("program input %q is outside its root", name)
		}
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if executable {
			mode = 0o755
		}
		file, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = file.Write(content)
		closed := file.Close()
		if err != nil {
			return err
		}
		return closed
	}
	copyFiles := func(from, into string, files []string) error {
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := filepath.Join(from, filepath.FromSlash(file))
			_, _, executable, err := staged.Files.File(at)
			if err != nil {
				return err
			}
			content, err := staged.Files.Content(at)
			if err != nil {
				return err
			}
			if err := write(filepath.Join(into, filepath.FromSlash(file)), content, executable); err != nil {
				return err
			}
		}
		return nil
	}
	if err := copyFiles(staged.Root, "", staged.Inputs); err != nil {
		return err
	}
	for into, group := range staged.Copies {
		for name, file := range group.Written {
			if err := write(filepath.Join(filepath.FromSlash(into), filepath.FromSlash(name)), file.Content, file.Executable); err != nil {
				return err
			}
		}
		if err := copyFiles(group.From, filepath.FromSlash(into), group.Files); err != nil {
			return err
		}
	}
	for name, file := range staged.Written {
		if err := write(filepath.FromSlash(name), file.Content, file.Executable); err != nil {
			return err
		}
	}
	return nil
}
