package pattern

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// SharedNameAtMost is the most bytes a shared action's name may hold:
// a kind and what one entry of a lock is of.
const SharedNameAtMost = 1024

var name = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Name reports whether a plugin, action kind or option has a simple name.
func Name(value string) bool { return name.MatchString(value) }

// pieceName is what a piece of an action of a kind is named: the kind,
// lower-case [a-z0-9-], a slash and what piece it is, in letters,
// digits and "._~+@-/".
var pieceName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*/[A-Za-z0-9._~+@/-]+$`)

// CheckActionName validates the spelling used by plugin declarations and catalog inputs.
func CheckActionName(n string) error {
	_, piece, pieced := strings.Cut(n, "/")
	switch {
	case !pieced && !name.MatchString(n):
		return fmt.Errorf("the action name %q is not lower-case [a-z0-9-]", n)
	case !pieced:
		return nil
	case len(n) > SharedNameAtMost:
		return fmt.Errorf("the action name %.40q... is %d bytes, more than the %d allowed", n, len(n), SharedNameAtMost)
	case !pieceName.MatchString(n) || !Local(piece) || path.Clean(piece) != piece:
		return fmt.Errorf("the action name %q is not lower-case [a-z0-9-], nor a kind, a slash and the piece of it it is", n)
	}
	return nil
}
