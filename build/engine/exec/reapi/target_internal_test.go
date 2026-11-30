package reapi

import "testing"

// A link's target is said as the worker records it: as bb-storage's
// path.Resolve into path.EmptyBuilder joined to path.VoidScopeWalker,
// then GetUNIXString, writes it. Each want is what that wrote, run
// 2026-11-30 at bb-storage v0.0.0-20260906092937-ae61334ea798, the
// version the stack's worker is built with.
func TestALinksTargetIsSaidAsTheWorkerRecordsIt(t *testing.T) {
	for raw, want := range map[string]string{
		"a": "a", "a/b": "a/b", "a//b": "a/b", "./a": "a", "a/./b": "a/b", "a/": "a/", "a/b/": "a/b/",
		"../a": "../a", "a/../b": "a/../b", "../../a": "../../a", "/a": "/a", "//a": "/a", "/a/../b": "/a/../b",
		"/": "/", ".": ".", "./": ".", "": ".", "..": "..", "a/..": "a/..", "../": "..", "/..": "/", "a//": "a/",
		".//a": "a", "a/b/..": "a/b/..", "../a/../b": "../a/../b", "./../a": "../a", "a/../": "a/..", "../a/": "../a/",
		"a/./": "a/", "a/.": "a/", "/a/": "/a/", "/./": "/", "/../a": "/a", "..//..": "../..", "a/b/./": "a/b/",
		"./.": ".", "../.": "..", "a/..//": "a/..", "/a/.": "/a/", "/a/..": "/a/..", "//": "/", "///a//b//": "/a/b/",
		"../..": "../..", "../../": "../..", "/../": "/", "a/../..": "a/../..", "x/./../": "x/..",
	} {
		if got := target(raw); got != want {
			t.Errorf("a link to %q is said as %q, and the worker records %q", raw, got, want)
		}
	}
}
