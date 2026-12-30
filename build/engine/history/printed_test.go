package history

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func TestEmptyOutputOnlyAllocatesItsOwnDigest(t *testing.T) {
	record := begin(t, opened(t, t.TempDir()), firstRun)
	first, err := record.Print(nil)
	if err != nil {
		t.Fatal(err)
	}
	first.Hash = "changed"
	var got *buildv1.Digest
	allocs := testing.AllocsPerRun(100, func() {
		got, err = record.Print([]byte{})
	})
	sum := sha256.Sum256(nil)
	if err != nil || got.GetHash() != hex.EncodeToString(sum[:]) || got.GetSizeBytes() != 0 || got == first {
		t.Fatalf("empty output digest %v, error %v", got, err)
	}
	if allocs > 1 {
		t.Fatalf("empty output allocated %g times, want only the digest", allocs)
	}
}

// The ids of the runs these tests make.
const (
	firstRun  = "build_0123456789ab"
	secondRun = "build_ba9876543210"
)

// opened is a store of runs in a directory, let go of when the test ends.
func opened(t *testing.T, dir string) *Store {
	t.Helper()
	kept, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kept.Release)
	return kept
}

// begin is a run of a store, its record closed when the test ends.
func begin(t *testing.T, kept *Store, id string) *Record {
	t.Helper()
	record, err := kept.Begin(&buildv1.Build{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = record.Close() })
	return record
}

// printed has a run print content, and returns its digest.
func printed(t *testing.T, record *Record, content []byte) *buildv1.Digest {
	t.Helper()
	digest, err := record.Print(content)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// finished records that an action of a run ended with result, and ends
// the run's record.
func finished(t *testing.T, record *Record, result *buildv1.ActionResult) {
	t.Helper()
	if err := record.Event(&buildv1.BuildEvent{Sequence: 1, Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: result}}}); err != nil {
		t.Fatal(err)
	}
	if err := record.Close(); err != nil {
		t.Fatal(err)
	}
}

// after lets a store go and opens its directory again, as the daemon
// after does, and returns the store and the one run it reads.
func after(t *testing.T, kept *Store, dir string) (*Store, Read) {
	t.Helper()
	kept.Release()
	next := opened(t, dir)
	runs, err := next.All()
	if err != nil || len(runs) != 1 {
		t.Fatalf("the daemon after reads %d runs, err %v; want the one", len(runs), err)
	}
	t.Cleanup(func() { _ = runs[0].Record.Close() })
	return next, runs[0]
}

// holding returns the files beneath a directory that hold content.
func holding(t *testing.T, dir string, content []byte) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(at string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		if held, err := os.ReadFile(at); err == nil && bytes.Equal(held, content) {
			found = append(found, at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// says checks that a record says it printed content under a digest.
func says(t *testing.T, record *Record, digest *buildv1.Digest, content []byte) {
	t.Helper()
	file, err := record.Printed(digest)
	if err != nil {
		t.Errorf("what was printed as %s: %v", digest.GetHash(), err)
		return
	}
	defer file.Close()
	if got, err := io.ReadAll(file); err != nil || !bytes.Equal(got, content) {
		t.Errorf("the run says it printed %q, err %v; want %q", got, err, content)
	}
}

// What a run prints that a run before it printed is not written again:
// a build with nothing to do prints what the one before it did, and
// writing it again for each was most of what such a build cost.
func TestWhatARunPrintsThatAnotherPrintedIsNotWrittenAgain(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	content := []byte("ok  \texample.com/a\t0.1s\n")
	printed(t, begin(t, kept, firstRun), content)
	was := holding(t, dir, content)
	if len(was) != 1 {
		t.Fatalf("what was printed is kept in %v; want one file", was)
	}
	before, err := os.Stat(was[0])
	if err != nil {
		t.Fatal(err)
	}

	second := begin(t, kept, secondRun)
	digest := printed(t, second, content)
	now := holding(t, dir, content)
	if len(now) != 1 || now[0] != was[0] {
		t.Fatalf("what two runs printed alike is kept in %v; want the one file the first run wrote, %s", now, was[0])
	}
	if after, err := os.Stat(now[0]); err != nil || !os.SameFile(before, after) {
		t.Errorf("the file was written again for the second run (err %v); want it left as it was", err)
	}
	says(t, second, digest, content)
}

// What a run printed is kept while any run the store keeps names it, and
// not once none does.
func TestWhatARunPrintedIsKeptWhileARunNamesIt(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	content := []byte("printed by both")
	var records []*Record
	var digest *buildv1.Digest
	for _, id := range []string{firstRun, secondRun} {
		record := begin(t, kept, id)
		// Twice in a run: it names it once.
		for range 2 {
			digest = printed(t, record, content)
		}
		if err := record.Close(); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}

	if err := kept.Drop(firstRun); err != nil {
		t.Fatal(err)
	}
	says(t, records[1], digest, content)
	if err := kept.Drop(secondRun); err != nil {
		t.Fatal(err)
	}
	if left := holding(t, dir, content); len(left) != 0 {
		t.Errorf("what no run names any more is still kept, in %v", left)
	}
}

// The daemon after takes up what the runs it reads name of what was
// printed, and removes what none of them names: what was being written
// when a daemon died, and what was written for an event never written.
func TestADaemonKeepsWhatTheRunsBeforeItNameAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	record := begin(t, kept, firstRun)
	named, unnamed, rewritten := []byte("named"), []byte("never named"), []byte("rewritten")
	stdout := printed(t, record, named)
	printed(t, record, unnamed)
	content := printed(t, record, rewritten)
	finished(t, record, &buildv1.ActionResult{Label: "//a:b", Stdout: stdout, Rewrites: []*buildv1.Rewrite{{Content: content}}})
	half := filepath.Join(dir, printedDir, writing+"123")
	if err := os.WriteFile(half, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}

	next, run := after(t, kept, dir)
	says(t, run.Record, stdout, named)
	says(t, run.Record, content, rewritten)
	if left := holding(t, dir, unnamed); len(left) != 0 {
		t.Errorf("what no run names is still kept, in %v", left)
	}
	if _, err := os.Stat(half); err == nil {
		t.Error("what was being written when the daemon died is still there")
	}
	if err := next.Drop(firstRun); err != nil {
		t.Fatal(err)
	}
	if left := append(holding(t, dir, named), holding(t, dir, rewritten)...); len(left) != 0 {
		t.Errorf("what the run let go named is still kept, in %v", left)
	}
}

// lost has a run print content as an action's output and end, removes
// what was printed, and returns the daemon after, the run it reads and
// the digest the run names.
func lost(t *testing.T, content []byte) (*Store, Read, *buildv1.Digest) {
	t.Helper()
	dir := t.TempDir()
	kept := opened(t, dir)
	record := begin(t, kept, firstRun)
	stdout := printed(t, record, content)
	finished(t, record, &buildv1.ActionResult{Label: "//a:b", Stdout: stdout})
	if err := os.Remove(filepath.Join(dir, printedDir, stdout.GetHash())); err != nil {
		t.Fatal(err)
	}
	next, run := after(t, kept, dir)
	return next, run, stdout
}

// What a run names that the daemon after finds gone is written again by
// whoever prints it next, and is not taken for kept.
func TestWhatARunNamesThatIsGoneIsWrittenByWhoeverPrintsItNext(t *testing.T) {
	content := []byte("lost")
	next, _, _ := lost(t, content)
	again := begin(t, next, secondRun)
	says(t, again, printed(t, again, content), content)
}

// Runs that print the same at once each have it whole once they are
// told it is kept, and it is written once.
func TestWhatRunsPrintAtOnceIsKeptWholeForEach(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	content := bytes.Repeat([]byte("line\n"), 1<<14)
	records := []*Record{begin(t, kept, firstRun), begin(t, kept, secondRun)}
	type answer struct {
		record *Record
		digest *buildv1.Digest
		err    error
	}
	answers := make(chan answer, 16)
	for i := range 16 {
		record := records[i%2]
		go func() {
			digest, err := record.Print(content)
			answers <- answer{record, digest, err}
		}()
	}
	for range 16 {
		got := <-answers
		if got.err != nil {
			t.Errorf("a run that printed it at once with others: %v", got.err)
			continue
		}
		says(t, got.record, got.digest, content)
	}
	if found := holding(t, dir, content); len(found) != 1 {
		t.Errorf("what was printed at once is kept in %v; want one file", found)
	}
}

// What a run names that the daemon after finds gone, and another run
// prints again, is kept while the first run names it: dropping the one
// that wrote it again leaves it.
func TestWhatARunNamesThatIsGoneIsKeptForItOnceWrittenAgain(t *testing.T) {
	content := []byte("lost, then printed again")
	next, run, stdout := lost(t, content)
	again := begin(t, next, secondRun)
	printed(t, again, content)
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	if err := next.Drop(secondRun); err != nil {
		t.Fatal(err)
	}
	says(t, run.Record, stdout, content)
}

// A run whose record could not be removed still names what it printed,
// which is kept for it; once its record is removed, it is not.
func TestWhatARunWhoseRecordCouldNotBeRemovedPrintedIsKept(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	record := begin(t, kept, firstRun)
	content := []byte("printed by a run kept against its will")
	digest := printed(t, record, content)
	if err := record.Close(); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(dir, firstRun)
	if err := os.Chmod(run, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(run, 0o700) })

	if err := kept.Drop(firstRun); err == nil {
		t.Fatal("a run whose record could not be removed was dropped without an error")
	}
	says(t, record, digest, content)

	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := kept.Drop(firstRun); err != nil {
		t.Fatal(err)
	}
	if left := holding(t, dir, content); len(left) != 0 {
		t.Errorf("what a run dropped named is still kept, in %v", left)
	}
}

// What a record names of what was printed is checked before it names a
// file: a hash that is no digest is not counted, and nothing is deleted
// by it, though it names another run's record.
func TestARecordedHashThatIsNoDigestNamesNoFile(t *testing.T) {
	dir := t.TempDir()
	kept := opened(t, dir)
	other := begin(t, kept, secondRun)
	finished(t, other, &buildv1.ActionResult{Label: "//a:b"})
	crafted := begin(t, kept, firstRun)
	finished(t, crafted, &buildv1.ActionResult{Label: "//a:b", Stdout: &buildv1.Digest{Hash: filepath.Join("..", secondRun, recordFile), SizeBytes: 1}})
	kept.Release()

	next := opened(t, dir)
	runs, err := next.All()
	if err != nil || len(runs) != 2 {
		t.Fatalf("the daemon after reads %d runs, err %v; want both", len(runs), err)
	}
	for _, run := range runs {
		_ = run.Record.Close()
	}
	if err := next.Drop(firstRun); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, secondRun, recordFile)); err != nil {
		t.Errorf("the other run's record is gone once the run that named it was dropped: %v", err)
	}
}

// What a store writes and removes of what was printed is in its own
// directory, and never where a link leads: a store whose directory of
// prints is a link is refused, and one swapped for a link after it was
// opened leads nothing outside. A store whose directory is itself is
// opened, as their control.
func TestWhatWasPrintedIsWrittenAndRemovedOnlyInTheStoresOwnDirectory(t *testing.T) {
	outside := t.TempDir()
	someone := filepath.Join(outside, "someone's")
	if err := os.WriteFile(someone, []byte("someone else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	unharmed := func(t *testing.T) {
		t.Helper()
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
			t.Errorf("what a link leads to holds %d files, err %v; want its one, untouched", len(entries), err)
		}
	}

	linked := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(linked, printedDir)); err != nil {
		t.Fatal(err)
	}
	if kept, err := Open(linked); err == nil {
		kept.Release()
		t.Error("a store whose directory of prints is a link was opened")
	}
	unharmed(t)

	dir := t.TempDir()
	kept := opened(t, dir)
	at := filepath.Join(dir, printedDir)
	if err := os.Rename(at, at+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, at); err != nil {
		t.Fatal(err)
	}
	record := begin(t, kept, firstRun)
	printed(t, record, []byte("printed once the link was put in place"))
	if err := record.Close(); err != nil {
		t.Fatal(err)
	}
	unharmed(t)
	if err := kept.Drop(firstRun); err != nil {
		t.Fatal(err)
	}
	unharmed(t)
}
