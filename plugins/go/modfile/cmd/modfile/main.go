// Command modfile reads length-prefixed manifests or Go test sources on stdin. Only the Go plugin
// interprets its reply. Positions refer to the original input, before Go
// canonicalizes versions or unquotes paths.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"golang.org/x/mod/modfile"
)

type requirement struct {
	Path, Version string
	Line          int
}
type replacement struct {
	Path, Version, Target, TargetVersion string
	Line                                 int
}
type manifest struct {
	Path, Go, Error string
	Line            int
	Require         []requirement
	Replace         []replacement
}

func parse(data []byte) manifest {
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		if list, ok := err.(modfile.ErrorList); ok && len(list) > 0 {
			return manifest{Error: list[0].Err.Error(), Line: list[0].Pos.Line}
		}
		return manifest{Error: err.Error()}
	}
	if f.Module == nil || f.Module.Mod.Path == "" {
		return manifest{Error: "the go.mod names no module"}
	}
	m := manifest{Path: f.Module.Mod.Path, Line: f.Module.Syntax.Start.Line, Require: []requirement{}, Replace: []replacement{}}
	if f.Go != nil {
		m.Go = f.Go.Version
	}
	for _, r := range f.Require {
		m.Require = append(m.Require, requirement{r.Mod.Path, r.Mod.Version, r.Syntax.Start.Line})
	}
	for _, r := range f.Replace {
		m.Replace = append(m.Replace, replacement{r.Old.Path, r.Old.Version, r.New.Path, r.New.Version, r.Syntax.Start.Line})
	}
	return m
}

func serve(in io.Reader, out io.Writer, argv []string) error {
	// An embedded manifest command can have no argv[0].
	excerpts := len(argv) == 2 && argv[1] == "--excerpt"
	if len(argv) > 1 && !excerpts {
		return fmt.Errorf("usage: modfile [--excerpt]")
	}
	var header [4]byte
	for {
		_, err := io.ReadFull(in, header[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(header[:])
		if n > 4<<20 {
			return fmt.Errorf("input exceeds 4 MiB")
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(in, data); err != nil {
			return err
		}
		var reply []byte
		if excerpts {
			reply = excerpt(data)
		} else {
			reply, err = json.Marshal(parse(data))
			if err != nil {
				return err
			}
		}
		binary.LittleEndian.PutUint32(header[:], uint32(len(reply)))
		if _, err := out.Write(header[:]); err != nil {
			return err
		}
		if _, err := out.Write(reply); err != nil {
			return err
		}
	}
}

func main() {
	if err := serve(os.Stdin, os.Stdout, os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
