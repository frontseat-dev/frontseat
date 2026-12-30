package source

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

func TestAllReusesOnlyCompleteListings(t *testing.T) {
	tree, _ := one(t)
	testfiles.Tree(t, tree.Root, map[string]string{"lib/plain": "a", "other/sub/.config/input": "b"})
	if err := os.Symlink("plain", filepath.Join(tree.Root, "lib", "alias")); err != nil {
		t.Fatal(err)
	}
	k := new(Keeper)
	run := take(t, k, tree)
	selectAll := func(s *Snapshot, dir string, want ...string) {
		t.Helper()
		files, err := s.Within(t.Context(), "", dir, []string{pattern.All("**")})
		if err != nil || !slices.Equal(files, want) {
			t.Fatalf("%s: %q %v, want %q", dir, files, err, want)
		}
	}
	selectAll(run, "lib", "lib/alias", "lib/plain")
	selectAll(run, "other", "other/sub/.config/input")
	if extra := run.repositories[""].listings[pattern.All("lib")]; extra == nil || len(extra.names) != 0 {
		t.Error("complete directory was listed again or request was forgotten")
	}
	held := run.Holding()
	if !take(t, k, tree).Holds(t.Context(), held) {
		t.Fatal("identical tree failed validation")
	}
	watch := run.Looks()
	testfiles.Tree(t, tree.Root, map[string]string{"lib/.new/input": "c"})
	fresh := take(t, k, tree)
	if fresh.Holds(t.Context(), held) {
		t.Fatal("new hidden file did not invalidate the listing")
	}
	selectAll(fresh, "lib", "lib/.new/input", "lib/alias", "lib/plain")
	now, err := watch.lookAt(t.Context(), watch.clock())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := now.files["lib/.new/input"]; !ok {
		t.Fatal("new hidden file was not watched")
	}
}

func TestAllAfterAWriteAndAnEmptyHiddenDirectory(t *testing.T) {
	tree, _ := one(t)
	testfiles.Tree(t, tree.Root, map[string]string{"lib/plain": "a"})
	k := new(Keeper)
	run := take(t, k, tree)
	files := func(want ...string) {
		t.Helper()
		got, err := run.Glob(t.Context(), "", []string{pattern.All("lib/**")})
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %q %v, want %q", got, err, want)
		}
	}
	files("lib/plain")
	held := run.Holding()
	if err := os.Mkdir(filepath.Join(tree.Root, "lib", ".new"), 0700); err != nil {
		t.Fatal(err)
	}
	if !take(t, k, tree).Holds(t.Context(), held) {
		t.Error("empty hidden directory changed file selection")
	}
	if err := run.Apply("", Change{Path: "lib/.new/input", Kind: Create, Content: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	files("lib/.new/input", "lib/plain")
	from, ok, err := run.Digest(t.Context(), "", "lib/.new/input")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := run.Apply("", Change{Path: "lib/.new/input", Kind: Delete, From: from}); err != nil {
		t.Fatal(err)
	}
	files("lib/plain")
}

func TestUnsettledListedReadRechecksOnlyItsOwnContent(t *testing.T) {
	tree, file := one(t)
	testfiles.Tree(t, tree.Root, map[string]string{"other": "stable"})
	k := &Keeper{fileSystem: dating, now: later}
	first := take(t, k, tree)
	read := func(name string) {
		t.Helper()
		if _, found, err := first.Digest(t.Context(), "", name); err != nil || !found {
			t.Fatal(name, found, err)
		}
	}
	read("other")
	before := first.Holding()
	// Keep the file inside the settlement window regardless of test speed.
	k.now = func() time.Time { return time.Unix(0, 0) }
	read("file")
	held := first.Holding()
	if held == nil {
		t.Fatal("one unsettled read discarded the entire baseline")
	}
	for range 2 {
		next := take(t, k, tree)
		if !next.Holds(t.Context(), before) || next.Hashed() != 0 {
			t.Fatal("the unchanged listing should need no reads")
		}
		if !next.Holds(t.Context(), held) || next.Hashed() != 1 {
			t.Fatalf("expected one content check despite matching metadata, got %d", next.Hashed())
		}
	}
	if err := os.WriteFile(file, []byte("new text"), 0644); err != nil {
		t.Fatal(err)
	}
	check := func(hashes int) {
		t.Helper()
		next := take(t, k, tree)
		changes, ok := next.InputChanges(t.Context(), held)
		if !ok || !slices.Equal(changes[""], []string{"file"}) || next.Hashed() != hashes {
			t.Fatalf("changed %v, localized %v, hashed %d, want only file and %d hashes", changes, ok, next.Hashed(), hashes)
		}
	}
	check(1)
	k.now = later
	check(1)
	check(0)
}

func TestUnchangedListingSharesRevisionButNotReadHistory(t *testing.T) {
	UseDatedStorage(t)
	tree, file := one(t)
	k := &Keeper{now: later}
	first := take(t, k, tree)
	unread := first.holding()
	if _, found, err := first.Digest(t.Context(), "", "file"); err != nil || !found {
		t.Fatal(found, err)
	}
	read := first.holding()
	check := func(s *Snapshot, h *Holding, want ...string) {
		t.Helper()
		got, ok := s.InputChanges(t.Context(), h)
		if !ok || !slices.Equal(got[""], want) {
			t.Fatal(got, ok, want)
		}
	}
	next := take(t, k, tree)
	check(next, unread)
	check(next, read)
	carried := next.holding()
	for _, h := range []*Holding{unread, read, carried} {
		if h.repositories[""].listed.revision != next.repositories[""].revision || next.repositories[""].revision == nil {
			t.Fatal("identical listings did not share a revision")
		}
	}
	if err := os.WriteFile(file, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	edited := take(t, k, tree)
	check(edited, read, "file")
	if edited.holding().repositories[""].listed.revision != read.repositories[""].listed.revision {
		t.Fatal("a settled edit did not advance the verified listing")
	}
	check(edited, read, "file")
	if edited.holding().repositories[""].listed.revision == next.repositories[""].revision {
		t.Fatal("edit inherited old revision")
	}
	// The graph has advanced. Comparing the original snapshot forces a
	// fresh check, which fails because the file on disk has changed.
	if _, ok := first.InputChanges(t.Context(), read); ok {
		t.Fatal("reused an obsolete snapshot after the graph advanced")
	}
	if err := os.WriteFile(file, []byte("as it is"), 0644); err != nil {
		t.Fatal(err)
	}
	restored := take(t, k, tree)
	check(restored, unread, "file")
	check(restored, carried)
	check(restored, read)
}

func TestHiddenListingDigestBelongsToOneListing(t *testing.T) {
	tree, _ := one(t)
	k := &Keeper{now: later}
	testfiles.Tree(t, tree.Root, map[string]string{".hidden/input": "old"})
	s := take(t, k, tree)
	hash := func() heldListing {
		t.Helper()
		o, err := s.listAt(t.Context(), s.repositories[""], ".hidden")
		if err != nil {
			t.Fatal(err)
		}
		return o.evidence()
	}
	a, b := hash(), hash()
	if a.links == nil || a.links != b.links {
		t.Fatal("rehashed the same watched listing")
	}
	if err := s.Apply("", Change{Kind: Create, Path: ".hidden/added", Content: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if a.holds(hash()) {
		t.Fatal("digest survived a write")
	}
}

func TestListedReadsSharedAcrossBuildPhases(t *testing.T) {
	tree, file := one(t)
	k := &Keeper{fileSystem: dating, now: func() time.Time { return time.Unix(0, 0) }}
	baseline := func() *Holding {
		s := take(t, k, tree)
		if _, ok, err := s.Digest(t.Context(), "", "file"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return s.holding()
	}
	old := baseline()
	if err := os.WriteFile(file, []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	current := baseline()
	for range 2 {
		s := take(t, k, tree)
		ctx, finish := s.WithValidation(t.Context())
		for _, h := range []*Holding{old, current, old} {
			changes, ok := s.InputChanges(ctx, h)
			if !ok || (len(changes) > 0) != (h == old) {
				t.Fatalf("old=%v, changes=%v, localized=%v", h == old, changes, ok)
			}
		}
		finish()
		if n := s.Hashed(); n != 1 {
			t.Fatalf("hashed one file %d times in one build", n)
		}
	}
}

func TestCancelledListingReleasesItsBaseline(t *testing.T) {
	tree, file := one(t)
	k := &Keeper{fileSystem: dating, now: later}
	old := take(t, k, tree)
	if _, ok, err := old.Digest(t.Context(), "", "file"); !ok || err != nil {
		t.Fatal(err)
	}
	h := old.Holding()
	if err := os.WriteFile(file, []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	s := take(t, k, tree)
	ctx, finish := s.WithValidation(t.Context())
	defer finish()
	repo := s.repositories[""]
	if err := s.beginHash(ctx, repo, "file", s.knows(repo, "file")); err != nil {
		t.Fatal(err)
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan bool, 1)
	go func() { _, ok := s.InputChanges(child, h); done <- ok }()
	deadline := time.After(2 * time.Second)
	for {
		s.mu.Lock()
		waiting := repo.hashing["file"] != nil
		s.mu.Unlock()
		if waiting {
			break
		}
		select {
		case <-deadline:
			s.endHash(repo, "file")
			t.Fatal("no reader waited")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Error("cancelled validation succeeded")
		}
	case <-deadline:
		t.Error("cancelled phase held the baseline")
	}
	s.endHash(repo, "file")
	if files, ok := s.InputChanges(ctx, h); !ok || !slices.Equal(files[""], []string{"file"}) {
		t.Fatal(files, ok)
	}
}

func TestValidationReadFollowsWritesAndDeviceTrust(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		tree, _ := one(t)
		k := &Keeper{fileSystem: dating, now: func() time.Time { return time.Unix(0, 0) }}
		if !trusted {
			k.fileSystem = exfat
		}
		s := take(t, k, tree)
		ctx, finish := s.WithValidation(t.Context())
		defer finish()
		nested, leave := s.WithValidation(ctx)
		before, ok, err := s.ValidationDigest(nested, "", "file")
		leave()
		if err != nil || !ok {
			t.Fatal(err, ok)
		}
		same, ok, err := s.ValidationDigest(ctx, "", "file")
		if err != nil || !ok || same != before {
			t.Fatal(err, ok, same)
		}
		want := 2
		if trusted {
			want = 1
		}
		if s.Hashed() != want {
			t.Fatalf("trusted %v: hashed %d times, want %d", trusted, s.Hashed(), want)
		}
		for range 2 {
			batch := s.ValidationBatch(ctx)
			for range 2 {
				hash, _, _, found, err := batch.File(ctx, "", "file")
				if err != nil || !found || hash != before {
					t.Fatal(err, found, hash)
				}
			}
			batch.Close()
			if !trusted {
				want++
			}
			if n := s.Hashed(); n != want {
				t.Fatalf("trusted %v: comparison hashed %d times, want %d", trusted, n, want)
			}
		}
		if err := s.Apply("", Change{Path: "file", Kind: Replace, From: before, Content: []byte("replaced")}); err != nil {
			t.Fatal(err)
		}
		after, ok, err := s.ValidationDigest(ctx, "", "file")
		if err != nil || !ok || after == before {
			t.Fatal("stale digest after write", after, ok, err)
		}
	}
}

func TestPluginAndStagingReadersCloseIndependently(t *testing.T) {
	tree, _ := one(t)
	s := take(t, &Keeper{fileSystem: dating, now: func() time.Time { return time.Unix(0, 0) }}, tree)
	ctx, finish := s.WithValidation(t.Context())
	defer finish()
	plugin, leave := s.WithValidation(ctx)
	defer leave()
	stage := s.ValidationBatch(ctx)
	defer stage.Close()
	want, ok, err := s.ValidationDigest(plugin, "", "file")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	check := func() {
		t.Helper()
		got, _, _, found, err := stage.File(ctx, "", "file")
		if err != nil || !found || got != want || s.Hashed() != 1 {
			t.Fatalf("stage got %q, %v, %v after %d hashes", got, found, err, s.Hashed())
		}
	}
	check()
	leave()
	if _, _, err := s.ValidationDigest(plugin, "", "file"); err == nil {
		t.Error("closed plugin reader still admitted work")
	}
	reopened, stop := s.WithValidation(plugin)
	defer stop()
	if _, _, err := s.ValidationDigest(reopened, "", "file"); err == nil {
		t.Error("derived phase reopened closed plugin reader")
	}
	check()
	finish()
	late := s.ValidationBatch(ctx)
	defer late.Close()
	if _, _, _, _, err := late.File(ctx, "", "file"); err == nil {
		t.Error("new batch reopened closed build")
	}
	check()
	stage.Close()
	if _, _, _, _, err := stage.File(ctx, "", "file"); err == nil {
		t.Error("closed staging reader still admitted work")
	}
}

func TestValidationClosureCoversLiveReadsAndCancellation(t *testing.T) {
	tree, _ := one(t)
	s := take(t, &Keeper{fileSystem: exfat}, tree)
	ctx, finish := s.WithValidation(t.Context())
	batch := s.ValidationBatch(ctx)
	if _, found, err := s.ValidationDigest(ctx, "", "file"); err != nil || !found {
		t.Fatal(found, err)
	}
	if _, _, _, found, err := batch.File(ctx, "", "missing"); err != nil || found {
		t.Fatal(found, err)
	}
	baseline := s.holding()
	if _, ok := s.InputChanges(ctx, baseline); !ok {
		t.Fatal("live phase could not validate baseline")
	}
	finish()
	batch.Close()
	before := s.Hashed()
	if _, ok := s.InputChanges(ctx, baseline); ok || before != s.Hashed() {
		t.Error("closed phase validated baseline")
	}
	if _, _, err := s.ValidationDigest(ctx, "", "file"); err == nil {
		t.Error("closed phase read untrusted file")
	}
	if _, _, _, _, err := batch.File(ctx, "", "missing"); err == nil {
		t.Error("closed batch checked unlisted file")
	}
	base, cancel := context.WithCancel(t.Context())
	local := s.ValidationBatch(base)
	defer local.Close()
	cancel()
	if _, _, _, _, err := local.File(t.Context(), "", "file"); err != context.Canceled {
		t.Fatalf("cancelled base got %v", err)
	}
}

func TestSettledValidationRequiresEvidenceOnUntrustedStorage(t *testing.T) {
	for _, trusted := range []bool{true, false} {
		tree, file := one(t)
		k := &Keeper{fileSystem: dating, now: later}
		if !trusted {
			k.fileSystem = exfat
		}
		s := take(t, k, tree)
		ctx, finish := s.WithValidation(t.Context())
		defer finish()
		hash, found, err := s.ValidationDigest(ctx, "", "file")
		if err != nil || !found {
			t.Fatal(found, err)
		}
		batch := s.ValidationBatch(ctx)
		for range 2 {
			got, _, _, ok, err := batch.File(ctx, "", "file")
			if err != nil || !ok || got != hash {
				t.Fatal(ok, err)
			}
		}
		defer batch.Close()
		want := 1
		if !trusted {
			want = 2
		}
		if s.Hashed() != want {
			t.Errorf("trusted %t: hashed %d times, want %d", trusted, s.Hashed(), want)
		}
		if trusted {
			continue
		}
		rewriteWithMatchingMetadata(t, file, s.repositories[""])
		next := s.ValidationBatch(ctx)
		defer next.Close()
		if _, _, _, _, err := next.File(ctx, "", "file"); err == nil {
			t.Fatal("new batch reused a stale settled digest")
		}
		if got := s.Hashed() - want; got != 1 {
			t.Errorf("mismatch hashed the file %d times, want once", got)
		}
		if _, _, _, _, err := batch.File(ctx, "", "file"); err == nil {
			t.Error("open batch reused the contradicted digest")
		}
		if _, _, _, ok := s.Known(tree.Root, "file"); ok {
			t.Error("a contradicted digest remained known")
		}
		if _, _, _, err := s.File(file); err == nil {
			t.Error("a later lookup reused the contradicted digest")
		}
	}
}
