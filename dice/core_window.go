// Adapted from Buck2 903bfd7a61, dice_core/src/resolve.rs, section 4.5.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

func appendWindow(out []coreWindow, w coreWindow) []coreWindow {
	if w.until != 0 && w.from >= w.until {
		return out
	}
	if n := len(out); n > 0 && out[n-1].until == w.from {
		out[n-1].until = w.until
		return out
	}
	return append(out, w)
}

// Histories are sparse. Resolve the inherited prefix, then each matching
// revision, without visiting any of the versions between changes.
func historyWindows(first uint64, entries []coreEntry, inherited, want uint64) []coreWindow {
	var out []coreWindow
	for _, e := range entries {
		if inherited == want {
			out = appendWindow(out, coreWindow{first, e.seq})
		}
		first, inherited = e.seq, e.revision
	}
	if inherited == want {
		out = appendWindow(out, coreWindow{from: first})
	}
	return out
}

func intersectWindows(a, b []coreWindow) []coreWindow {
	var out []coreWindow
	for len(a) > 0 && len(b) > 0 {
		x, y := a[0], b[0]
		w := coreWindow{from: max(x.from, y.from)}
		if y.until == 0 || x.until != 0 && x.until <= y.until {
			w.until = x.until
			a = a[1:]
		} else {
			w.until = y.until
			b = b[1:]
		}
		out = appendWindow(out, w)
	}
	return out
}

func (s *coreState[K]) premiseWindows(b int, d corePremise[K]) []coreWindow {
	br := s.branches[b]
	if s.asserted[d.key] {
		return historyWindows(br.first, br.assertions[d.key], s.validAt(d.key, br.parent), d.revision)
	}
	c, _ := s.resolveClaim(d.key, s.head(b))
	if c == nil || c.cert == nil || c.cert.revision != d.revision {
		return nil
	}
	return appendWindow(nil, s.localWindow(d.key, b))
}

func (s *coreState[K]) cover(b int, c *coreCert[K]) []coreWindow {
	br := s.branches[b]
	out := historyWindows(br.first, br.dirties[c.key], s.epsilon(c.key, br.parent), c.epsilon)
	for _, d := range c.deps {
		if len(out) == 0 {
			break
		}
		out = intersectWindows(out, s.premiseWindows(b, d))
	}
	return out
}
