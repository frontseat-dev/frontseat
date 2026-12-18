package publish

import (
	"strings"
	"testing"
)

// An artifact's name is one a publish can be given: a plain path of
// files beneath its Component's directory, none of whose parts is an
// option, and of one part no hidden file. The controls are names tools
// give what they make, paths within a directory a package left, a
// hidden one among them, and the file of sums, which is its
// Component's own beside the release's.
func TestAnArtifactIsNamedAsAPublishCanBeGivenIt(t *testing.T) {
	for name, says := range map[string]string{
		"":           "no plain path of files",
		"..":         "no plain path of files",
		"../a":       "no plain path of files",
		"/a":         "no plain path of files",
		"a//b":       "no plain path of files",
		"a/":         "no plain path of files",
		"a\\b":       "no plain path of files",
		"a\nb":       "no plain path of files",
		"--repo":     "begins as an option does",
		"lib/--repo": "begins as an option does",
		".hidden":    "is named as a hidden file is",
	} {
		if err := Named(name); err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v, want %q", name, err, says)
		}
	}
	for _, name := range []string{"greet-linux-amd64", "greet-1.4.0.tgz", "frontseat_plugin_go.wasm", "lib/greet.jar", "lib/.hidden", ".well-known/greet", "checksums.txt"} {
		if err := Named(name); err != nil {
			t.Errorf("%q was refused: %v", name, err)
		}
	}
}

// Two files a publish given them all would be given of one base name,
// whatever its case, are said, each by where it is given, the file of sums among them. The
// controls are files of one Component named apart, and two Components'
// named apart, where nothing is said.
func TestTwoFilesOfOneBaseNameAreSaidWhereAPublishIsGivenThemAll(t *testing.T) {
	for name, c := range map[string]struct {
		artifacts  []Artifact
		one, other string
	}{
		"two Components'":  {[]Artifact{{Of: "default/greet", Name: "same.tgz"}, {Of: "default/log", Name: "same.tgz"}}, "default/greet/same.tgz", "default/log/same.tgz"},
		"one's directory":  {[]Artifact{{Of: "default/greet", Name: "a/tool"}, {Of: "default/greet", Name: "b/tool"}}, "default/greet/a/tool", "default/greet/b/tool"},
		"in other cases":   {[]Artifact{{Of: "default/greet", Name: "Same.tgz"}, {Of: "default/log", Name: "same.tgz"}}, "default/greet/Same.tgz", "default/log/same.tgz"},
		"the file of sums": {[]Artifact{{Of: "default/greet", Name: "lib/checksums.txt"}}, "checksums.txt", "default/greet/lib/checksums.txt"},
		"named apart":      {[]Artifact{{Of: "default/greet", Name: "greet.tgz"}, {Of: "default/greet", Name: "lib/greet.jar"}, {Of: "default/log", Name: "log.tgz"}}, "", ""},
	} {
		one, other, clash := Flat(c.artifacts)
		if one != c.one || other != c.other || clash != (c.one != "") {
			t.Errorf("%s: %q and %q (%v), want %q and %q", name, one, other, clash, c.one, c.other)
		}
	}
}

// What is said of a publish leaves out what it was given of where the
// daemon runs: a value that begins another, one that ends in a line's
// end and is printed without, and each line of one of several.
func TestWhatAPublishPrintedIsSaidWithoutWhatItWasGiven(t *testing.T) {
	values := []string{"abc123", "abc123-the-rest-of-a-longer-secret", "ends-in-a-newline\n", "first-line\nsecond-line"}
	got := without("a abc123-the-rest-of-a-longer-secret b abc123 c ends-in-a-newline. d second-line e first-line f", values)
	if got != "a … b … c …. d … e … f" {
		t.Errorf("it is said as %q", got)
	}
	if got := without("nothing of it", nil); got != "nothing of it" {
		t.Errorf("with nothing given it is said as %q", got)
	}
}
