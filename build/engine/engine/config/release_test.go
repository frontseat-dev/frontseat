package config_test

import (
	"context"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
)

// released is a repository whose component says how it is released.
func released(kind, lines string) files {
	return files{
		config.File:               "plugins:\n  tool:\n",
		"greet/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: " + kind + "\nmetadata:\n  name: Greet\nspec:\n  owner: team\n  frontseat:\n    release:\n" + lines,
	}
}

func TestWhatAnEntitySaysOfHowItIsReleasedIsRead(t *testing.T) {
	read, err := config.Read(context.Background(), "services", released("Component",
		"      grouping: independent\n      tag: '{unit}/v{version}'\n      initial: 0.77.0\n      versioning: release:conventional-commits\n      branching: release:release-flow\n"))
	if err != nil {
		t.Fatal(err)
	}
	releases := read.Releases()
	if len(releases) != 1 {
		t.Fatalf("it says %d entities are released, want one", len(releases))
	}
	said := releases[0]
	if said.Repository != "services" || said.File != "greet/catalog-info.yaml" || said.Entity.String() != "component:default/greet" {
		t.Errorf("it is said by %s in %s", said.Entity, said.File)
	}
	want := map[string]string{"grouping": "independent", "tag": "{unit}/v{version}", "initial": "0.77.0", "versioning": "release:conventional-commits", "branching": "release:release-flow"}
	if len(said.Settings) != len(want) {
		t.Errorf("settings are %v, want %v", said.Settings, want)
	}
	for key, value := range want {
		if said.Settings[key] != value {
			t.Errorf("%s is %q, want %q", key, said.Settings[key], value)
		}
	}
	// An entity that says nothing of it says nothing.
	read, err = config.Read(context.Background(), "services", files{config.File: "plugins:\n  tool:\n", "greet/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  owner: team\n"})
	if err != nil || len(read.Releases()) != 0 {
		t.Errorf("an entity that says nothing is released as %v, %v", read.Releases(), err)
	}
}

// A unit's scheme, marker and history, and an entity's flavour, are read
// as they are written, history as the writings it lists.
func TestHowAUnitsVersionsAreWrittenIsRead(t *testing.T) {
	read, err := config.Read(context.Background(), "services", released("Component",
		"      scheme: major-minor\n      initial: '0.1'\n      marker: .Final\n      flavour: -jre\n      history:\n        - {marker: .GA}\n        - {tag: 'rel/{unit}-{version}', scheme: semver}\n        - {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	said := read.Releases()[0]
	for key, value := range map[string]string{"scheme": "major-minor", "initial": "0.1", "marker": ".Final", "flavour": "-jre"} {
		if said.Settings[key] != value {
			t.Errorf("%s is %q, want %q", key, said.Settings[key], value)
		}
	}
	if _, says := said.Settings["history"]; !says {
		t.Errorf("history is not said: %v", said.Settings)
	}
	want := []config.Writing{{Marker: ".GA"}, {Tag: "rel/{unit}-{version}", Scheme: "semver"}, {}}
	if len(said.History) != len(want) {
		t.Fatalf("history is %v, want %v", said.History, want)
	}
	for i := range want {
		if said.History[i] != want[i] {
			t.Errorf("history %d is %v, want %v", i, said.History[i], want[i])
		}
	}
	// An initial version is of its scheme: under number, one number.
	if _, err := config.Read(context.Background(), "services", released("Component", "      scheme: number\n      initial: '7'\n")); err != nil {
		t.Errorf("an initial version of number: %v", err)
	}
}

// What is said is checked where it is said, and a mistake names the
// file, the setting and the line.
func TestAMistakeInHowAnEntityIsReleasedNamesTheSetting(t *testing.T) {
	if _, err := config.Read(context.Background(), "services", released("System", "      initial: 1.0.0\n")); err != nil {
		t.Fatalf("a sound setting was refused, so this test proves nothing: %v", err)
	}
	for lines, says := range map[string]string{
		"      channels: beta\n":                            "services/greet/catalog-info.yaml:9: spec.frontseat.release.channels is no release setting",
		"      dependencies: {minor: patch}\n":              "services/greet/catalog-info.yaml:9: spec.frontseat.release.dependencies is no release setting",
		"      grouping: locked\n":                          "spec.frontseat.release.grouping must be synced or independent",
		"      grouping: Synced\n":                          "spec.frontseat.release.grouping must be synced or independent",
		"      tag: '{unit}'\n":                             "spec.frontseat.release.tag must hold {version} once",
		"      tag: '{version}-{version}'\n":                "must hold {version} once",
		"      tag: '{name}/v{version}'\n":                  "spec.frontseat.release.tag names something other than {unit} and {version}",
		"      initial: '1.0.0.0'\n":                        "spec.frontseat.release.initial is no version: it is numbers joined by dots as its scheme writes them",
		"      initial: 1.0.0-rc.1\n":                       "is numbers as its scheme writes them, and nothing after them",
		"      initial: 1.0.0+build\n":                      "is numbers as its scheme writes them, and nothing after them",
		"      initial: v1.0.0\n":                           "is no version",
		"      initial: '01.0'\n":                           "is no version",
		"      scheme: semver\n      initial: '1.0'\n":      "spec.frontseat.release.initial is no version the scheme semver writes",
		"      scheme: number\n      initial: 1.0.0\n":      "spec.frontseat.release.initial is no version the scheme number writes",
		"      scheme: calendar\n      initial: 2026.0.0\n": "spec.frontseat.release.initial is not said under the scheme calendar",
		"      scheme: semantic\n":                          "spec.frontseat.release.scheme is one of semver, major-minor, number, calendar",
		"      scheme: [semver]\n":                          "spec.frontseat.release.scheme is text",
		"      marker: Final\n":                             "spec.frontseat.release.marker is a dot, a letter, then letters and digits, as .Final",
		"      marker: '.1Final'\n":                         "spec.frontseat.release.marker is a dot",
		"      marker: '.Fin-al'\n":                         "spec.frontseat.release.marker is a dot",
		"      flavour: jre\n":                              "spec.frontseat.release.flavour is a dash, a letter, then letters and digits, as -jre",
		"      flavour: '-j.re'\n":                          "spec.frontseat.release.flavour is a dash",
		"      history: .Final\n":                           "spec.frontseat.release.history is a list of writings, each of tag, scheme and marker",
		"      history: [.Final]\n":                         "spec.frontseat.release.history is a list of writings",
		"      history: [{marker: Final}]\n":                "spec.frontseat.release.history.marker is a dot, a letter",
		"      history: [{scheme: calver}]\n":               "spec.frontseat.release.history.scheme is one of semver, major-minor, number, calendar",
		"      history: [{tag: 'v{name}'}]\n":               "spec.frontseat.release.history.tag must hold {version} once",
		"      history: [{flavour: -jre}]\n":                "spec.frontseat.release.history.flavour is no part of a writing",
		"      history: [{marker: .A, marker: .B}]\n":       "marker is set twice",
		"      history: [{marker: [.Final]}]\n":             "spec.frontseat.release.history.marker is text",
		"      initial: 1.0\n":                              "spec.frontseat.release.initial is text",
		"      initial: [1.0.0]\n":                          "spec.frontseat.release.initial is text",
		"      versioning: conventional-commits\n":          "spec.frontseat.release.versioning must be <plugin>:<name>",
		"      branching: 'release:'\n":                     "spec.frontseat.release.branching must be <plugin>:<name>",
		"      branching: 'Release:flow'\n":                 "must be <plugin>:<name>",
		"      prerelease: '{branch}-{date}'\n":             "spec.frontseat.release.prerelease names what is not filled: it takes {branch}, {timestamp}, {epoch}, {sha}",
		"      prerelease: '{branch}..{sha}'\n":             "spec.frontseat.release.prerelease spells what is no prerelease of a semantic version",
		"      prerelease: '{branch}+{sha}'\n":              "spells what is no prerelease of a semantic version",
		"      prerelease: '0{epoch}'\n":                    "spells what is no prerelease of a semantic version",
		"      prerelease: ''\n":                            "spells what is no prerelease of a semantic version",
		"      prerelease: '{branch}.{sha}'\n":              "spells what is no prerelease of a semantic version, whose parts are letters, digits and dashes joined by dots, a part of digits alone beginning with no zero: a branch or a commit written in digits is a number",
		"      prerelease: '{branch}.{timestamp}'\n":        "spells what is no prerelease of a semantic version",
		"      prerelease-tag: 'yes'\n":                     "spec.frontseat.release.prerelease-tag is true or false",
		"      prerelease-tag: 'true'\n":                    "spec.frontseat.release.prerelease-tag is true or false",
		"      prerelease-tag: 1\n":                         "spec.frontseat.release.prerelease-tag is true or false",
		"      initial: 1.0.0\n      initial: 2.0.0\n":      "initial",
	} {
		_, err := config.Read(context.Background(), "services", released("Component", lines))
		if err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "services/greet/catalog-info.yaml") {
			t.Errorf("%q: want a mistake saying %q, got %v", lines, says, err)
		}
	}
	if _, err := config.Read(context.Background(), "services", files{config.File: "plugins:\n  tool:\n", "greet/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  frontseat:\n    release: synced\n"}); err == nil || !strings.Contains(err.Error(), "is a map of settings") {
		t.Errorf("a release that is no map: %v", err)
	}
}

// An entity is named in the grammar every reference has: a name that
// only reads as ASCII once folded is refused, as it is everywhere.
func TestWhoSaysHowItIsReleasedIsNamedAsEveryEntityIs(t *testing.T) {
	file := func(name, namespace string) files {
		return files{config.File: "plugins:\n  tool:\n", "greet/catalog-info.yaml": "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\nspec:\n  frontseat:\n    release:\n      initial: 1.0.0\n"}
	}
	read, err := config.Read(context.Background(), "services", file("Greet", "Edge"))
	if err != nil || read.Releases()[0].Entity.String() != "component:edge/greet" {
		t.Fatalf("an entity written in upper case is %v, %v", read.Releases(), err)
	}
	for _, c := range [][2]string{{"\u212Aelvin", "default"}, {"greet", "De\u212A"}, {"a b", "default"}} {
		if _, err := config.Read(context.Background(), "services", file(c[0], c[1])); err == nil || !strings.Contains(err.Error(), "an entity whose reference is none: a kind, namespace and name are") || strings.Contains(err.Error(), "component:") {
			t.Errorf("%q in %q says how it is released: %v", c[0], c[1], err)
		}
	}
}

// What is refused of how an entity is released is not repeated: a
// refusal says the setting, its line and what the setting takes.
func TestARefusedReleaseSettingIsNotRepeated(t *testing.T) {
	for _, lines := range []string{
		"      grouping: secret\n",
		"      tag: 'secret-{version}-{secret}'\n",
		"      initial: secret\n",
		"      initial: 1.0.0-secret\n",
		"      scheme: secret\n",
		"      marker: .secret-\n",
		"      flavour: secret\n",
		"      history: [{marker: secret}]\n",
		"      history: [{tag: 'secret-{secret}'}]\n",
		"      history: [{scheme: secret}]\n",
		"      versioning: secret\n",
		"      branching: secret\n",
		"      prerelease: 'secret-{secret}'\n",
		"      prerelease: 'secret..{sha}'\n",
	} {
		_, err := config.Read(context.Background(), "services", released("Component", lines))
		if err == nil || !strings.Contains(err.Error(), "spec.frontseat.release.") || !strings.Contains(err.Error(), "catalog-info.yaml:9: ") || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: want it refused by its setting and line, and not repeated, got %v", lines, err)
		}
	}
	if _, err := config.Read(context.Background(), "services", released("Component", "      grouping: independent\n      tag: 'secret-{version}'\n      initial: 1.0.0\n      prerelease: 'secret-{sha}'\n")); err != nil {
		t.Errorf("control, settings that are sound: %v", err)
	}
}

// How an entity is released is said by what is released: a Domain, a
// System or a Component. On any other kind it would be read and never
// used, and is refused.
func TestHowAnEntityIsReleasedIsSaidByWhatIsReleased(t *testing.T) {
	for _, kind := range []string{"Domain", "System", "Component"} {
		if _, err := config.Read(context.Background(), "services", released(kind, "      initial: 1.0.0\n")); err != nil {
			t.Errorf("control, a %s says how it is released: %v", kind, err)
		}
	}
	for _, kind := range []string{"API", "Resource", "Location", "Group"} {
		_, err := config.Read(context.Background(), "services", released(kind, "      initial: 1.0.0\n"))
		if err == nil || !strings.Contains(err.Error(), "catalog-info.yaml:9: spec.frontseat.release is said by a Domain, a System or a Component") {
			t.Errorf("a %s says how it is released: %v", kind, err)
		}
	}
}
