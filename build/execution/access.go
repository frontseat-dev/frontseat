package execution

import (
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Retain each observed name and its possible origins. Reads are
// grouped by kind, so their order relative to a mutation is unknown.
func expandAccessPaths(paths map[string][]string) (map[string][]string, map[string]string, bool) {
	pairs := paths["renamed"]
	if links := paths["linked"]; len(links) != 0 {
		// Moving a link or a containing directory can rebase its target.
		if len(pairs) != 0 {
			return nil, nil, false
		}
		pairs = links
	}
	if len(pairs) == 0 {
		return paths, nil, true
	}
	from := map[string]string{}
	if len(pairs)%2 != 0 {
		return nil, nil, false
	}
	for i := 0; i < len(pairs); i += 2 {
		src, dst := pairs[i], pairs[i+1]
		if !fs.ValidPath(src) || !fs.ValidPath(dst) || src == "." || dst == "." || from[dst] != "" {
			return nil, nil, false
		}
		from[dst] = src
	}
	// Nested destinations can have multiple origins for the same name.
	for dst := range from {
		for parent := path.Dir(dst); parent != "."; parent = path.Dir(parent) {
			if from[parent] != "" {
				return nil, nil, false
			}
		}
	}
	// Bound additional projected paths to one recorder report.
	remaining := 64 << 10
	out := make(map[string][]string, len(paths))
	for kind, names := range paths {
		// Creating a link does not read its target. The mutation itself
		// holds the link name, even when no lookup follows it.
		if kind == "linked" {
			for i := 1; i < len(names); i += 2 {
				out["attemptedMutation"] = append(out["attemptedMutation"], names[i])
			}
			continue
		}
		for _, name := range names {
			if !fs.ValidPath(name) {
				return nil, nil, false
			}
			out[kind] = append(out[kind], name)
			if kind == "attemptedMutation" && len(paths["linked"]) != 0 && from[name] != "" {
				continue
			}
			for steps := 0; ; steps++ {
				dst := name
				for dst != "." && from[dst] == "" {
					dst = path.Dir(dst)
				}
				if dst == "." {
					break
				}
				if steps >= len(from) {
					return nil, nil, false
				}
				remaining -= len(from[dst]) + len(name) - len(dst) + 4
				if remaining < 0 {
					return nil, nil, false
				}
				name = from[dst] + name[len(dst):]
				// Retain the possible source, but only the observed name
				// has evidence of a failed lookup or uncertain read order.
				earlier := kind
				if kind == "readOrderUnknown" || kind == "notDirectory" {
					earlier = "opened"
				}
				out[earlier] = append(out[earlier], name)
			}
		}
	}
	return out, from, true
}

// ProjectAccesses resolves reported accesses against the immutable tree
// staged before execution. The boolean means the reported paths could be
// reconciled. It does not certify that the recorder saw every access.
// Never use incomplete recorder output to authorize a cache hit.
func ProjectAccesses(root Staged, paths map[string][]string) (Observation, bool) {
	if root == nil || len(paths) == 0 {
		return Observation{}, false
	}
	paths, from, ok := expandAccessPaths(paths)
	if !ok {
		return Observation{}, false
	}
	o := Observation{Files: map[string]Entry{}, Links: map[string]string{}, Listings: map[string][]Member{}}
	tree := NewAccessTree(root)
	// An action can install a link that is absent from the staged tree.
	// The recorder groups events by kind, so their order is unknown.
	var mutated map[string]bool
	if len(paths["rootedLookup"]) != 0 {
		mutated = make(map[string]bool)
		for _, name := range paths["attemptedMutation"] {
			mutated[name] = true
		}
	}
	known := true
	touched := false
	for kind, names := range paths {
		switch kind {
		case "rootedLookup", "notDirectory", "toolInputs", "opened", "lookedUp", "listed", "resolvedDirectory", "missing", "readBeforeWrite", "written", "readAfterWrite", "mapped", "mappedWritable", "readOrderUnknown", "attemptedMutation", "missingMutation", "directoryMutation", "attemptedExec", "renamed":
		case "uncertainMutation", "unresolvedParent", "uncertainLookup":
			known = false
		default:
			return Observation{}, false
		}
		for _, name := range names {
			if !fs.ValidPath(name) || strings.IndexByte(name, 0) >= 0 {
				return Observation{}, false
			}
			touched = true
			budget := 40
			node, valid := tree.resolve(name, &budget, &o, kind == "notDirectory")
			linked, absent := budget != 40, node == nil
			var dir Staged
			var at string
			if node != nil {
				dir, at = node.dir, node.at
			}
			if !valid {
				return Observation{}, false
			}
			if kind == "resolvedDirectory" {
				known = known && dir != nil
			} else if (len(from) != 0 && linked) || (from[name] != "" && dir != nil) {
				known = false
			}
			switch kind {
			case "attemptedMutation":
				// A mutation via a staged alias can affect a rooted name
				// without sharing its lexical prefix.
				known = known && (mutated == nil || !linked)
			case "rootedLookup":
				// A link can restart or clamp traversal at the descriptor
				// root instead of the staged tree's root.
				known = known && !linked
				for at := name; known; at = path.Dir(at) {
					known = !mutated[at]
					if at == "." {
						break
					}
				}
			case "notDirectory", "toolInputs":
				// Both a compiler prerequisite and the file blocking a
				// path must resolve to a file in the staged tree.
				known = known && !absent && dir == nil
			case "missingMutation", "mappedWritable":
				known = known && !linked && absent
			case "readOrderUnknown":
				_, held := o.Files[name]
				replaced := held && from[name] != "" && !slices.Contains(paths["written"], name)
				created := absent && slices.Contains(paths["mappedWritable"], name)
				known = known && !linked && (created || replaced)
			}
			if dir == nil {
				if kind == "listed" && !absent {
					known = false
				}
				continue
			}
			if kind == "listed" || kind == "directoryMutation" {
				if _, seen := o.Listings[at]; !seen {
					members, err := dir.Members()
					if err != nil {
						return Observation{}, false
					}
					o.Listings[at] = members
				}
			}
		}
	}
	// Multiple probes can stop at the same missing ancestor. Canonical
	// ordering also makes comparisons independent of report map order.
	slices.Sort(o.Absent)
	o.Absent = slices.Compact(o.Absent)
	slices.Sort(o.Directories)
	return o, known && touched
}

// AccessTree resolves paths in one staged tree. It caches directory
// lookups and follows links before walking a ".." component.
type AccessTree struct {
	at       string
	dir      Staged
	parent   *AccessTree
	children map[string]*AccessTree
}

// NewAccessTree shares directory lookups across one immutable staged tree.
func NewAccessTree(root Staged) *AccessTree { return &AccessTree{dir: root} }

// Present distinguishes absent paths from unavailable evidence.
func (n *AccessTree) Present(name string) (found, known bool) {
	if !fs.ValidPath(name) || strings.IndexByte(name, 0) >= 0 {
		return false, false
	}
	budget := 40
	child, known := n.resolve(name, &budget, nil, false)
	return child != nil, known
}

// A nil node with known=true means a name was absent. Unknown covers
// remote-only directories, unsafe paths and exhausted link budgets.
func (n *AccessTree) resolve(name string, budget *int, o *Observation, allowBlocked bool) (*AccessTree, bool) {
	for part := range strings.SplitSeq(name, "/") {
		if n.dir == nil {
			// ENOTDIR depends on the blocking file and every link used
			// to reach it. The kernel never consulted the suffix.
			if allowBlocked {
				return n, true
			}
			return nil, false
		}
		switch part {
		case ".", "":
			continue
		case "..":
			if n.parent == nil {
				return nil, false
			}
			n = n.parent
			continue
		}
		if child := n.children[part]; child != nil {
			n = child
			continue
		}
		thing, below, found, err := n.dir.Lookup(part)
		key := path.Join(n.at, part)
		if err != nil || !found {
			if o != nil && err == nil {
				o.Absent = append(o.Absent, key)
			}
			return nil, err == nil
		}
		if thing.Kind == Link {
			if *budget == 0 || strings.IndexByte(thing.Target, 0) >= 0 || thing.Target == "" || strings.HasPrefix(thing.Target, "/") {
				return nil, false
			}
			if o != nil {
				o.Links[key] = thing.Target
			}
			*budget--
			next, ok := n.resolve(thing.Target, budget, o, false)
			if !ok || next == nil {
				// A lookup may have inspected the dangling link itself.
				return nil, false
			}
			n = next
			continue
		}
		switch thing.Kind {
		case Directory:
			if below == nil {
				return nil, false
			}
			if o != nil {
				o.Directories = append(o.Directories, key)
			}
		case File:
			if below != nil {
				return nil, false
			}
			if o != nil {
				o.Files[key] = thing.Entry
			}
		default:
			return nil, false
		}
		child := &AccessTree{dir: below, parent: n, at: key}
		if below != nil {
			if n.children == nil {
				n.children = map[string]*AccessTree{}
			}
			n.children[part] = child
		}
		n = child
	}
	return n, true
}
