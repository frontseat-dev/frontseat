package release

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// value is what a version is: up to three numbers and, where it has one,
// a prerelease. How it is written is something else: two writings of one
// value, 1.12 and 1.12.0, 4.2.23 and 4.2.23.Final, 1.0.1 and 1.0.1+b1,
// are one version.
type value struct {
	numbers [3]uint64
	pre     string
}

func (v value) semver() *semver.Version {
	return semver.New(v.numbers[0], v.numbers[1], v.numbers[2], v.pre, "")
}

// compare orders values as semantic versions are ordered.
func (v value) compare(o value) int { return v.semver().Compare(o.semver()) }

// key names a value whatever writes it.
func (v value) key() string {
	if v.pre != "" {
		return v.three() + "-" + v.pre
	}
	return v.three()
}

// three is the value's numbers as three: what a strategy weighs by.
func (v value) three() string {
	return fmt.Sprintf("%d.%d.%d", v.numbers[0], v.numbers[1], v.numbers[2])
}

// writing is how a unit's releases are tagged: its tags spelled before
// the version and after it, and its scheme and marker.
type writing struct {
	before, after  string
	scheme, marker string
}

// writingsOf are a unit's writings: its own, then each of its history in
// order. An entry of history that is the unit's own writing, or another
// entry's, is said twice and refused.
func writingsOf(settings Settings, unit entity.Ref) ([]writing, error) {
	spelled := func(pattern string) (string, string) {
		before, after, _ := strings.Cut(strings.ReplaceAll(pattern, "{unit}", unit.Name), "{version}")
		return before, after
	}
	before, after := spelled(settings.Tag)
	out := []writing{{before: before, after: after, scheme: settings.Scheme, marker: settings.Marker}}
	for i, entry := range settings.History {
		tag, scheme := entry.Tag, entry.Scheme
		if tag == "" {
			tag = settings.Tag
		}
		if scheme == "" {
			scheme = settings.Scheme
		}
		before, after := spelled(tag)
		w := writing{before: before, after: after, scheme: scheme, marker: entry.Marker}
		for j, other := range out {
			if other == w {
				what := "its own writing"
				if j > 0 {
					what = fmt.Sprintf("entry %d", j)
				}
				return nil, mistaken("%s: spec.frontseat.release.history: entry %d is %s, said twice", unit.Name, i+1, what)
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// spells says whether a tag is spelled as the writing spells its tags,
// whatever stands for the version.
func (w writing) spells(tag string) (string, bool) {
	if len(tag) < len(w.before)+len(w.after) || !strings.HasPrefix(tag, w.before) || !strings.HasSuffix(tag, w.after) {
		return "", false
	}
	return tag[len(w.before) : len(tag)-len(w.after)], true
}

// read is the value a tag names, and the version as written, where the
// writing reads the tag whole: spelled as its tag, and what stands for
// the version numbers at a width its scheme writes and then its marker,
// for a release; those numbers, a dash and a prerelease, for a
// prerelease; either with build metadata after a plus, each part by
// semantic versioning's own rules.
func (w writing) read(tag string) (value, string, bool) {
	text, spelled := w.spells(tag)
	if !spelled {
		return value{}, "", false
	}
	v, ok := readVersion(text, w.scheme, w.marker)
	return v, text, ok
}

// readVersion reads a version as a scheme and a marker write it.
func readVersion(text, scheme, marker string) (value, bool) {
	written, metadata, hasMetadata := strings.Cut(text, "+")
	if hasMetadata {
		if parsed, err := semver.StrictNewVersion("0.0.0+" + metadata); err != nil || parsed.Metadata() != metadata {
			return value{}, false
		}
	}
	numbers, pre, isPre := strings.Cut(written, "-")
	if isPre {
		if parsed, err := semver.StrictNewVersion("0.0.0-" + pre); err != nil || parsed.Prerelease() != pre {
			return value{}, false
		}
	} else if marker != "" {
		var marked bool
		if numbers, marked = strings.CutSuffix(numbers, marker); !marked {
			return value{}, false
		}
	}
	if !config.Numbers(numbers, config.Widths(scheme)) {
		return value{}, false
	}
	var v value
	for i, part := range strings.Split(numbers, ".") {
		v.numbers[i], _ = strconv.ParseUint(part, 10, 64)
	}
	v.pre = pre
	return v, true
}

// write is how a scheme and a marker write a value: as many numbers as
// the scheme writes, a major-minor version three where it is of a
// maintenance line; then a prerelease after a dash, or the marker.
func write(v value, scheme, marker string) string {
	width := 3
	switch scheme {
	case config.SchemeNumber:
		width = 1
	case config.SchemeMajorMinor:
		if v.numbers[2] == 0 {
			width = 2
		}
	}
	parts := make([]string, width)
	for i := range parts {
		parts[i] = strconv.FormatUint(v.numbers[i], 10)
	}
	out := strings.Join(parts, ".")
	if v.pre != "" {
		return out + "-" + v.pre
	}
	return out + marker
}

// firstOf is the version a unit is first released at where its catalog
// says none and no line does: of its scheme, and under calendar of the
// year the commit planned at was made.
func firstOf(scheme string, committed int64) value {
	switch scheme {
	case config.SchemeCalendar:
		return value{numbers: [3]uint64{uint64(yearOf(committed))}}
	case config.SchemeMajorMinor:
		return value{numbers: [3]uint64{0, 1, 0}}
	case config.SchemeNumber:
		return value{numbers: [3]uint64{1}}
	}
	return value{numbers: [3]uint64{0, 1, 0}}
}

// yearOf is the year, in UTC, of a time in seconds since the epoch.
func yearOf(committed int64) int { return time.Unix(committed, 0).UTC().Year() }

// errUnfit is a version moved past what a number holds.
var errUnfit = fmt.Errorf("a number of it would not fit 64 bits")

// move is a release's value moved by a bump, as a scheme moves it, the
// last release's value cut to the scheme's width first, so that the
// result is always above it:
//
//   - semver: a patch, a minor and a major each move their own number;
//   - major-minor: a patch and a minor move the second number, a major
//     the first;
//   - number: every bump moves the one number;
//   - calendar: every bump is the next patch, but a release of a year
//     later than the last release's, by when the commit planned at was
//     made, is that year's .0.0.
func move(from value, by typev1.Bump, scheme string, committed int64) (value, error) {
	n := from.numbers
	next := func(i int) (value, error) {
		if n[i] == math.MaxUint64 {
			return value{}, errUnfit
		}
		out := value{}
		copy(out.numbers[:i], n[:i])
		out.numbers[i] = n[i] + 1
		return out, nil
	}
	switch scheme {
	case config.SchemeNumber:
		return next(0)
	case config.SchemeMajorMinor:
		if by == typev1.Bump_BUMP_MAJOR {
			return next(0)
		}
		return next(1)
	case config.SchemeCalendar:
		if year := yearOf(committed); year > 0 && uint64(year) > n[0] {
			return value{numbers: [3]uint64{uint64(year)}}, nil
		}
		return next(2)
	}
	switch by {
	case typev1.Bump_BUMP_MAJOR:
		return next(0)
	case typev1.Bump_BUMP_MINOR:
		return next(1)
	}
	return next(2)
}

// beyondItsLine is the least version after a release that is past the
// line that release is on, as a scheme writes a line: semver's and
// major-minor's next minor, number's next number, and under calendar the
// next train of the year (its second number), or the first of a later
// year the commit was made in.
func beyondItsLine(from value, scheme string, committed int64) (value, error) {
	if scheme == config.SchemeCalendar {
		if year := yearOf(committed); year > 0 && uint64(year) > from.numbers[0] {
			return value{numbers: [3]uint64{uint64(year)}}, nil
		}
		if from.numbers[1] == math.MaxUint64 {
			return value{}, errUnfit
		}
		return value{numbers: [3]uint64{from.numbers[0], from.numbers[1] + 1}}, nil
	}
	return move(from, typev1.Bump_BUMP_MINOR, scheme, committed)
}

// line is what every version a branch releases begins with: one number
// or two, as many as its unit's scheme takes.
type line struct {
	numbers []uint64
	scheme  string
}

// lineOf reads a line as a branching strategy answers one, by the unit's
// scheme: two numbers, "1.26", under semver and calendar; one or two
// under major-minor, "2" or "2.541"; one under number, "109". Empty is
// none.
func lineOf(written, scheme string) (*line, error) {
	if written == "" {
		return nil, nil
	}
	widths, shape := []int{2}, "a major and a minor version, as 1.26"
	switch scheme {
	case config.SchemeMajorMinor:
		widths, shape = []int{1, 2}, "one number or two, as 2 or 2.541"
	case config.SchemeNumber:
		widths, shape = []int{1}, "one number, as 109"
	}
	if !config.Numbers(written, widths) {
		return nil, fmt.Errorf("a line of the scheme %s is %s", scheme, shape)
	}
	out := &line{scheme: scheme}
	for _, part := range strings.Split(written, ".") {
		n, _ := strconv.ParseUint(part, 10, 64)
		out.numbers = append(out.numbers, n)
	}
	return out, nil
}

// first is the line's first version.
func (l *line) first() value {
	v := value{}
	copy(v.numbers[:], l.numbers)
	return v
}

// maintained says the line is one version and then its maintenance
// releases: a major-minor line of two numbers.
func (l *line) maintained() bool { return l.scheme == config.SchemeMajorMinor && len(l.numbers) == 2 }

func (l *line) holds(v value) bool {
	if v.pre != "" {
		return false
	}
	for i, n := range l.numbers {
		if v.numbers[i] != n {
			return false
		}
	}
	return true
}

// above says the line is above a version: the version is of an earlier
// line.
func (l *line) above(v value) bool { return l.first().compare(v) > 0 && !l.holds(v) }

// step is a release's value moved by a bump on a line: a major-minor
// line of one version and a calendar train take the next of their last
// number, whatever the bump; any other moves as its scheme does.
func (l *line) step(from value, by typev1.Bump, committed int64) (value, error) {
	if l.maintained() || l.scheme == config.SchemeCalendar {
		if from.numbers[2] == math.MaxUint64 {
			return value{}, errUnfit
		}
		from.numbers[2]++
		return from, nil
	}
	return move(from, by, l.scheme, committed)
}

// SchemeOf is a scheme as the contracts name it.
func SchemeOf(scheme string) typev1.VersionScheme {
	switch scheme {
	case config.SchemeMajorMinor:
		return typev1.VersionScheme_VERSION_SCHEME_MAJOR_MINOR
	case config.SchemeNumber:
		return typev1.VersionScheme_VERSION_SCHEME_NUMBER
	case config.SchemeCalendar:
		return typev1.VersionScheme_VERSION_SCHEME_CALENDAR
	}
	return typev1.VersionScheme_VERSION_SCHEME_SEMVER
}

// versionAtMost is how long a version the host tells an action may be.
const versionAtMost = 128

// toldable says whether a version is one the host tells an action: at
// most 128 bytes of digits, letters, dots and dashes, beginning with a
// digit.
func toldable(version string) bool {
	if version == "" || len(version) > versionAtMost || version[0] < '0' || version[0] > '9' {
		return false
	}
	return strings.Trim(version, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-") == ""
}
