package plan

import (
	"path"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// InputIndex belongs to one immutable action selection. It retains only
// repository paths and positions, never a request's mutable actions.
type InputIndex struct {
	// Each path heads a chain of readers. One-based offsets reserve zero
	// for the end and avoid allocating a slice for each individual file.
	byPath map[inputPath]int
	links  []readerLink
}
type readerLink struct{ action, next int }
type inputPath struct{ repository, name string }

func IndexInputs(actions []Action) *InputIndex {
	return indexInputs(declarations{roots: actions})
}

func indexInputs(actions declarations) *InputIndex {
	n := len(actions.roots) + len(actions.prerequisites)
	index := &InputIndex{byPath: make(map[inputPath]int, n), links: make([]readerLink, 0, n)}
	add := func(repo, name string, i int) {
		key := inputPath{repo, name}
		head := index.byPath[key]
		if head != 0 && index.links[head-1].action == i {
			return
		}
		index.links = append(index.links, readerLink{i, head})
		index.byPath[key] = len(index.links)
	}
	// A broad pattern anywhere in the group covers every narrower
	// candidate. Wait until all prefixes are known before indexing them.
	var prefixes []string
	group := func(repo, dir string, patterns []string, i int) {
		prefixes = prefixes[:0]
		for _, raw := range patterns {
			prefix, include := pattern.InputPrefix(raw)
			if !include {
				continue
			}
			if prefix == "" {
				add(repo, path.Clean(dir), i)
				return
			}
			prefixes = append(prefixes, prefix)
		}
		for _, prefix := range prefixes {
			if dir == "" || dir == "." {
				add(repo, path.Clean(prefix), i)
			} else {
				add(repo, path.Join(dir, prefix), i)
			}
		}
	}
	for i := range n {
		a := actions.at(i)
		for _, g := range a.Sources {
			group(a.Repository, g.Directory, g.Patterns, i)
		}
		for _, h := range a.Handed {
			group(h.Repository, h.Root, h.Patterns, i)
		}
		for _, file := range a.WorkspaceFiles {
			add(a.Repository, path.Clean(file), i)
		}
	}
	return index
}

// Readers checks the declarations of candidates using the normal selection
// rules. Include the path itself because "dir/**" may also match "dir".
// Changes from a snapshot are canonical repository-relative names.
func (index *InputIndex) Readers(actions []Action, files Changes) map[int]bool {
	return index.readers(declarations{roots: actions}, files, nil, ReaderChecks{})
}

// ReaderChecks is scoped to one comparison. Confirmed identifies a
// full source staged and reported by the previous successful action.
// Changed can defer a declared input for projection comparison.
type ReaderChecks struct {
	Confirmed func(int, string, string) bool
	Changed   func(int, string, string) bool
}

// A deferred input must not hide another edit that requires the full action.
func (index *InputIndex) readers(actions declarations, files Changes, position func(int) (int, bool), checks ReaderChecks) map[int]bool {
	var readers map[int]bool
	for repo, names := range files {
		for j, name := range names {
			// Compare each candidate with this edit alone. A batch of edits
			// in disjoint projects should not compare every pair.
			one := Changes{repo: names[j : j+1]}
			// Different groups can index both the file and an ancestor.
			// Only defer each projection once for this particular edit.
			deferred := map[int]bool{}
			for {
				for head := index.byPath[inputPath{repo, name}]; head != 0; {
					link := index.links[head-1]
					head = link.next
					i := link.action
					pos := i
					if position != nil {
						var selected bool
						pos, selected = position(i)
						if !selected {
							continue
						}
					}
					if readers[pos] || deferred[pos] {
						continue
					}
					if checks.Confirmed == nil || !checks.Confirmed(pos, repo, names[j]) {
						if !one.Reads(*actions.at(i)) {
							continue
						}
						if checks.Changed != nil && !checks.Changed(pos, repo, names[j]) {
							deferred[pos] = true
							continue
						}
					}
					if readers == nil {
						readers = make(map[int]bool)
					}
					readers[pos] = true
				}
				if name == "." {
					break
				}
				if slash := strings.LastIndexByte(name, '/'); slash >= 0 {
					name = name[:slash]
				} else {
					name = "."
				}
			}
		}
	}
	return readers
}
