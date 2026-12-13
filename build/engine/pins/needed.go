package pins

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Needed returns the tools an action that names some tools runs with:
// those, and each tool a template of the repository's environment ([env],
// and the [vars] it is made of) reads, by its own name, as Named takes
// it. Where every tool is installed, as mise installs them in a checkout,
// a template that reads one finds it; an action is given its own tools
// alone (For), so one the environment reads is given it too, or mise
// could not say the environment there.
//
// mise reads its templates with Tera, which nothing Frontseat is written
// in reads as it does. So a tool is given wherever a value names it, in
// any form and anywhere in it, and is left out in one case alone, which
// is read with certainty: a value of nothing but text, {{ }} and {% if
// %} ... {% endif %} tags that balance, every reading of the tool inside
// an {% if tools['x'] %} (or tools["x"], tools.x, and "is defined" after
// any) of that same tool. Anything else in the value (a comment, raw
// text, an elif or an else, any other tag, a quote that holds a brace or
// a percent sign, a spread, a tag not closed) and the value guards
// nothing. A value that names a tool by what is no literal (tools[name]),
// or by a name the repository pins no tool by, gives every tool it pins.
func Needed(config []byte, tools []string) ([]string, error) {
	read, err := Reads(config)
	if err != nil {
		return nil, err
	}
	given := map[string]bool{}
	for _, tool := range tools {
		given[plain(tool)] = true
	}
	out := append([]string(nil), tools...)
	for _, tool := range read {
		if !given[tool] {
			out = append(out, tool)
		}
	}
	return out, nil
}

// Reads returns, by their own names and in their order, the tools the
// repository pins that a template of its environment reads where nothing
// certainly guards the reading, or every tool it pins where a reading
// names one it cannot tell (Needed).
func Reads(config []byte) ([]string, error) {
	var whole map[string]any
	if err := toml.Unmarshal(config, &whole); err != nil {
		return nil, fmt.Errorf("mise.toml: %w", err)
	}
	pinned, _ := whole["tools"].(map[string]any)
	if len(pinned) == 0 {
		return nil, nil
	}
	// What each alias is of: written as the tool's name, or as a table
	// that says its backend. An alias written otherwise is not known,
	// and every tool is given.
	aliases := map[string]any{}
	every := false
	for _, table := range []string{"tool_alias", "alias"} {
		each, _ := whole[table].(map[string]any)
		for alias, target := range each {
			switch target := target.(type) {
			case string:
				aliases[alias] = target
			case map[string]any:
				backend, ok := target["backend"].(string)
				if !ok {
					every = true
				}
				aliases[alias] = backend
			default:
				every = true
			}
		}
	}
	// The pinned tools a name read in a template may be of: the tool
	// pinned by it or by its own name, or pinned by an alias whose
	// target is it, or by a target an alias of that name has.
	of := func(name string) []string {
		var out []string
		for written := range pinned {
			match := written == name || plain(written) == name
			if to, _ := aliases[written].(string); to == name || plain(to) == name {
				match = true
			}
			if to, _ := aliases[name].(string); to == written || plain(to) == plain(written) {
				match = true
			}
			if match {
				out = append(out, plain(written))
			}
		}
		return out
	}
	needs := map[string]bool{}
	walkEnv := func(value string) {
		names, all := readings(value)
		every = every || all
		for _, name := range names {
			found := of(name)
			if len(found) == 0 {
				every = true
			}
			for _, tool := range found {
				needs[tool] = true
			}
		}
	}
	for _, section := range []string{"env", "vars"} {
		walk(whole[section], walkEnv)
	}
	var out []string
	for written := range pinned {
		if every || needs[plain(written)] {
			out = append(out, plain(written))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// readings returns the tools a value reads by a literal name where the
// reading is not certainly guarded (Needed), and whether it names one by
// what is no literal, which needs every tool.
func readings(value string) (names []string, every bool) {
	// Text that opens no tag is no template, and reads no tool.
	if !strings.Contains(value, "{{") && !strings.Contains(value, "{%") && !strings.Contains(value, "{#") {
		return nil, false
	}
	all, every := named(value)
	if len(all) == 0 || every {
		return all, every
	}
	guarded, ok := unguarded(value)
	if !ok {
		return all, false
	}
	return guarded, false
}

// unguarded reads a value of nothing but text, {{ }} and balanced {% if
// %} ... {% endif %} tags, and returns the tools it reads outside an {%
// if %} of the same tool; ok is false for a value of anything else.
func unguarded(value string) (names []string, ok bool) {
	if strings.Contains(value, "{#") || strings.Contains(value, "...") {
		return nil, false
	}
	var guards []string
	use := func(text string) {
		read, _ := named(text)
		for _, name := range read {
			if !slices.Contains(guards, name) {
				names = append(names, name)
			}
		}
	}
	rest := value
	for {
		at := strings.IndexByte(rest, '{')
		if at < 0 || at+1 >= len(rest) {
			break
		}
		var closing string
		switch rest[at+1] {
		case '{':
			closing = "}}"
		case '%':
			closing = "%}"
		default:
			rest = rest[at+1:]
			continue
		}
		end := strings.Index(rest[at+2:], closing)
		if end < 0 {
			return nil, false
		}
		span := rest[at+2 : at+2+end]
		block := rest[at+1] == '%'
		rest = rest[at+2+end+2:]
		// A quote that holds a brace or a percent sign may hold where the
		// span really ends: such a value is not read.
		if quotedDelimiter(span) {
			return nil, false
		}
		inner := strings.TrimSpace(strings.Trim(span, "-"))
		if !block {
			// Only an expression read with certainty: a name, what is
			// reached of it, and filters by their names alone.
			if !simple.MatchString(inner) {
				return nil, false
			}
			use(inner)
			continue
		}
		fields := strings.Fields(inner)
		if len(fields) == 0 {
			return nil, false
		}
		switch fields[0] {
		case "if":
			// Only a guard is a condition read with certainty.
			guard := guardOf(strings.TrimSpace(inner[len("if"):]))
			if guard == "" {
				return nil, false
			}
			guards = append(guards, guard)
		case "endif":
			if len(fields) != 1 || len(guards) == 0 {
				return nil, false
			}
			guards = guards[:len(guards)-1]
		default:
			return nil, false
		}
	}
	if len(guards) > 0 {
		return nil, false
	}
	return names, true
}

// simple is an expression read with certainty: a name, each attribute,
// index by a literal or number reached of it, and filters by their names
// alone.
var simple = regexp.MustCompile(`^[A-Za-z_]\w*(\s*(\.\s*\w+|\[\s*('[^'\\{}%]*'|"[^"\\{}%]*"|\d+)\s*\]))*(\s*\|\s*[A-Za-z_]\w*)*$`)

// quotedDelimiter reports whether a quoted string in a span holds a
// brace, a percent sign or a backslash, or a quote is not closed.
func quotedDelimiter(span string) bool {
	for i := 0; i < len(span); i++ {
		quote := span[i]
		if quote != '\'' && quote != '"' && quote != '`' {
			continue
		}
		end := strings.IndexByte(span[i+1:], quote)
		if end < 0 {
			return true
		}
		if strings.ContainsAny(span[i+1:i+1+end], "{}%\\") {
			return true
		}
		i += end + 1
	}
	return false
}

// guardOf returns the tool an {% if %}'s condition tests is there, where
// it is exactly tools['x'], tools["x"] or tools.x, or that and "is
// defined"; "" where it is anything else.
func guardOf(condition string) string {
	if fields := strings.Fields(condition); len(fields) >= 3 && fields[len(fields)-2] == "is" && fields[len(fields)-1] == "defined" {
		condition = strings.Join(fields[:len(fields)-2], " ")
	}
	condition = strings.TrimSpace(condition)
	if !strings.HasPrefix(condition, "tools") {
		return ""
	}
	name, end, ok := reference(condition, len("tools"))
	if !ok || strings.TrimSpace(condition[end:]) != "" {
		return ""
	}
	return name
}

// named returns the tools a text names by a literal name, anywhere in
// it, and whether it names one otherwise: "tools" that no letter, digit
// or underscore is beside and that no literal name follows.
func named(text string) (names []string, every bool) {
	for i := 0; ; {
		at := strings.Index(text[i:], "tools")
		if at < 0 {
			return names, every
		}
		at += i
		i = at + len("tools")
		if at > 0 && letter(text[at-1]) || i < len(text) && letter(text[i]) {
			continue
		}
		name, _, ok := reference(text, i)
		if !ok {
			every = true
			continue
		}
		names = append(names, name)
	}
}

// reference reads the literal name after "tools" at an index of a text:
// .x, ['x'] or ["x"], with white space where Tera allows it, and the
// index after it.
func reference(text string, at int) (name string, end int, ok bool) {
	i := skip(text, at)
	if i >= len(text) {
		return "", 0, false
	}
	switch text[i] {
	case '.':
		j := skip(text, i+1)
		k := j
		for k < len(text) && letter(text[k]) {
			k++
		}
		if k == j {
			return "", 0, false
		}
		return text[j:k], k, true
	case '[':
		j := skip(text, i+1)
		if j >= len(text) || (text[j] != '\'' && text[j] != '"') {
			return "", 0, false
		}
		quote := text[j]
		closing := strings.IndexByte(text[j+1:], quote)
		if closing < 0 {
			return "", 0, false
		}
		name = text[j+1 : j+1+closing]
		k := skip(text, j+1+closing+1)
		if k >= len(text) || text[k] != ']' || name == "" || strings.ContainsRune(name, '\\') {
			return "", 0, false
		}
		return name, k + 1, true
	}
	return "", 0, false
}

// skip returns the index of the first byte at or after an index that is
// no white space.
func skip(text string, at int) int {
	for at < len(text) && strings.IndexByte(" \t\r\n", text[at]) >= 0 {
		at++
	}
	return at
}

// letter reports whether a byte may be part of a name: a letter, a digit
// or an underscore.
func letter(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
