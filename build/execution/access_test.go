package execution

import (
	"strings"
	"testing"
)

func TestAccessProjectionTracksResolvedParentsAndAbsence(t *testing.T) {
	base := Cone{Files: map[string]Entry{"real/data": file("one"), "data": file("other"), "real/sub/child": file("child")}, Links: map[string]string{"step": "real/sub", "view": "step/../data"}}
	p, ok := ProjectAccesses(base.Staged(), map[string][]string{"opened": {"view"}, "missing": {"real/new"}})
	if !ok || !p.Holds(base) {
		t.Fatal("rejected original tree")
	}
	base.Files["data"] = file("changed")
	if !p.Holds(base) {
		t.Fatal("resolved .. before following the link")
	}
	base.Files["real/data"] = file("changed")
	if p.Holds(base) {
		t.Fatal("missed a changed target")
	}
	base.Files["real/data"] = file("one")
	base.Files["real/new"] = file("new")
	if p.Holds(base) {
		t.Fatal("missed a new input")
	}
	delete(base.Files, "real/new")
	base.Links["step"] = "real"
	if p.Holds(base) {
		t.Fatal("missed an intermediate link")
	}
}

func TestAccessProjectionCoalescesSharedParents(t *testing.T) {
	base := Cone{Files: map[string]Entry{"dir/a": file("a"), "dir/b": file("b")}}
	o, ok := ProjectAccesses(base.Staged(), map[string][]string{"opened": {"dir/b", "dir/a"}, "missing": {"new/a", "new/b"}})
	if !ok || len(o.Directories) != 1 || o.Directories[0] != "dir" || len(o.Absent) != 1 || o.Absent[0] != "new" {
		t.Fatalf("got %+v", o)
	}
}

func TestAccessProjectionRequiresValidEvidence(t *testing.T) {
	base := Cone{Files: map[string]Entry{"ok": file("one")}, Links: map[string]string{"loop": "loop", "out": "../other"}}
	for _, paths := range []map[string][]string{nil, {"unknown": {"ok"}}, {"opened": {"loop"}}, {"opened": {"out"}}, {"opened": {"../bad"}}, {"opened": {"bad\x00name"}}, {"listed": {"ok"}}, {"renamed": {"unpaired"}}} {
		if _, ok := ProjectAccesses(base.Staged(), paths); ok {
			t.Errorf("accepted %v", paths)
		}
	}
	if _, ok := ProjectAccesses(base.Staged(), map[string][]string{"opened": {"ok"}}); !ok {
		t.Fatal("rejected valid report")
	}
}

func TestFilesystemPredictionBoundsRenameExpansion(t *testing.T) {
	// The recorded names fit the report, but expanding each name through
	// a long source prefix would amplify the report beyond its limit.
	paths := map[string][]string{"renamed": {strings.Repeat("s", 200), "dst"}}
	for i := range 400 {
		paths["opened"] = append(paths["opened"], "dst/"+string(rune(0x400+i)))
	}
	if _, _, ok := expandAccessPaths(paths); ok {
		t.Fatal("accepted oversized expansion")
	}
	paths["opened"] = paths["opened"][:1]
	if _, _, ok := expandAccessPaths(paths); !ok {
		t.Fatal("refused one child")
	}
}

func TestCompilerInputsAugmentAccesses(t *testing.T) {
	base := Cone{Files: map[string]Entry{"lib.rs": file("src"), "shared/a b": file("asset"), "unrelated": file("other")}, Links: map[string]string{"view": "shared"}}
	paths := map[string][]string{"opened": {"lib.rs"}, "missing": {"optional"}, "toolInputs": {"view/a b"}}
	o, ok := ProjectAccesses(base.Staged(), paths)
	if !ok || !o.Holds(base) {
		t.Fatal("refused staged compiler input")
	}
	base.Files["unrelated"] = file("changed")
	if !o.Holds(base) {
		t.Fatal("retained unread file")
	}
	for _, name := range []string{"lib.rs", "shared/a b", "optional"} {
		before, exists := base.Files[name]
		base.Files[name] = file("changed")
		if o.Holds(base) {
			t.Fatalf("ignored %s", name)
		}
		if exists {
			base.Files[name] = before
		} else {
			delete(base.Files, name)
		}
	}
	for _, name := range []string{"absent", "shared", ".", "../outside", "lib.rs/unknown"} {
		paths["toolInputs"] = []string{name}
		if _, ok := ProjectAccesses(base.Staged(), paths); ok {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestDepfileInputsSelectOnlyTheRequestedProduct(t *testing.T) {
	for _, report := range []string{"other: unrelated\ntmp/out: main.cc \\\n header\\ file\nmain.cc:\nheader\\ file:\n", "tmp/out: main.cc header\\ file\n"} {
		got, ok := DepfileInputs([]byte(report), "tmp/out")
		if !ok || len(got) != 2 || got[0] != "main.cc" || got[1] != "header file" {
			t.Fatalf("%q: %v", report, got)
		}
	}
	for _, report := range []string{"", "tmp/out: a", "tmp/out:\n", "other: data\n", "tmp/out: ../data\n", "tmp/out: /data\n", "tmp/out: data\\x\n", "tmp/out: data$(var)\n", "tmp/out: a\ntmp/out: b\n", "tmp/out: a\n tmp/out: b\n", "tmp/out: a\x00b\n", "tmp/out: a\\\n"} {
		if _, ok := DepfileInputs([]byte(report), "tmp/out"); ok {
			t.Errorf("accepted %q", report)
		}
	}
}

func TestLookupBlockedByFileRequiresEvidence(t *testing.T) {
	base := Cone{Files: map[string]Entry{"config": file("x"), "actual/value": file("v")}, Links: map[string]string{"alias": "config"}}
	for _, name := range []string{"config", "config/value", "alias/value"} {
		o, ok := ProjectAccesses(base.Staged(), map[string][]string{"notDirectory": {name}})
		if !ok || !o.Holds(base) {
			t.Fatalf("lost obstruction %q", name)
		}
		if o.Holds(Cone{Files: map[string]Entry{"config/value": file("v")}, Links: base.Links}) {
			t.Fatalf("no longer blocked %s", name)
		}
	}
	for _, paths := range []map[string][]string{
		{"notDirectory": {"absent"}}, {"notDirectory": {"actual"}}, {"opened": {"config/value"}}, {"uncertainLookup": {"config"}},
	} {
		if _, ok := ProjectAccesses(base.Staged(), paths); ok {
			t.Errorf("accepted %v", paths)
		}
	}
}

func TestRootedLookup(t *testing.T) {
	base := Cone{Files: map[string]Entry{"sub/data": file("data")}}
	paths := map[string][]string{"rootedLookup": {"sub/config"}, "missing": {"sub/config"}}
	o, ok := ProjectAccesses(base.Staged(), paths)
	if !ok || !o.Holds(base) {
		t.Fatal("missing rooted name was not retained")
	}
	base.Files["other/config"] = file("other")
	if !o.Holds(base) {
		t.Fatal("unrelated file invalidated rooted lookup")
	}
	base.Files["sub/config"] = file("new")
	if o.Holds(base) {
		t.Fatal("missed new rooted file")
	}
	delete(base.Files, "sub/config")
	base.Links = map[string]string{"sub/config": "../other/config"}
	if _, ok := ProjectAccesses(base.Staged(), paths); ok {
		t.Fatal("link can resolve differently under a confined root")
	}
}

func TestRootedLookupAfterMutation(t *testing.T) {
	base := Cone{Files: map[string]Entry{"sub/data": file("data")}, Links: map[string]string{"links/v": "../sub"}}
	// An action-created alias can redirect a missing lookup to /config
	// inside sub. That link cannot be recovered from the pre-action tree.
	for _, name := range []string{"sub/alias/config", "sub/alias", "sub", "links/v/alias", "sub/alias2"} {
		paths := map[string][]string{"rootedLookup": {"sub/alias/config"}, "missing": {"sub/alias/config"}, "attemptedMutation": {name}}
		_, ok := ProjectAccesses(base.Staged(), paths)
		if ok != (name == "sub/alias2") {
			t.Errorf("mutation %q: known=%t", name, ok)
		}
	}
}

func TestLinkOriginsRequireEvidence(t *testing.T) {
	base := Cone{Files: map[string]Entry{"data": file("value")}}
	for _, paths := range []map[string][]string{
		{"linked": {"target", "alias"}, "renamed": {"alias", "other"}},
		{"linked": {"target"}},
		{"linked": {"a", "b", "b", "a"}, "opened": {"b"}},
		{"linked": {"a", "b", "other", "b"}},
		{"linked": {"../outside", "alias"}},
	} {
		if _, ok := ProjectAccesses(base.Staged(), paths); ok {
			t.Errorf("accepted ambiguous links %v", paths)
		}
	}
	if _, ok := ProjectAccesses(base.Staged(), map[string][]string{"linked": {"data", "alias"}, "opened": {"alias"}}); !ok {
		t.Fatal("rejected simple alias")
	}
}
