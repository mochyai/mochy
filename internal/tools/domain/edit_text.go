package domain

import (
	"path"
	"strings"
)

// desanitized maps tokens a model may write in place of the original text
// back to it.
var desanitized = []struct{ from, to string }{
	{"<fnr>", "<function_results>"},
	{"<n>", "<name>"}, {"</n>", "</name>"},
	{"<o>", "<output>"}, {"</o>", "</output>"},
	{"<e>", "<error>"}, {"</e>", "</error>"},
	{"<s>", "<system>"}, {"</s>", "</system>"},
	{"<r>", "<result>"}, {"</r>", "</result>"},
	{"< META_START >", "<META_START>"}, {"< META_END >", "<META_END>"},
	{"< EOT >", "<EOT>"}, {"< META >", "<META>"}, {"< SOS >", "<SOS>"},
	{"\n\nH:", "\n\nHuman:"}, {"\n\nA:", "\n\nAssistant:"},
}

// normalizeInput strips trailing whitespace from new outside markdown and,
// when old is not in content as given, tries old with sanitized tokens
// restored, restoring the same tokens in new.
func normalizeInput(p, content, old, new string) (string, string) {
	if ext := strings.ToLower(path.Ext(p)); ext != ".md" && ext != ".mdx" {
		new = stripTrailingSpace(new)
	}
	if strings.Contains(content, old) {
		return old, new
	}
	dOld, dNew, applied := old, new, false
	for _, d := range desanitized {
		if next := strings.ReplaceAll(dOld, d.from, d.to); next != dOld {
			dOld, dNew, applied = next, strings.ReplaceAll(dNew, d.from, d.to), true
		}
	}
	if applied && strings.Contains(content, dOld) {
		return dOld, dNew
	}
	return old, new
}

func stripTrailingSpace(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	return strings.Join(lines, "\n")
}

// replaceText replaces old in content, once or every match when all. Every match is located in the original text, so
// a deletion that also takes the following newline cannot hide the start
// of the next match.
func replaceText(content, old, new string, all bool) string {
	var b strings.Builder
	count, from, copied := 0, 0, 0
	for all || count == 0 {
		i := strings.Index(content[from:], old)
		if i < 0 {
			break
		}
		start := from + i
		if start > copied {
			b.WriteString(content[copied:start])
		}
		b.WriteString(new)
		from = start + len(old)
		copied = from
		if new == "" && !strings.HasPrefix(old, "\n") && !strings.HasSuffix(old, "\n") &&
			(start == 0 || content[start-1] == '\n') && strings.HasPrefix(content[copied:], "\n") {
			copied++
		}
		count++
	}
	b.WriteString(content[copied:])
	return b.String()
}

// WithLineEndings writes content with the line endings of original: CRLF
// when CRLF outnumbers bare LF in its first 4 KiB (5c7889d
// edit_util.go:878-891).
func WithLineEndings(original, content string) string {
	sample := original[:min(len(original), 4096)]
	crlf := strings.Count(sample, "\r\n")
	if crlf <= strings.Count(sample, "\n")-crlf {
		return content
	}
	return strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
}
