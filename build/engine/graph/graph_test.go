package graph

import (
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// module is a project at a directory that provides a module and requires
// others.
func module(at, name string, requires ...string) Project {
	p := Project{Repository: "r", Root: at, Plugin: "go", Provides: []Provide{{Coordinate: model.Coordinate{Ecosystem: "go", Name: name}, Sources: []string{"**/*.go"}}}}
	for _, required := range requires {
		p.Requires = append(p.Requires, Requirement{Coordinate: model.Coordinate{Ecosystem: "go", Name: required}})
	}
	return p
}

func TestAProjectIsHandedWhatItRequiresAndWhatThatRequires(t *testing.T) {
	projects := []Project{module("a", "a", "b", "elsewhere"), module("b", "b", "c"), module("c", "c"), module("d", "d")}
	g, err := Resolve(projects)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, handed := range g.Handed(projects[0]) {
		got = append(got, handed.From.Root)
	}
	if len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("a is handed %v, want b and then c", got)
	}
}

func TestProjectsThatRequireEachOtherAreEachHandedTheOtherOnce(t *testing.T) {
	projects := []Project{module("a", "a", "b"), module("b", "b", "a")}
	g, err := Resolve(projects)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Handed(projects[0]); len(got) != 1 || got[0].From.Root != "b" {
		t.Fatalf("a is handed %v, want b alone", got)
	}
}

func TestWhatNothingProvidesIsLeftToComeFromOutside(t *testing.T) {
	g, err := Resolve([]Project{module("a", "a", "elsewhere")})
	if err != nil {
		t.Fatal(err)
	}
	if _, held := g.ProvidedBy("r", model.Coordinate{Ecosystem: "go", Name: "elsewhere"}); held {
		t.Fatal("go:elsewhere is provided, want nothing to provide it")
	}
}

func TestTwoProjectsThatProvideOneCoordinateAreNamed(t *testing.T) {
	_, err := Resolve([]Project{module("one", "twin"), module("two", "twin")})
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || mistake.Message != "go:twin is provided by r/one (go) and r/two (go)" {
		t.Fatalf("Resolve = %v", err)
	}
}

// in is a project of a repository of its own.
func in(repository string, project Project) Project {
	project.Repository = repository
	return project
}

func TestARequirementIsAnsweredByItsOwnRepositorysProviderFirst(t *testing.T) {
	projects := []Project{
		in("one", module(".", "install")), in("one", module("app", "app", "install")),
		in("two", module(".", "install")), in("two", module("app", "app2", "install")),
	}
	g, err := Resolve(projects)
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range []Project{projects[1], projects[3]} {
		handed := g.Handed(app)
		if len(handed) != 1 || handed[0].From.Ref() != model.NewProjectRef(app.Repository, ".", "go") {
			t.Errorf("%s is handed %#v, want its own repository's install alone", app.Ref(), handed)
		}
		if by, held := g.ProvidedBy(app.Repository, model.Coordinate{Ecosystem: "go", Name: "install"}); !held || by.Repository != app.Repository {
			t.Errorf("go:install is provided to %s by %v, %v; want its own repository's", app.Repository, by.Ref(), held)
		}
	}
}

func TestARequirementWithNoProviderOfItsOwnRepositoryIsAnsweredByTheOneElsewhere(t *testing.T) {
	projects := []Project{in("one", module("lib", "lib")), in("two", module("app", "app", "lib"))}
	g, err := Resolve(projects)
	if err != nil {
		t.Fatal(err)
	}
	if handed := g.Handed(projects[1]); len(handed) != 1 || handed[0].From.Repository != "one" {
		t.Fatalf("app is handed %#v, want one's lib", handed)
	}
}

func TestARequirementWithTwoProvidersElsewhereAndNoneOfItsOwnIsRefusedNamingBoth(t *testing.T) {
	app := in("three", module("app", "app", "install"))
	app.Requires[0].File, app.Requires[0].Line = "app/go.mod", 3
	projects := []Project{in("one", module(".", "install")), in("two", module(".", "install")), app}
	_, err := Resolve(projects)
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || mistake.Message != "go:install, which three/app (go) requires, is provided by one (go) and two (go) and by no project of its own repository" ||
		mistake.Repository != "three" || mistake.File != "app/go.mod" || mistake.Line != 3 {
		t.Fatalf("Resolve = %#v", err)
	}
	// The control: the same providers, required by projects of their own
	// repositories alone, are no mistake.
	if _, err := Resolve(projects[:2]); err != nil {
		t.Fatalf("Resolve of the two providers alone = %v", err)
	}
}

func TestWhatAProjectOfAnotherRepositoryRequiresIsAnsweredInItsRepository(t *testing.T) {
	// one's app requires two's lib; lib requires go:install, which each
	// repository provides: lib is handed two's install, and app its own.
	projects := []Project{
		in("one", module(".", "install")), in("one", module("app", "app", "lib", "install")),
		in("two", module(".", "install")), in("two", module("lib", "lib", "install")),
	}
	g, err := Resolve(projects)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, handed := range g.Handed(projects[1]) {
		got = append(got, handed.From.Path())
	}
	if strings.Join(got, " ") != "two/lib one two" {
		t.Fatalf("app is handed %v, want two's lib, its own install and the install of lib's repository", got)
	}
}

func TestARequirementWhoseRepositoryIsOneOfThreeThatProvideItIsAnsweredByItsOwn(t *testing.T) {
	app := in("two", module("app", "app", "install"))
	g, err := Resolve([]Project{in("one", module(".", "install")), in("two", module(".", "install")), in("three", module(".", "install")), app})
	if err != nil {
		t.Fatal(err)
	}
	if handed := g.Handed(app); len(handed) != 1 || handed[0].From.Repository != "two" {
		t.Fatalf("app is handed %#v, want two's install alone", handed)
	}
}

func TestWhatAToolResolvedFromOutsideIsNotRefusedForTwoProvidersElsewhere(t *testing.T) {
	app := in("three", module("app", "app", "install"))
	app.Requires[0].Outside = true
	if _, err := Resolve([]Project{in("one", module(".", "install")), in("two", module(".", "install")), app}); err != nil {
		t.Fatalf("Resolve = %v", err)
	}
}

func TestTwoProvidersOfOneRepositoryAreRefusedBesideAnotherRepositorysProvider(t *testing.T) {
	for _, order := range [][]Project{
		{in("one", module("a", "install")), in("two", module(".", "install")), in("one", module("b", "install"))},
		{in("two", module(".", "install")), in("one", module("a", "install")), in("one", module("b", "install"))},
	} {
		_, err := Resolve(order)
		var mistake *model.Mistake
		if !errors.As(err, &mistake) || mistake.Message != "go:install is provided by one/a (go) and one/b (go)" {
			t.Errorf("Resolve = %v", err)
		}
	}
}
