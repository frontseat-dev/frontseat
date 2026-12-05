package pluginhosttest

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// CargoMetadata is what the Cargo plugin's evaluation of a package
// prints, as `cargo metadata --no-deps --format-version 1` writes it
// (plugins/cargo/src/metadata.rs), for a workspace that says what cargo
// reads plainly: for a test of what is planned from it where no cargo
// runs. Files are the repository's, by their paths beneath it; dir is the
// package's directory; at is the repository's directory as the
// evaluation names it, beneath the one root every action runs at.
//
// The workspace's root is the package's own manifest where it has a
// [workspace] table, else the nearest above that has one. Its members are
// the package and each directory `members` names outright: no pattern,
// no exclusion and no member by path alone is read. A dependency is
// found by path where it says `path`, or inherits one through
// `[workspace.dependencies]`, under its key or the `package` it renames.
// A package's library is `src/lib.rs` or what [lib] says, its program
// `src/main.rs`, and its examples what [[example]] names.
//
// Read is what cargo reads to say so, by their paths beneath the
// repository: the package's manifest, each above it looked at for its
// workspace up to the one found, each member's, and the library and
// program found. A package depended on by path that is no member is not
// read, as cargo, which loads it only to resolve, does not with
// `--no-deps` where there is no [workspace] at all.
func CargoMetadata(files map[string]string, dir, at string) (said []byte, read []string, err error) {
	reading := func(dir string) (*cargoManifest, error) {
		manifest, err := manifestOf(files, dir)
		if err == nil {
			read = append(read, path.Join(dir, "Cargo.toml"))
		}
		return manifest, err
	}
	own, err := reading(dir)
	if err != nil {
		return nil, nil, err
	}
	root, workspace := dir, own.Workspace
	for above := dir; workspace == nil && above != "."; {
		above = path.Dir(above)
		if above == "/" || above == "" {
			above = "."
		}
		manifest, err := reading(above)
		if err != nil {
			continue
		}
		if manifest.Workspace != nil {
			root, workspace = above, manifest.Workspace
		}
	}
	members := []string{dir}
	if workspace != nil {
		workspace.root = root
		for _, member := range workspace.Members {
			if joined := path.Join(root, member); joined != dir {
				members = append(members, joined)
			}
		}
	}
	sort.Strings(members)
	out := metadata{WorkspaceRoot: path.Join(at, root), WorkspaceMembers: []string{}, Packages: []metadataPackage{}}
	for _, member := range members {
		manifest, err := manifestOf(files, member)
		if err != nil {
			return nil, nil, err
		}
		if member != dir {
			read = append(read, path.Join(member, "Cargo.toml"))
		}
		if manifest.Package == nil {
			continue
		}
		pkg := manifest.described(files, member, at, workspace)
		out.Packages = append(out.Packages, pkg)
		out.WorkspaceMembers = append(out.WorkspaceMembers, pkg.ID)
		for _, target := range []string{"src/lib.rs", "src/main.rs"} {
			if _, found := files[path.Join(member, target)]; found {
				read = append(read, path.Join(member, target))
			}
		}
	}
	said, err = json.Marshal(out)
	return said, read, err
}

// metadata is what `cargo metadata` prints of what the plugin reads.
type metadata struct {
	Packages         []metadataPackage `json:"packages"`
	WorkspaceMembers []string          `json:"workspace_members"`
	WorkspaceRoot    string            `json:"workspace_root"`
}

type metadataPackage struct {
	Name         string               `json:"name"`
	Version      string               `json:"version"`
	ID           string               `json:"id"`
	ManifestPath string               `json:"manifest_path"`
	Dependencies []metadataDependency `json:"dependencies"`
	Targets      []metadataTarget     `json:"targets"`
}

type metadataDependency struct {
	Name   string  `json:"name"`
	Rename *string `json:"rename"`
	Path   *string `json:"path"`
}

type metadataTarget struct {
	Name       string   `json:"name"`
	Kind       []string `json:"kind"`
	CrateTypes []string `json:"crate_types"`
}

// cargoManifest is a Cargo.toml, of what CargoMetadata reads.
type cargoManifest struct {
	Package *struct {
		Name    string `toml:"name"`
		Version any    `toml:"version"`
	} `toml:"package"`
	Workspace *cargoWorkspace `toml:"workspace"`
	Lib       *struct {
		Name      string   `toml:"name"`
		CrateType []string `toml:"crate-type"`
	} `toml:"lib"`
	Example []struct {
		Name      string   `toml:"name"`
		CrateType []string `toml:"crate-type"`
	} `toml:"example"`
	Dependencies      map[string]any            `toml:"dependencies"`
	DevDependencies   map[string]any            `toml:"dev-dependencies"`
	BuildDependencies map[string]any            `toml:"build-dependencies"`
	Target            map[string]map[string]any `toml:"target"`
}

type cargoWorkspace struct {
	// root is the workspace's directory, which no manifest says.
	root         string
	Members      []string       `toml:"members"`
	Package      map[string]any `toml:"package"`
	Dependencies map[string]any `toml:"dependencies"`
}

// manifestOf reads the Cargo.toml of a directory.
func manifestOf(files map[string]string, dir string) (*cargoManifest, error) {
	content, ok := files[path.Join(dir, "Cargo.toml")]
	if !ok {
		return nil, fmt.Errorf("there is no Cargo.toml in %s", dir)
	}
	var read cargoManifest
	if err := toml.Unmarshal([]byte(content), &read); err != nil {
		return nil, err
	}
	return &read, nil
}

// described is a package as `cargo metadata` describes it.
func (m *cargoManifest) described(files map[string]string, dir, at string, workspace *cargoWorkspace) metadataPackage {
	version, _ := m.Package.Version.(string)
	if version == "" && workspace != nil {
		version, _ = workspace.Package["version"].(string)
	}
	manifest := path.Join(at, dir, "Cargo.toml")
	pkg := metadataPackage{
		Name: m.Package.Name, Version: version,
		ID:           "path+file://" + path.Join(at, dir) + "#" + m.Package.Name + "@" + version,
		ManifestPath: manifest, Dependencies: []metadataDependency{}, Targets: []metadataTarget{},
	}
	tables := []map[string]any{m.Dependencies, m.DevDependencies, m.BuildDependencies}
	for _, target := range m.Target {
		tables = append(tables, asTable(target["dependencies"]), asTable(target["dev-dependencies"]), asTable(target["build-dependencies"]))
	}
	for _, table := range tables {
		keys := make([]string, 0, len(table))
		for key := range table {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			pkg.Dependencies = append(pkg.Dependencies, dependencyOf(key, asTable(table[key]), dir, at, workspace))
		}
	}
	if _, lib := files[path.Join(dir, "src/lib.rs")]; lib || m.Lib != nil {
		name, kinds := strings.ReplaceAll(m.Package.Name, "-", "_"), []string{"lib"}
		if m.Lib != nil && m.Lib.Name != "" {
			name = m.Lib.Name
		}
		if m.Lib != nil && len(m.Lib.CrateType) > 0 {
			kinds = m.Lib.CrateType
		}
		pkg.Targets = append(pkg.Targets, metadataTarget{Name: name, Kind: kinds, CrateTypes: kinds})
	}
	if _, bin := files[path.Join(dir, "src/main.rs")]; bin {
		pkg.Targets = append(pkg.Targets, metadataTarget{Name: m.Package.Name, Kind: []string{"bin"}, CrateTypes: []string{"bin"}})
	}
	for _, example := range m.Example {
		kinds := example.CrateType
		if len(kinds) == 0 {
			kinds = []string{"bin"}
		}
		pkg.Targets = append(pkg.Targets, metadataTarget{Name: example.Name, Kind: []string{"example"}, CrateTypes: kinds})
	}
	return pkg
}

// dependencyOf is a dependency under its key, as `cargo metadata` says
// it: its package's name, its key where that is not the name, and where
// it is where it is found by path.
func dependencyOf(key string, table map[string]any, dir, at string, workspace *cargoWorkspace) metadataDependency {
	from, base := table, dir
	if inherits, _ := table["workspace"].(bool); inherits && workspace != nil {
		// A workspace's dependency is written relative to its root.
		from, base = asTable(workspace.Dependencies[key]), workspace.root
	}
	name, _ := from["package"].(string)
	if renamed, _ := table["package"].(string); renamed != "" {
		name = renamed
	}
	dependency := metadataDependency{Name: key}
	if name != "" && name != key {
		dependency.Name, dependency.Rename = name, &key
	}
	if found, ok := from["path"].(string); ok {
		where := path.Join(at, base, found)
		dependency.Path = &where
	}
	return dependency
}

// asTable is a TOML value as a table, and none where it is not one.
func asTable(value any) map[string]any {
	table, _ := value.(map[string]any)
	return table
}
