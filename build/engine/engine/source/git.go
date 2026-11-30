package source

import "path"

// resolved is a path a git file names, relative to the directory it is
// in where it is not absolute.
func resolved(directory, named string) string {
	if path.IsAbs(named) {
		return path.Clean(named)
	}
	return path.Join(directory, named)
}
