// Package settings is what a build daemon is told, read from one file
// when it starts: its plugins, the grid its actions run on and how that
// is asked, the platform of the grid's workers, and what a publish may
// be given. The daemon knows a directory and these, and nothing of who
// wrote them: a box's supervisor, from what the control plane told it,
// or whoever set a machine or a job up.
//
// The file is read strictly, and what is wrong with it is said when the
// daemon starts. It holds no secret: a token is a file's path.
package settings

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/frontseat-dev/frontseat/build/daemon/service"
	"github.com/frontseat-dev/frontseat/common/record/buildfile"
)

// Settings are what a build daemon is told.
type Settings struct {
	WorkerCPU    int
	WorkerMemory int64
	// Plugins are the plugins' wasm modules, by path: every
	// <name>.wasm of PluginDirectory, as it was listed (Modules).
	Plugins         []string
	PluginDirectory string
	// Grid is the grid its actions run on, and how it is asked.
	Grid service.Grid
	// Platform is what the grid's workers are: the properties every
	// action asks for.
	Platform map[string]string
	// Platforms are the properties of the grid's workers of each
	// platform an action may say it runs on (Action.platform), by its
	// name, "linux/amd64": such an action asks for these in place of
	// Platform. An action of a platform not named here is not run.
	Platforms map[string]map[string]string
	// Given are the variables of where the daemon runs that what
	// publishes a release may be given, by name.
	Given []string
}

// Read reads a daemon's settings from a file (buildfile). A path the
// file names is from the file's own directory. It is refused where it
// is not written as the file is (buildfile.Parse), where its plugins are
// not there, and where its grid could not be asked as it says.
func Read(path string) (Settings, error) {
	raw, err := buildfile.Bytes(path)
	if err != nil {
		return Settings{}, err
	}
	return Parse(raw, path, nil)
}

// From is what a settings file holds, read from what is open of it, for
// whoever reads it once and both parses and identifies what it read
// (Parse); path is the file.
func From(file io.Reader, path string) ([]byte, error) { return buildfile.From(file, path) }

// Parse reads a daemon's settings from what its file holds, as Read
// does; path is the file, which what it names is beside. known, where
// it is given, reads the authorities the settings name, once, by their
// path: the grid is checked against, and known by, the very bytes it
// read (Grid.Known), and their file is read by nothing else. nil, the
// check reads the file itself.
func Parse(raw []byte, path string, known func(file string) ([]byte, error)) (Settings, error) {
	said, err := buildfile.Parse(raw, path)
	if err != nil {
		return Settings{}, err
	}
	told, err := told(said, filepath.Dir(path), known)
	if err != nil {
		return Settings{}, fmt.Errorf("the build's settings (%s): %w", path, err)
	}
	return told, nil
}

// told is what the file says, held to what a daemon can be told, with
// every path from a directory, the authorities read by known (Parse).
func told(f buildfile.File, dir string, known func(file string) ([]byte, error)) (Settings, error) {
	from := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(dir, path)
	}
	if f.Worker != nil {
		r := f.Worker.Resources
		if r.CPU <= 0 {
			return Settings{}, errors.New("worker.resources.cpu is required")
		}
		for unit, scale := range map[string]int64{"MiB": 1 << 20, "GiB": 1 << 30} {
			if digits, ok := strings.CutSuffix(r.Memory, unit); ok {
				n, err := strconv.ParseUint(digits, 10, 63)
				if err == nil && n > 0 && n <= uint64((1<<63-1)/scale) {
					return Settings{WorkerCPU: r.CPU, WorkerMemory: int64(n) * scale}, nil
				}
			}
		}
		return Settings{}, errors.New("worker.resources.memory must be a positive whole number of MiB or GiB")
	}
	if f.Plugins == "" {
		return Settings{}, errors.New("plugins names no directory: a daemon with no plugin builds nothing")
	}
	// Instances said of no grid are refused as a supervisor is refused
	// them, by the one check, before the grid is found unsaid.
	if err := f.Grid.CheckInstances(); err != nil {
		return Settings{}, err
	}
	if f.Grid.Address == "" {
		return Settings{}, errors.New("grid.address is not said: a build's actions run on a grid")
	}
	if !reached(f.Grid.Address) {
		return Settings{}, errors.New("grid.address is no address: it is a host and a port, host:port")
	}
	if f.Grid.Assets != "" && !reached(f.Grid.Assets) {
		return Settings{}, errors.New("grid.assets is no address: it is a host and a port, host:port")
	}
	directory := from(f.Plugins)
	plugins, err := Modules(directory)
	if err != nil {
		return Settings{}, err
	}
	var rewrites []service.Rewrite
	for _, each := range f.Grid.Rewrites {
		rewrites = append(rewrites, service.Rewrite{From: each.From, To: each.To})
	}
	if err := Rewrites(rewrites); err != nil {
		return Settings{}, err
	}
	for i, name := range f.Publish.Environment {
		if !variable.MatchString(name) {
			return Settings{}, fmt.Errorf("publish.environment names %q, which is no variable's name", name)
		}
		if slices.Contains(f.Publish.Environment[:i], name) {
			return Settings{}, fmt.Errorf("publish.environment names %s twice", name)
		}
	}
	if err := f.CheckPlatforms(); err != nil {
		return Settings{}, err
	}
	grid := service.Grid{Address: f.Grid.Address, Instance: f.Grid.Instance, Reads: f.Grid.Reads, Assets: f.Grid.Assets, Rewrites: rewrites,
		TLS: f.Grid.TLS || f.Grid.Authorities != "", Authorities: from(f.Grid.Authorities), Token: from(f.Grid.Token)}
	if known != nil && grid.Authorities != "" {
		if grid.Known, err = known(grid.Authorities); err != nil {
			return Settings{}, fmt.Errorf("the grid's authorities: %w", err)
		}
	}
	if err := grid.Check(); err != nil {
		return Settings{}, err
	}
	return Settings{Plugins: plugins, PluginDirectory: directory, Grid: grid, Platform: Platform(f.Platform), Platforms: platforms(f.Platforms), Given: f.Publish.Environment}, nil
}

// variable is a variable's name.
var variable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reached is whether an address is a host and a port and nothing else:
// a name or a number, and a port of one to 65535 written in tens. What
// names another way to reach something (unix:, dns:) is none.
func reached(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
		return false
	}
	for _, r := range host {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && !strings.ContainsRune(".-_:", r) {
			return false
		}
	}
	return true
}

// Module is how the name of a plugin's module ends: a directory of
// plugins is every name in it that ends so (Modules).
const Module = ".wasm"

// Modules is every <name>.wasm of a directory of plugins, by name. A
// directory that holds none is refused: a daemon with none of the
// plugins it was pointed at would refuse every repository later, and say
// less. So is a <name>.wasm that is no file of its own, a link or a
// directory: it is named, and never left out in silence, since a daemon
// short of a plugin it was pointed at builds something else.
func Modules(directory string) ([]string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("the directory of plugins: %w", err)
	}
	var found []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), Module) {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("the plugin %s is no file of its own, a link or a directory: a plugin is a <name>.wasm, a file", filepath.Join(directory, entry.Name()))
		}
		found = append(found, filepath.Join(directory, entry.Name()))
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("the directory of plugins, %s, holds no <name>.wasm", directory)
	}
	return found, nil
}

// Rewrites holds which proxy stands in for each public site a download
// names to what a daemon can take: each a regular expression and the
// proxy's address for what it matches, no expression given twice. It is
// found when the daemon starts, and not at the first download.
func Rewrites(rewrites []service.Rewrite) error {
	for i, each := range rewrites {
		if each.From == "" || each.To == "" {
			return errors.New("a rewrite is a regular expression and the proxy's address for what it matches, and one of them is not said")
		}
		if _, err := regexp.Compile(each.From); err != nil {
			return fmt.Errorf("a rewrite: %w", err)
		}
		if slices.ContainsFunc(rewrites[:i], func(earlier service.Rewrite) bool { return earlier.From == each.From }) {
			return fmt.Errorf("a rewrite is given twice: %s", each.From)
		}
	}
	return nil
}

// Platform uses the configured REAPI properties verbatim.
func Platform(told map[string]string) map[string]string {
	platform := maps.Clone(told)
	if len(platform) == 0 {
		isa := map[string]string{"arm64": "aarch64", "amd64": "x86-64"}[runtime.GOARCH]
		platform = map[string]string{"OSFamily": "linux", "ISA": isa}
	}
	return platform
}

// platforms are the platforms of the grid's workers by name, as a daemon
// was told them, each saying what their runner gives an action as
// Platform does.
func platforms(told map[string]map[string]string) map[string]map[string]string {
	if told == nil {
		return nil
	}
	out := make(map[string]map[string]string, len(told))
	for name, each := range told {
		out[name] = Platform(each)
	}
	return out
}
