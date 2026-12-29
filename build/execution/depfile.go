package execution

import (
	"io/fs"
	"strings"
)

// DepfileLimit bounds the bytes of native reports read per action.
const DepfileLimit = 64 << 10

// DepfileInputs reads the literal, root-relative prerequisites of one
// output in GCC -MMD and rustc --emit=dep-info reports. Both tools emit
// Make rules, including other targets and empty rules for prerequisites.
// Never evaluate Make expressions or infer absence from omitted names.
func DepfileInputs(report []byte, output string) ([]string, bool) {
	if len(report) > DepfileLimit || !fs.ValidPath(output) || output == "." {
		return nil, false
	}
	text := string(report)
	if !strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\\\n") || strings.ContainsAny(text, "\x00\r") {
		return nil, false
	}
	text = strings.ReplaceAll(text, "\\\n", " ")
	var files []string
	for line := range strings.SplitSeq(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), output+":")
		if !ok {
			continue
		}
		if len(files) > 0 || strings.ContainsAny(rest, "#$:;|") {
			return nil, false
		}
		// Protect escaped spaces before splitting on ASCII whitespace.
		rest = strings.ReplaceAll(rest, "\\ ", "\x00")
		if strings.Contains(rest, "\\") {
			return nil, false
		}
		for _, raw := range strings.FieldsFunc(rest, func(c rune) bool { return c == ' ' || c == '\t' }) {
			name := strings.ReplaceAll(raw, "\x00", " ")
			if !fs.ValidPath(name) || name == "." {
				return nil, false
			}
			files = append(files, name)
		}
		if len(files) == 0 {
			return nil, false
		}
	}
	return files, len(files) > 0
}
