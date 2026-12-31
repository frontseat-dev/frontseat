// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted under the MIT license in compare/LICENSE-MIT from Buck2
// 903bfd7a61, dice/dice_core/src/{fuzz,oracle,invariants}.rs.

package dice

import (
	"fmt"
	"slices"
	"testing"
)

// Use the upstream xorshift64* stream and default 40 cases of 60 operations.
type coreRNG uint64

func coreSeed(seed uint64) coreRNG { return coreRNG(seed*0x9e3779b97f4a7c15 | 1) }

func (r *coreRNG) below(n int) int {
	x := *r
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	*r = x
	return int(uint64(x) * 0x2545f4914f6cdd1d % uint64(n))
}

// arbitrary_certificates_are_never_unsoundly_valid
func TestBuck2CoreArbitraryCertificates(t *testing.T) {
	for i := range uint64(40) {
		runCoreOracle(t, 0x5eed+i, false)
	}
}

// an_honest_environment_gets_sound_and_complete_answers
func TestBuck2CoreHonestEnvironment(t *testing.T) {
	for i := range uint64(40) {
		runCoreOracle(t, 0x5eed+i, true)
	}
}

func FuzzCoreArbitraryCertificates(f *testing.F) {
	f.Add(uint64(0x5eed))
	f.Fuzz(func(t *testing.T, seed uint64) { runCoreOracle(t, seed, false) })
}

func FuzzCoreHonestEnvironment(f *testing.F) {
	f.Add(uint64(0x5eed))
	f.Fuzz(func(t *testing.T, seed uint64) { runCoreOracle(t, seed, true) })
}

// Each version gets a private copy of its inputs. Derive justified facts
// from all writes by least fixed point, independent of windows and edges.
const (
	oracleKeys   = 12
	oracleInputs = 4
)

type coreFacts struct {
	asserted, epsilon, content [oracleKeys]uint64
}

type coreOracle struct {
	t        *testing.T
	state    *coreState[int]
	versions map[coreVersion]coreFacts
	writes   []coreCert[int]
	tokens   [oracleKeys][]uint64
	deps     [oracleKeys][]int
	support  [oracleKeys]uint16
	honest   bool
	seed     uint64
	step     int
}

func (o *coreOracle) fail(format string, args ...any) {
	o.t.Fatalf("seed %#x step %d: %s", o.seed, o.step, fmt.Sprintf(format, args...))
}

func (o *coreOracle) write(c *coreCert[int]) {
	o.writes = append(o.writes, coreCert[int]{key: c.key, revision: c.revision, deps: slices.Clone(c.deps), epsilon: c.epsilon})
	o.state.write(c)
	o.invariants()
}

func (o *coreOracle) check(v coreVersion, first, end int) {
	f := o.versions[v]
	// Revisions in these domains are 1..4. Multiple revisions of the
	// same key can be justified at once for arbitrary certificates.
	var facts [oracleKeys]uint8
	for k, rev := range f.asserted {
		if rev != 0 {
			facts[k] = 1 << rev
		}
	}
	for more := true; more; {
		more = false
	next:
		for _, c := range o.writes {
			if f.epsilon[c.key] != c.epsilon || facts[c.key]&(1<<c.revision) != 0 {
				continue
			}
			for _, d := range c.deps {
				if facts[d.key]&(1<<d.revision) == 0 {
					continue next
				}
			}
			facts[c.key] |= 1 << c.revision
			more = true
		}
	}
	for k := first; k < end; k++ {
		if rev := o.state.validAt(k, v); rev != 0 && facts[k]&(1<<rev) == 0 {
			o.fail("unjustified key %d revision %d at %v", k, rev, v)
		}
		if got := o.state.epsilon(k, v); got != f.epsilon[k] {
			o.fail("key %d at %v epsilon %d, want %d", k, v, got, f.epsilon[k])
		}
	}
}

func (o *coreOracle) commit(b int, changes []coreChange[int], content [oracleKeys]uint64) {
	before := o.state.head(b)
	f := o.versions[before]
	var changed uint16
	var valid [oracleKeys]uint64
	for _, c := range changes {
		if c.revision == 0 || f.asserted[c.key] != c.revision {
			changed |= 1 << c.key
		}
		if c.revision != 0 {
			f.asserted[c.key] = c.revision
		}
	}
	if o.honest {
		for k := oracleInputs; k < oracleKeys; k++ {
			valid[k] = o.state.validAt(k, before)
		}
	}
	after := o.state.commit(b, changes...)
	if after == before {
		if changed != 0 {
			o.fail("commit dropped changes %v", changes)
		}
		return
	}
	for _, c := range changes {
		if c.revision != 0 {
			continue
		}
		k := c.key
		token := o.state.epsilon(k, after)
		if token == 0 || slices.Contains(o.tokens[k], token) {
			o.fail("repeated epsilon %d for %d", token, k)
		}
		o.tokens[k] = append(o.tokens[k], token)
		f.epsilon[k], f.content[k] = token, content[k]
	}
	o.versions[after] = f
	for k, rev := range valid {
		if rev != 0 && o.support[k]&changed == 0 && o.state.validAt(k, after) != rev {
			o.fail("unrelated changes %v invalidated key %d at %v", changes, k, after)
		}
	}
}

// The honest environment has a fixed DAG. A forward sweep computes the
// entire answer independently of the worker's recursive lookup and repair.
// Use value+1 as a bijective revision for computed keys (zero is unknown).
func (o *coreOracle) initDAG() {
	r := coreSeed(o.seed ^ 0xa5a5a5a5a5a5a5a5)
	var initial []coreChange[int]
	for k := range oracleKeys {
		o.support[k] = 1 << k
		if k < oracleInputs {
			initial = append(initial, coreChange[int]{k, 1})
			continue
		}
		for range 1 + r.below(3) {
			d := r.below(k)
			o.deps[k] = append(o.deps[k], d)
			o.support[k] |= o.support[d]
		}
		slices.Sort(o.deps[k])
		o.deps[k] = slices.Compact(o.deps[k])
	}
	o.commit(0, initial, [oracleKeys]uint64{})
	o.invariants()
}

func (o *coreOracle) query(k int, v coreVersion) {
	f := o.versions[v]
	values := f.asserted
	for i := oracleInputs; i <= k; i++ {
		total := f.content[i] + uint64(i)
		for _, d := range o.deps[i] {
			total += values[d]
		}
		values[i] = total % 4
	}
	o.ensure(k, v, &values)
}

func (o *coreOracle) ensure(k int, v coreVersion, values *[oracleKeys]uint64) uint64 {
	want := values[k]
	if k >= oracleInputs {
		want++
	}
	if rev := o.state.validAt(k, v); rev != 0 {
		if rev != want {
			o.fail("key %d at %v got %d, want %d", k, v, rev, want)
		}
		return rev
	}
	if k < oracleInputs {
		o.fail("missing injection %d at %v", k, v)
	}
	eps := o.state.epsilon(k, v)
	c := o.state.candidateAt(k, v)
	if c == nil || c.epsilon != eps || !o.holds(c, v, values) {
		c = &coreCert[int]{key: k, epsilon: eps}
		total := uint64(k) + o.versions[v].content[k]
		for _, d := range o.deps[k] {
			rev := o.ensure(d, v, values)
			c.deps = append(c.deps, corePremise[int]{d, rev})
			if d >= oracleInputs {
				rev--
			}
			total += rev
		}
		c.revision = 1 + total%4
	}
	if c.key != k || c.revision != want {
		o.fail("bad candidate %v at %v, want key %d revision %d", c, v, k, want)
	}
	o.write(c)
	if v == o.state.head(v.branch) && o.state.validAt(k, v) != want {
		o.fail("write failed to attach key %d at %v", k, v)
	}
	return want
}

func (o *coreOracle) holds(c *coreCert[int], v coreVersion, values *[oracleKeys]uint64) bool {
	for _, d := range c.deps {
		if o.ensure(d.key, v, values) != d.revision {
			return false
		}
	}
	return true
}

func (o *coreOracle) change(r *coreRNG) {
	b := r.below(4) % len(o.state.branches)
	var seen [oracleKeys]bool
	var changes []coreChange[int]
	var content [oracleKeys]uint64
	chance, limit := 60, oracleKeys
	if o.honest {
		chance, limit = 65, oracleKeys-oracleInputs
	}
	for range 1 + r.below(3) {
		var c coreChange[int]
		if r.below(100) < chance {
			c.key = r.below(oracleInputs)
			c.revision = uint64(1 + r.below(3))
		} else {
			c.key = oracleInputs + r.below(limit)%(oracleKeys-oracleInputs)
			if o.honest {
				n := r.below(3)
				if !seen[c.key] {
					content[c.key] = uint64(n)
				}
			}
		}
		if !seen[c.key] {
			changes = append(changes, c)
			seen[c.key] = true
		}
	}
	o.commit(b, changes, content)
}

func (o *coreOracle) arbitrary(r *coreRNG) {
	k := oracleInputs + r.below(oracleKeys)%(oracleKeys-oracleInputs)
	c := &coreCert[int]{key: k, revision: uint64(1 + r.below(3))}
	for range r.below(4) {
		c.deps = append(c.deps, corePremise[int]{r.below(oracleKeys), uint64(1 + r.below(3))})
	}
	if i := r.below(4); i != 0 && len(o.tokens[k]) > 0 {
		c.epsilon = o.tokens[k][i%len(o.tokens[k])]
	}
	o.write(c)
}

func (o *coreOracle) version(r *coreRNG) coreVersion {
	b := r.below(4) % len(o.state.branches)
	br := o.state.branches[b]
	return coreVersion{b, br.first + uint64(r.below(16))%(br.head-br.first+1)}
}

func (o *coreOracle) take() {
	prior := make([]coreFacts, len(o.state.branches))
	for b := range prior {
		prior[b] = o.versions[o.state.head(b)]
	}
	o.state.take()
	for b, f := range prior {
		o.versions[o.state.head(b)] = f
	}
}

// Alongside the state checks, compare each head with the generated
// history. These inputs and tokens are independent of core resolution.
func (o *coreOracle) invariants() {
	if err := checkCore(o.state); err != nil {
		o.fail("%v", err)
	}
	for b := range o.state.branches {
		v := o.state.head(b)
		facts, ok := o.versions[v]
		if !ok {
			o.fail("unexpected head %v", v)
		}
		for k, token := range facts.epsilon {
			if o.state.epsilon(k, v) != token {
				o.fail("wrong token for %d at %v", k, v)
			}
			if k < oracleInputs && o.state.validAt(k, v) != facts.asserted[k] {
				o.fail("wrong assertion for %d at %v", k, v)
			}
		}
	}
}

func runCoreOracle(t *testing.T, seed uint64, honest bool) {
	root := coreVersion{0, 1}
	o := coreOracle{t: t, seed: seed, honest: honest, state: newCoreState[int](), versions: map[coreVersion]coreFacts{root: {}}}
	commit, fork, write := 25, 32, 72
	if honest {
		commit, fork, write = 30, 38, 38
		o.initDAG()
	}
	r := coreSeed(seed)
	for i := range 60 {
		o.step = i
		op := r.below(100)
		switch {
		case op < commit:
			o.change(&r)
		case op < fork:
			v := o.version(&r)
			if len(o.state.branches) < 4 && (!honest || v != root) {
				child := o.state.fork(v)
				o.versions[o.state.head(child)] = o.versions[v]
			}
		case op < write:
			o.arbitrary(&r)
		case op < 98:
			k := r.below(oracleKeys)
			v := o.version(&r)
			if !honest {
				o.check(v, k, k+1)
			} else if v != root {
				o.query(k, v)
			}
		default:
			o.take()
		}
		if op < fork || op >= 98 {
			o.invariants()
		}
		if i%8 == 7 || i == 59 {
			for v := range o.versions {
				o.check(v, 0, oracleKeys)
			}
		}
	}
}
