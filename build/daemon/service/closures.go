package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/release"
	"github.com/frontseat-dev/frontseat/build/engine/source"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/common/vcs"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// produced is what a workspace's evaluation says of what a production
// build of it is made of: each project's production actions, by where
// the project is (its repository and its directory), what each place's
// actions need of other places, and who owns each place.
//
// A production action is one a production build keeps for what it
// ships: an action that is built, no test and no check, and not one
// that only tests and checks need. What a test reads, a test's own
// program among it, is no input of a release; what a production action
// reads is, though only a test needs it there.
type produced struct {
	actions map[string][]plan.Action
	// shared are, by place, the shared actions its production actions
	// need (a shared fetch, a shared build): no place's own, as no entity
	// owns one, but an input of each place that needs it.
	shared map[string][]plan.Action
	needs  map[string][]string
	owners graph.Owners
	held   map[entity.Ref]bool
	// unplanned are the places of projects that could not be planned,
	// each with why.
	unplanned map[string]string
}

// productionOf reads what a production build of an evaluation is made of.
func productionOf(evaluated evaluate.Evaluation) *produced {
	byLabel := make(map[string]plan.Action, len(evaluated.Actions))
	dependents := map[string][]string{}
	for _, action := range evaluated.Actions {
		byLabel[action.Label.String()] = action
	}
	for _, action := range evaluated.Actions {
		for _, need := range action.Needs {
			dependents[need.String()] = append(dependents[need.String()], action.Label.String())
		}
	}
	// testOnly is whether only tests and checks need an action: a test, a
	// check or what generates source in place, which no build runs, or one
	// that something needs and everything that needs it is test only.
	testOnly := map[string]bool{}
	var only func(label string, seen map[string]bool) bool
	only = func(label string, seen map[string]bool) bool {
		if known, said := testOnly[label]; said {
			return known
		}
		if seen[label] {
			return false
		}
		seen[label] = true
		action := byLabel[label]
		answer := action.IsTest() || action.IsCheck() || action.InPlace()
		if !answer && len(dependents[label]) > 0 {
			answer = true
			for _, by := range dependents[label] {
				if !only(by, seen) {
					answer = false
					break
				}
			}
		}
		testOnly[label] = answer
		return answer
	}
	out := &produced{actions: map[string][]plan.Action{}, shared: map[string][]plan.Action{}, needs: map[string][]string{}, owners: graph.Owning(evaluated.Entities), held: map[entity.Ref]bool{}, unplanned: map[string]string{}}
	for _, located := range evaluated.Entities {
		out.held[located.Ref] = true
	}
	for project, why := range evaluated.Unplanned {
		out.unplanned[path.Join(project.Repository, project.Root)] = why
	}
	type sharedInput struct {
		place string
		label model.Label
	}
	seen := map[sharedInput]bool{}
	for _, action := range evaluated.Actions {
		if !action.Built() || action.IsShared() || only(action.Label.String(), map[string]bool{}) {
			continue
		}
		at := placeOf(action)
		out.actions[at] = append(out.actions[at], action)
		// What it needs of another place: an action whose result it
		// reads or waits for, and the files of a project it is handed.
		var others []string
		queue := slices.Concat(action.Needs, action.ArtifactOnly, action.WholeOnly)
		for i := 0; i < len(queue); i++ {
			needed, known := byLabel[queue[i].String()]
			switch {
			case !known:
			case needed.IsShared():
				// Shared actions belong to no entity. Follow their inputs
				// once for each place that ships what they build.
				key := sharedInput{at, needed.Label}
				if !seen[key] {
					seen[key] = true
					out.shared[at] = append(out.shared[at], needed)
					queue = append(queue, needed.Needs...)
				}
			default:
				others = append(others, placeOf(needed))
			}
		}
		for _, handed := range action.Handed {
			others = append(others, path.Clean(path.Join(handed.Repository, handed.Root)))
		}
		for _, other := range others {
			if other != at && !slices.Contains(out.needs[at], other) {
				out.needs[at] = append(out.needs[at], other)
			}
		}
	}
	for at := range out.needs {
		sort.Strings(out.needs[at])
	}
	return out
}

// placeOf is where an action's project is in the workspace.
func placeOf(action plan.Action) string {
	return path.Clean(path.Join(action.Repository, action.ProjectRoot))
}

// repositoriesOf are the repositories what the actions of places are
// given is of, by the evaluation's names for them.
func (p *produced) repositoriesOf(places []string) []string {
	var actions []plan.Action
	for _, at := range places {
		actions = append(actions, p.actions[at]...)
		actions = append(actions, p.shared[at]...)
	}
	return givenOf(actions)
}

// givenOf are the repositories what actions are given is of.
func givenOf(actions []plan.Action) []string {
	seen := map[string]bool{}
	for _, action := range actions {
		seen[action.Repository] = true
		for _, handed := range action.Handed {
			seen[handed.Repository] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// owns are the places an entity owns.
func (p *produced) owns(ref entity.Ref) []string {
	var out []string
	for at := range p.actions {
		if owner, owned := p.owners.Of(at); owned && owner.Ref == ref {
			out = append(out, at)
		}
	}
	sort.Strings(out)
	return out
}

// A dependency's version can be needed even without reading its outputs.
func (p *produced) versionOwners(at string, visit func(entity.Ref)) {
	for _, action := range p.actions[at] {
		for _, provider := range action.VersionProviders {
			if owner, ok := p.owners.Of(path.Join(provider.Repository, provider.Root)); ok && owner.Repository == provider.Repository {
				visit(owner.Ref)
			}
		}
	}
}

// requires is, for each entity, the entities that own a place its own
// places need, through any number of places no entity owns.
func (p *produced) requires() map[entity.Ref][]entity.Ref {
	return p.owners.Dependencies(maps.Keys(p.actions), p.needs, p.versionOwners)
}

// closure is every place what entities own needs, transitively, theirs
// among them.
func (p *produced) closure(members []entity.Ref) []string {
	seen := map[string]bool{}
	var queue []string
	add := func(at string) {
		if !seen[at] {
			seen[at] = true
			queue = append(queue, at)
		}
	}
	included := map[entity.Ref]bool{}
	include := func(member entity.Ref) {
		if !included[member] {
			included[member] = true
			for _, at := range p.owns(member) {
				add(at)
			}
		}
	}
	for _, member := range members {
		include(member)
	}
	for i := 0; i < len(queue); i++ {
		p.versionOwners(queue[i], include)
		for _, next := range p.needs[queue[i]] {
			add(next)
		}
	}
	sort.Strings(queue)
	return queue
}

// inputs are a place's own inputs: each of its production actions as it
// was declared, and each file of its repository it is given, by its path
// and the version control system's identity of it at the commit, read of
// files (each repository's files, by the evaluation's name for it).
func (p *produced) inputs(at string, files func(repository string) []vcs.File) (string, error) {
	sum := &strings.Builder{}
	actions := slices.Concat(p.actions[at], p.shared[at])
	sort.Slice(actions, func(i, j int) bool { return actions[i].Label.String() < actions[j].Label.String() })
	marshal := proto.MarshalOptions{Deterministic: true}
	for _, action := range actions {
		declared, err := marshal.Marshal(action.Declared)
		if err != nil {
			return "", err
		}
		told, err := marshal.Marshal(action.Context)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "action %s\n%d\n%s\n%d\n%s\n", action.Label, len(declared), declared, len(told), told)
		for _, key := range slices.Sorted(maps.Keys(action.VersionProviders)) {
			provider := action.VersionProviders[key]
			owner, _ := p.owners.Of(path.Join(provider.Repository, provider.Root))
			fmt.Fprintf(sum, "version %q %q %q %q %q\n", key, provider.Repository, provider.Root, provider.Plugin, owner.Ref.String())
		}
		for _, key := range slices.Sorted(maps.Keys(action.Environment)) {
			fmt.Fprintf(sum, "environment %q=%q\n", key, action.Environment[key])
		}
		for _, need := range action.Needs {
			fmt.Fprintf(sum, "needs %s\n", need)
		}
		for _, arranged := range action.Arranged {
			fmt.Fprintf(sum, "arranged %q %v %x\n", arranged.Path, arranged.Executable, sha256.Sum256(arranged.Content))
		}
		// What it is given, of each repository its files are of, each by
		// the repository's name and its path there.
		given := map[string]vcs.File{}
		for _, group := range action.Sources {
			fmt.Fprintf(sum, "sources %q %q %v\n", group.Directory, group.Patterns, group.Committed)
		}
		for _, file := range action.WorkspaceFiles {
			fmt.Fprintf(sum, "workspace %q\n", file)
		}
		for _, handed := range action.Handed {
			fmt.Fprintf(sum, "handed %q %q %q %q\n", handed.Repository, handed.Root, handed.Patterns, handed.Into)
		}
		// Only the files beneath where each selection is rooted are asked
		// of: a repository holds many more.
		within := map[string][]string{}
		for _, group := range action.Sources {
			within[action.Repository] = append(within[action.Repository], group.Directory)
		}
		for _, file := range action.WorkspaceFiles {
			within[action.Repository] = append(within[action.Repository], file)
		}
		for _, handed := range action.Handed {
			within[handed.Repository] = append(within[handed.Repository], handed.Root)
		}
		for _, repository := range slices.Sorted(maps.Keys(within)) {
			listed := files(repository)
			for _, directory := range within[repository] {
				for _, file := range beneath(listed, directory) {
					if action.Gives(repository, file.Path) {
						given[repository+"\x00"+file.Path] = file
					}
				}
			}
		}
		for _, key := range slices.Sorted(maps.Keys(given)) {
			file := given[key]
			fmt.Fprintf(sum, "file %q %s %s\n", key, file.Mode, file.Object)
		}
	}
	digest := sha256.Sum256([]byte(sum.String()))
	return hex.EncodeToString(digest[:]), nil
}

// beneath are the files of a listing, sorted by path, at or within a
// path of the repository; all of them for its root.
func beneath(files []vcs.File, at string) []vcs.File {
	at = path.Clean(at)
	if at == "." || at == "" {
		return files
	}
	// The file of that path, then those within it, which sort together
	// after their directory's name and a slash, whatever sorts between.
	var out []vcs.File
	if i := sort.Search(len(files), func(i int) bool { return files[i].Path >= at }); i < len(files) && files[i].Path == at {
		out = append(out, files[i])
	}
	within := at + "/"
	for i := sort.Search(len(files), func(i int) bool { return files[i].Path >= within }); i < len(files) && strings.HasPrefix(files[i].Path, within); i++ {
		out = append(out, files[i])
	}
	return out
}

// judging judges, for one planning, whether units are as their last
// releases were built: it evaluates the workspace each release recorded,
// once for the planning, and compares the closure each unit had there
// with the one it has now. What it made is removed when the planning
// ends (close).
type judging struct {
	builds *builds
	now    *produced
	// entities are the entities the workspace knows now, by where they
	// live: what an evaluation of a recorded workspace is told of those
	// of its repositories.
	entities []record.Located

	mu       sync.Mutex
	recorded map[string]*recordedWorkspace
	listings map[[2]string][]vcs.File
	commits  map[string]string
	made     []string
}

// recordedWorkspace is a workspace a release recorded, evaluated; or why
// it could not be.
type recordedWorkspace struct {
	produced *produced
	resolved *release.Resolved
	// names are, by the record's name for each repository, the name the
	// workspace holds it by now; and commits where each stood, by that.
	names, commits map[string]string
	why            string
}

// newJudging judges against the workspace as an evaluation of it says
// it stands now.
func newJudging(bs *builds, evaluated evaluate.Evaluation, now *produced) *judging {
	return &judging{builds: bs, now: now, entities: evaluated.Entities, recorded: map[string]*recordedWorkspace{}, listings: map[[2]string][]vcs.File{}, commits: map[string]string{}}
}

// close removes what judging made: the files of each recorded workspace.
func (j *judging) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, dir := range j.made {
		// Its own to delete: a directory made beneath the daemon's own,
		// for this planning alone.
		_ = os.RemoveAll(dir)
	}
	j.made = nil
}

// AsReleased implements release.Judge.
func (j *judging) AsReleased(ctx context.Context, last release.Last) (release.Verdict, error) {
	then, err := j.evaluated(ctx, last)
	if err != nil {
		return release.Verdict{}, err
	}
	if then.why != "" {
		return release.Verdict{Differs: then.why}, nil
	}
	for _, member := range last.Members {
		if !then.produced.held[member] {
			return release.Verdict{Differs: fmt.Sprintf("the workspace its release %s recorded does not hold %s", last.Tag, member.Name)}, nil
		}
	}
	verdict := release.Verdict{Flavours: map[entity.Ref]string{}}
	for _, member := range last.Members {
		if settings, ok := then.resolved.Of(member); ok {
			verdict.Flavours[member] = settings.Flavour
		}
	}
	thenPlaces, nowPlaces := then.produced.closure(last.Members), j.now.closure(last.Members)
	nowFiles, err := j.files(ctx, j.now.repositoriesOf(nowPlaces), func(name string) (string, string, error) {
		commit, err := j.commitNow(ctx, name)
		return name, commit, err
	})
	if err != nil {
		return release.Verdict{}, err
	}
	thenFiles, err := j.files(ctx, then.produced.repositoriesOf(thenPlaces), func(name string) (string, string, error) {
		commit, known := then.commits[name]
		if !known {
			return "", "", fmt.Errorf("the workspace %s recorded holds no repository %q", last.Tag, name)
		}
		return name, commit, nil
	})
	if err != nil {
		return release.Verdict{}, err
	}
	differs, requirement, err := compared(then.produced, j.now, thenPlaces, nowPlaces, last.Members, thenFiles, nowFiles, last.Tag)
	if err != nil {
		return release.Verdict{}, err
	}
	verdict.Differs, verdict.Requirement = differs, requirement
	return verdict, nil
}

// compared says what differs between a unit's closure in the workspace
// its release recorded (then) and now, of the members given: empty where
// nothing does, and the entity required whose inputs differ where that
// is said.
func compared(then, now *produced, thenPlaces, nowPlaces []string, of []entity.Ref, thenFiles, nowFiles func(string) []vcs.File, tag string) (string, entity.Ref, error) {
	members := map[entity.Ref]bool{}
	for _, member := range of {
		members[member] = true
	}
	places := map[string]bool{}
	for _, at := range append(slices.Clone(thenPlaces), nowPlaces...) {
		places[at] = true
	}
	var own, required, unowned string
	var requirement entity.Ref
	for _, at := range slices.Sorted(maps.Keys(places)) {
		if why, failed := then.unplanned[at]; failed && why != "" {
			if own == "" {
				own = fmt.Sprintf("%s could not be planned in the workspace its release %s recorded", at, tag)
			}
			continue
		}
		_, before := then.actions[at]
		_, after := now.actions[at]
		same := before && after
		if same {
			was, err := then.inputs(at, thenFiles)
			if err != nil {
				return "", entity.Ref{}, err
			}
			is, err := now.inputs(at, nowFiles)
			if err != nil {
				return "", entity.Ref{}, err
			}
			same = was == is
		}
		if same {
			continue
		}
		owner, owned := now.owners.Of(at)
		if !owned {
			owner, owned = then.owners.Of(at)
		}
		// A place built on one side alone is the unit's own change: it
		// requires what it did not, or no longer what it did. A
		// requirement is named only where it is there on both sides, and
		// differs.
		if !before || !after {
			if own == "" {
				own = fmt.Sprintf("what it is built with is not what its release %s was built with: %s is there on one side alone", tag, at)
			}
			continue
		}
		switch {
		case owned && members[owner.Ref]:
			if own == "" {
				own = fmt.Sprintf("what %s is built from at %s is not what its release %s was built from", owner.Ref.Name, at, tag)
			}
		case owned:
			if required == "" {
				required, requirement = fmt.Sprintf("%s is not what its release %s was built with", owner.Ref.Name, tag), owner.Ref
			}
		case unowned == "":
			unowned = fmt.Sprintf("%s, which no entity owns, is not what its release %s was built with", at, tag)
		}
	}
	// A requirement that differs is said first: what a unit is handed of
	// it is among its own inputs too, and differs with it.
	switch {
	case required != "":
		return required, requirement, nil
	case own != "":
		return own, entity.Ref{}, nil
	}
	return unowned, entity.Ref{}, nil
}

// commitNow is where a repository of the workspace stands now.
func (j *judging) commitNow(ctx context.Context, repository string) (string, error) {
	j.mu.Lock()
	commit, known := j.commits[repository]
	j.mu.Unlock()
	if known {
		return commit, nil
	}
	standing, err := j.builds.workspace.Standing(ctx, repository)
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	j.commits[repository] = standing.Revision
	j.mu.Unlock()
	return standing.Revision, nil
}

// files lists, by an evaluation's name for each repository it names,
// its files at a commit, each repository listed once for the planning:
// which repository of the workspace and which commit is said by which.
func (j *judging) files(ctx context.Context, names []string, which func(name string) (today, commit string, err error)) (func(string) []vcs.File, error) {
	out := map[string][]vcs.File{}
	for _, name := range names {
		today, commit, err := which(name)
		if err != nil {
			return nil, err
		}
		key := [2]string{today, commit}
		j.mu.Lock()
		files, known := j.listings[key]
		j.mu.Unlock()
		if !known {
			if files, err = j.builds.workspace.Files(ctx, today, commit); err != nil {
				return nil, err
			}
			j.mu.Lock()
			j.listings[key] = files
			j.mu.Unlock()
		}
		out[name] = files
	}
	return func(name string) []vcs.File { return out[name] }, nil
}

// evaluated is the workspace a release recorded, evaluated, once for the
// planning: every repository the record names, at its commit, by its
// recorded name, and no other. Where it cannot be had (a repository the
// workspace does not hold, a commit its remote has none of) or does not
// evaluate, why is said, and nothing is compared; what failed (the grid,
// a remote that could not be reached, a cancellation) is an error.
func (j *judging) evaluated(ctx context.Context, last release.Last) (*recordedWorkspace, error) {
	key := last.Repository + "\x00" + last.Record.Text()
	j.mu.Lock()
	if known, said := j.recorded[key]; said {
		j.mu.Unlock()
		return known, nil
	}
	j.mu.Unlock()
	out, err := j.evaluate(ctx, last)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.recorded[key] = out
	j.mu.Unlock()
	return out, nil
}

func (j *judging) evaluate(ctx context.Context, last release.Last) (*recordedWorkspace, error) {
	workspace := j.builds.workspace
	out := &recordedWorkspace{names: map[string]string{}, commits: map[string]string{}}
	for i, each := range last.Record.Workspace() {
		today := each.Repository
		if i == 0 {
			today = last.Repository
		} else if !workspace.Holding(today) {
			out.why = fmt.Sprintf("its release %s was made in a workspace that held %s, which this one does not", last.Tag, each.Repository)
			return out, nil
		}
		out.names[each.Repository], out.commits[today] = today, each.Commit
	}
	under := filepath.Join(filepath.Dir(j.builds.tools), recordedDirectory)
	if err := os.MkdirAll(under, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(under, "release-")
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.made = append(j.made, dir)
	j.mu.Unlock()
	// Each repository is brought, and evaluated, by the name the
	// workspace holds it by now, a name it checked: never by a name read
	// from the tag, which is its repository's word. So a release made
	// from a checkout and planned in a workspace, or the other way, is
	// one repository on both sides.
	tree := source.Tree{Root: dir, Paths: map[string]string{}}
	for _, each := range last.Record.Workspace() {
		today := out.names[each.Repository]
		into, at := dir, "."
		if today != "" {
			into, at = filepath.Join(dir, today), today
			if err := os.Mkdir(into, 0o700); err != nil {
				return nil, err
			}
		}
		tree.Paths[today] = at
		err := workspace.Bring(ctx, today, each.Commit, into)
		switch {
		case errors.Is(err, vcs.ErrNoRevision):
			out.why = fmt.Sprintf("its release %s recorded %s at a commit neither it nor where it was brought from has", last.Tag, each.Repository)
			return out, nil
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("the workspace %s recorded could not be brought: %w", last.Tag, err)
		}
	}
	// What the workspace knows of the entities of the repositories the
	// record names, as a build of it would be told, each repository by
	// the record's name for it.
	held := map[string]bool{}
	for _, today := range out.names {
		held[today] = true
	}
	var known []record.Located
	if !workspace.Alone() {
		for _, located := range j.entities {
			if held[located.Repository] {
				known = append(known, located)
			}
		}
	}
	snapshot, err := new(source.Keeper).TakeUnwatched(ctx, tree)
	if err != nil {
		return nil, err
	}
	session, err := evaluate.NewSession(j.builds.plugins, evaluate.RetentionLimits{Records: retainedRecords, WireBytes: retainedWireBytes}, 1, j.builds.answers, func(context.Context) (evaluate.Source, []record.Located, error) {
		return snapshot, known, nil
	})
	if err != nil {
		return nil, err
	}
	defer session.Close()
	session.Evaluating(j.builds.executionRoot, j.builds.executionPlatform(), j.builds.evaluations)
	evaluated, err := session.Planned(ctx)
	var mistake *model.Mistake
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &mistake):
		out.why = fmt.Sprintf("the workspace its release %s recorded does not evaluate", last.Tag)
		return out, nil
	case err != nil:
		return nil, err
	}
	out.produced = productionOf(evaluated)
	if out.resolved, err = release.Resolve(releasing(evaluated)); err != nil {
		out.why = fmt.Sprintf("what the workspace its release %s recorded says of how its entities are released is mistaken", last.Tag)
		out.produced = nil
	}
	return out, nil
}

// recordedDirectory is where, beside the daemon's builds, the workspaces
// releases recorded are brought while a planning judges them.
const recordedDirectory = "recorded"
