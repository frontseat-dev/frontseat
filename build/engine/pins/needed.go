package pins

import (
	"fmt"
	"sort"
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
// Only a reading that cannot be reached without the tool is left out:
// one inside {% if tools['x'] %}, or {% if tools['x'] is defined %}, of
// that same tool, where mise renders nothing of it for an action that
// does not name it. Whatever else is read of the template, it is read
// carefully, and what is not read with certainty gives the tool: a tool
// named by what is no literal (tools[name]), an {% if %} or an {% elif %}
// that tests anything else, an {% else %}, a template that is not
// closed, or tags that do not balance, give every tool the reading could
// name, and every tool the repository pins where the name is unknown.
//
// mise reads its templates with Tera, which nothing Frontseat is written
// in reads as it does; so this reads only the forms above, and takes
// every other for one that needs the tool.
func Needed(config []byte, tools []string) ([]string, error) {
	read, err := Reads(config)
	if err != nil {
		return nil, err
	}
	given := of(tools)
	out := append([]string(nil), tools...)
	for _, tool := range read {
		if !given(tool) {
			out = append(out, tool)
		}
	}
	return out, nil
}

// Reads returns, by their own names and in their order, the tools the
// repository pins that a template of its environment reads where nothing
// guards the reading, or every tool it pins where a reading names one it
// does not say or cannot be read with certainty (Needed).
func Reads(config []byte) ([]string, error) {
	var whole map[string]any
	if err := toml.Unmarshal(config, &whole); err != nil {
		return nil, fmt.Errorf("mise.toml: %w", err)
	}
	pinned, _ := whole["tools"].(map[string]any)
	if len(pinned) == 0 {
		return nil, nil
	}
	needs := map[string]bool{}
	every := false
	read := func(value string) {
		names, all := readings(raw.ReplaceAllString(value, ""))
		every = every || all
		for _, name := range names {
			needs[name] = true
		}
	}
	for _, section := range []string{"env", "vars"} {
		walk(whole[section], read)
	}
	var out []string
	for written := range pinned {
		if every || needs[written] || needs[plain(written)] {
			out = append(out, plain(written))
		}
	}
	sort.Strings(out)
	return out, nil
}

// readings returns the tools a template reads where no {% if %} of the
// same tool guards the reading, by the names it reads them by, and
// whether it reads one by a name it does not say, or cannot be read with
// certainty, which needs every tool.
func readings(text string) (names []string, every bool) {
	// The tools each open {% if %} guards, one entry for each: "" where
	// it guards none.
	var guards []string
	guarded := func(name string) bool {
		for _, guard := range guards {
			if guard == name {
				return true
			}
		}
		return false
	}
	use := func(span string) {
		read, all := named(span)
		every = every || all
		for _, name := range read {
			if !guarded(name) {
				names = append(names, name)
			}
		}
	}
	rest := text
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
		case '#':
			closing = "#}"
		default:
			rest = rest[at+1:]
			continue
		}
		end := strings.Index(rest[at+2:], closing)
		if end < 0 {
			// Not closed: Tera refuses it, and this reads nothing of it
			// with certainty.
			return names, every || strings.Contains(rest[at:], "tools")
		}
		span := rest[at+2 : at+2+end]
		kind := rest[at+1]
		rest = rest[at+2+end+2:]
		if kind == '#' {
			continue
		}
		inner := strings.TrimSpace(strings.Trim(span, "-"))
		if kind == '{' {
			use(inner)
			continue
		}
		word, condition, _ := strings.Cut(inner, " ")
		condition = strings.TrimSpace(condition)
		switch word {
		case "if":
			guard := guardOf(condition)
			if guard == "" {
				use(condition)
			}
			guards = append(guards, guard)
		case "elif":
			if len(guards) == 0 {
				return names, every || strings.Contains(text, "tools")
			}
			guard := guardOf(condition)
			if guard == "" {
				use(condition)
			}
			guards[len(guards)-1] = guard
		case "else":
			if len(guards) == 0 {
				return names, every || strings.Contains(text, "tools")
			}
			guards[len(guards)-1] = ""
		case "endif":
			if len(guards) == 0 {
				return names, every || strings.Contains(text, "tools")
			}
			guards = guards[:len(guards)-1]
		default:
			use(inner)
		}
	}
	if len(guards) > 0 {
		// An {% if %} not ended guards nothing with certainty.
		read, all := named(text)
		return append(names, read...), every || all
	}
	return names, every
}

// guardOf returns the tool an {% if %}'s condition tests is there, where
// it is exactly tools['x'], tools["x"] or tools.x, or that and "is
// defined"; "" where it is anything else.
func guardOf(condition string) string {
	condition = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(condition), "is defined"))
	if !strings.HasPrefix(condition, "tools") {
		return ""
	}
	name, end, ok := reference(condition, len("tools"))
	if !ok || strings.TrimSpace(condition[end:]) != "" {
		return ""
	}
	return name
}

// named returns the tools a span of a template reads by a literal name,
// and whether it reads one otherwise: "tools" that is a word of its own
// and is followed by no literal name.
func named(span string) (names []string, every bool) {
	for i := 0; ; {
		at := strings.Index(span[i:], "tools")
		if at < 0 {
			return names, every
		}
		at += i
		i = at + len("tools")
		if at > 0 && word(span[at-1]) || i < len(span) && word(span[i]) && span[i] != '.' {
			continue
		}
		name, _, ok := reference(span, i)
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
		j := i + 1
		for j < len(text) && word(text[j]) && text[j] != '.' {
			j++
		}
		if j == i+1 {
			return "", 0, false
		}
		return text[i+1 : j], j, true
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
		if k >= len(text) || text[k] != ']' || name == "" || strings.ContainsAny(name, "\\") {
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

// word reports whether a byte is part of a name: a letter, a digit, an
// underscore or a dot.
func word(b byte) bool {
	return b == '_' || b == '.' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
