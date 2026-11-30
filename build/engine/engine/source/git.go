package source

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Git is the .git an action given the whole of its repository is staged
// with, as a tool reads a plain checkout's: its HEAD, its refs and
// packed-refs, its shallow list and its whole object store, and a config
// of [core] and [extensions] alone, made here. The common directory of a
// worktree is resolved, so the action sees one .git directory. Its own
// config, hooks, logs, index and what names other worktrees are never
// given: credentials and what runs stay outside. The whole object store
// is given, not only the objects a tool would read, which only the tool
// knows (GitVersioning reads a file of every commit it walks). An
// alternate object store, which lies outside the repository, is not
// given, and neither is what it holds.
type Git struct {
	// Written are its files that are written for it, by their paths
	// beneath .git, with what each holds: HEAD, packed-refs, shallow and
	// the config made here.
	Written map[string][]byte
	// Copied are its directories whose files are read where they are, by
	// their paths beneath .git: refs, objects, and reftable where the
	// repository keeps its refs so.
	Copied map[string]GitDirectory
}

// GitDirectory is a directory of a .git whose files are read where they
// are: From is the directory they are read from, and Files are each of
// them, relative to it.
type GitDirectory struct {
	From  string
	Files []string
}

// GitOf is the .git an action given the whole of a repository is staged
// with, made of the repository's own, dotgit: a directory, or a file
// that names one, as a worktree's .git does. Each file is read by read,
// by its absolute path, which says whether it is a file there; list
// returns the absolute paths of the files beneath a directory.
func GitOf(dotgit string, read func(at string) ([]byte, bool), list func(directory string) []string) (Git, error) {
	gitdir := dotgit
	if said, isFile := read(dotgit); isFile {
		named, ok := strings.CutPrefix(strings.TrimSpace(string(said)), "gitdir:")
		if !ok {
			return Git{}, fmt.Errorf("%s is a file that names no git directory", dotgit)
		}
		gitdir = resolved(path.Dir(dotgit), strings.TrimSpace(named))
	}
	common := gitdir
	if said, found := read(path.Join(gitdir, "commondir")); found {
		common = resolved(gitdir, strings.TrimSpace(string(said)))
	}
	head, found := read(path.Join(gitdir, "HEAD"))
	if !found {
		return Git{}, fmt.Errorf("%s has no HEAD: it is no git directory", gitdir)
	}
	config, _ := read(path.Join(common, "config"))
	made, refstorage, err := gitConfig(config)
	if err != nil {
		return Git{}, fmt.Errorf("%s: %w", path.Join(common, "config"), err)
	}
	out := Git{Written: map[string][]byte{"HEAD": head, "config": made}, Copied: map[string]GitDirectory{}}
	for _, small := range []string{"packed-refs", "shallow"} {
		if content, found := read(path.Join(common, small)); found {
			out.Written[small] = content
		}
	}
	directories := []string{"refs", "objects"}
	if refstorage == "reftable" {
		directories = append(directories, "reftable")
	}
	for _, directory := range directories {
		from := path.Join(common, directory)
		var files []string
		for _, at := range list(from) {
			rel, beneath := strings.CutPrefix(at, from+"/")
			// An alternate store lies outside the repository: what it
			// names is not given.
			if !beneath || directory == "objects" && rel == "info/alternates" {
				continue
			}
			files = append(files, rel)
		}
		if len(files) > 0 {
			out.Copied[directory] = GitDirectory{From: from, Files: files}
		}
	}
	return out, nil
}

// resolved is a path a git file names, relative to the directory it is
// in where it is not absolute.
func resolved(directory, named string) string {
	if path.IsAbs(named) {
		return path.Clean(named)
	}
	return path.Join(directory, named)
}

// gitConfig is the config a staged .git is given, made of a repository's
// own: its format's version and its extensions, which say how what is
// staged is to be read (objectformat, refstorage), and nothing else of
// it. It returns how the repository keeps its refs, too.
func gitConfig(own []byte) (made []byte, refstorage string, err error) {
	version := "0"
	var extensions [][2]string
	section := ""
	lines := bufio.NewScanner(bytes.NewReader(own))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			name, _, _ := strings.Cut(strings.Trim(line, "[]"), " ")
			section = strings.ToLower(strings.TrimSpace(name))
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch {
		case section == "core" && key == "repositoryformatversion":
			version = value
		case section == "extensions" && (key == "objectformat" || key == "refstorage"):
			extensions = append(extensions, [2]string{key, value})
			if key == "refstorage" {
				refstorage = strings.ToLower(value)
			}
		}
	}
	if err := lines.Err(); err != nil {
		return nil, "", err
	}
	plain := func(value string) bool { return value != "" && !strings.ContainsAny(value, "\"\\\n;#") }
	if !plain(version) {
		return nil, "", errors.New("its format's version is not one word")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[core]\n\trepositoryformatversion = %s\n\tbare = false\n", version)
	if len(extensions) > 0 {
		b.WriteString("[extensions]\n")
		for _, each := range extensions {
			if !plain(each[1]) {
				return nil, "", fmt.Errorf("its extension %s is not one word", each[0])
			}
			fmt.Fprintf(&b, "\t%s = %s\n", each[0], each[1])
		}
	}
	return []byte(b.String()), refstorage, nil
}
