package release

import (
	"sort"
	"strings"
)

// recordFirst is the first line of a release record: what it is, and
// the form it is written in. A form a daemon does not read is no record.
const recordFirst = "frontseat release record 1"

// recordAtMost is the most a record is read from: a message longer is
// no record.
const recordAtMost = 64 << 10

// Committed is one repository of a workspace, by the workspace's name for
// it, at a commit.
type Committed struct {
	// Repository is the workspace's name for it; empty for a checkout a
	// daemon was given, which has none.
	Repository string
	// Commit is its commit, whole, in lower-case hexadecimal.
	Commit string
}

// Record is the workspace a release was planned in, as the message of
// each tag it writes says it: the repository tagged, and every other
// repository of the workspace, each at its commit. Nothing else: what
// the plugins and the settings were is today's on both sides of every
// comparison, and what a repository lists is in its commit.
type Record struct {
	// This is the repository the tag is of.
	This Committed
	// Others are the workspace's other repositories, in the order of
	// their names; none for a checkout a daemon was given.
	Others []Committed
}

// recordOf is the record of a plan's workspace, written in a tag of one
// of its repositories.
func recordOf(tagged string, commits map[string]string) Record {
	out := Record{This: Committed{Repository: tagged, Commit: commits[tagged]}}
	for repository, commit := range commits {
		if repository != tagged {
			out.Others = append(out.Others, Committed{Repository: repository, Commit: commit})
		}
	}
	sort.Slice(out.Others, func(i, j int) bool { return out.Others[i].Repository < out.Others[j].Repository })
	return out
}

// Text is the record as a tag's message holds it, exactly: its first
// line, an empty line, a line "this <commit> <name>" (the name left out
// where it has none) and a line "repository <commit> <name>" of each
// other repository, each ended by a line feed, and nothing else.
func (r Record) Text() string {
	var b strings.Builder
	b.WriteString(recordFirst + "\n\nthis " + r.This.Commit)
	if r.This.Repository != "" {
		b.WriteString(" " + r.This.Repository)
	}
	b.WriteString("\n")
	for _, other := range r.Others {
		b.WriteString("repository " + other.Commit + " " + other.Repository + "\n")
	}
	return b.String()
}

// Workspace is every repository the record names, this one first.
func (r Record) Workspace() []Committed {
	return append([]Committed{r.This}, r.Others...)
}

// ReadRecord reads a tag's message as a release record, strictly: it is
// a record only where it is exactly of the form Text writes, at most 64
// KiB, every commit whole in lower-case hexadecimal, every name distinct
// and in order, and its this line of the commit the tag names. Anything
// else is no record: a tag with no message, a message a person wrote, a
// later form, a record that does not fit its tag. No record is never a
// failure; what a record says is, as a tag is, its repository's word.
func ReadRecord(message, tagged string) (Record, bool) {
	if len(message) > recordAtMost || !strings.HasSuffix(message, "\n") {
		return Record{}, false
	}
	lines := strings.Split(strings.TrimSuffix(message, "\n"), "\n")
	if len(lines) < 3 || lines[0] != recordFirst || lines[1] != "" {
		return Record{}, false
	}
	var out Record
	seen := map[string]bool{}
	for i, line := range lines[2:] {
		fields := strings.Split(line, " ")
		var each Committed
		switch {
		case i == 0 && fields[0] == "this" && (len(fields) == 2 || len(fields) == 3):
			if len(fields) == 3 {
				each.Repository = fields[2]
			}
		case i > 0 && fields[0] == "repository" && len(fields) == 3:
			each.Repository = fields[2]
		default:
			return Record{}, false
		}
		each.Commit = fields[1]
		if !wholeCommit(each.Commit) || (i > 0 && !recordName(each.Repository)) || (i == 0 && each.Repository != "" && !recordName(each.Repository)) || seen[each.Repository] {
			return Record{}, false
		}
		seen[each.Repository] = true
		if i == 0 {
			out.This = each
			continue
		}
		if n := len(out.Others); n > 0 && out.Others[n-1].Repository >= each.Repository {
			return Record{}, false
		}
		out.Others = append(out.Others, each)
	}
	// A checkout a daemon was given is alone: it records no other.
	if out.This.Repository == "" && len(out.Others) > 0 {
		return Record{}, false
	}
	if out.This.Commit != tagged {
		return Record{}, false
	}
	return out, true
}

// wholeCommit is a commit written whole, in lower-case hexadecimal, as
// git writes one by SHA-1 or SHA-256.
func wholeCommit(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// recordName is a name a record gives a repository, as a workspace
// names one: one element of a path, neither "." nor "..", holding no
// separator, space, line or control character, so that a line reads one
// way and the name is never a place elsewhere.
func recordName(s string) bool {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\:") {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c == 0x7f {
			return false
		}
	}
	return true
}
