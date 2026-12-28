package domain

import "strings"

// LegacyGlobalPrefix is the old global directory as a path prefix.
const LegacyGlobalPrefix = LegacyGlobalDir + "/"

// MovedGlobalPath is p's path under GlobalDir when p is under the old global
// directory.
func MovedGlobalPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, LegacyGlobalPrefix)
	if !ok {
		return "", false
	}
	return GlobalDir + "/" + rest, true
}

// RelinkSummary points a summary's Markdown links into the old global
// directory at GlobalDir. Applied alike to a summary and to its baseline, it
// leaves the owner's pending edits exactly as they were.
func RelinkSummary(text string) string {
	return strings.ReplaceAll(text, "]("+LegacyGlobalPrefix, "]("+GlobalDir+"/")
}

// RelinkCard points the links of a card's frontmatter into the old global
// directory at GlobalDir, changing no other byte. It reports false, with raw
// as it is, when there is nothing to change.
func RelinkCard(raw []byte) ([]byte, bool) {
	lines := strings.SplitAfter(string(raw), "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != "---" {
		return raw, false
	}
	changed, inLinks := false, false
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		bare := strings.TrimRight(line, "\r\n")
		if bare == "---" {
			break
		}
		if t := strings.TrimSpace(bare); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		start := -1
		if strings.TrimLeft(bare, " ") == bare {
			k, _, _ := strings.Cut(bare, ":")
			inLinks = strings.TrimSpace(k) == "links"
			if inLinks {
				start = strings.IndexByte(bare, ':') + 1
			}
		} else if item, ok := strings.CutPrefix(strings.TrimLeft(bare, " "), "- "); ok && inLinks {
			start = len(bare) - len(item)
		}
		if start < 0 {
			continue
		}
		if out := relinkValues(line, start); out != line {
			lines[i], changed = out, true
		}
	}
	if !changed {
		return raw, false
	}
	return []byte(strings.Join(lines, "")), true
}

// relinkValues rewrites the values of a links line from byte i on, one
// scalar or the items of a flow list, that start in the old global directory.
// It tracks single/double quotes and stops before unquoted YAML '#' comments.
func relinkValues(line string, i int) string {
	var b strings.Builder
	b.WriteString(line[:i])
	atValue := true
	var quote byte
	for i < len(line) {
		c := line[i]
		if quote == 0 && c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			b.WriteString(line[i:])
			break
		}
		if atValue && strings.HasPrefix(line[i:], LegacyGlobalPrefix) {
			b.WriteString(GlobalDir + "/")
			i += len(LegacyGlobalPrefix)
			atValue = false
			continue
		}
		b.WriteByte(c)
		i++
		if quote != 0 {
			if c == '\\' && quote == '"' && i < len(line) {
				b.WriteByte(line[i])
				i++
				atValue = false
				continue
			}
			if c == quote {
				quote = 0
			}
			atValue = false
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			atValue = true
		case '[', ',':
			atValue = true
		case ' ', '\t':
		default:
			atValue = false
		}
	}
	return b.String()
}

// MoveGlobalBaselines re-keys summary baselines from the old global
// directory to GlobalDir, a key already there keeping its value, and points
// every baseline summary's links at GlobalDir as RelinkSummary does to the
// files. It reports whether anything changed.
func MoveGlobalBaselines(tokens, summaries map[string]string) (map[string]string, map[string]string, bool) {
	tokOut, movedTok := moveGlobalKeys(tokens)
	sumOut, movedSum := moveGlobalKeys(summaries)
	relinked := false
	for k, v := range sumOut {
		if r := RelinkSummary(v); r != v {
			sumOut[k], relinked = r, true
		}
	}
	return tokOut, sumOut, movedTok || movedSum || relinked
}

func moveGlobalKeys(m map[string]string) (map[string]string, bool) {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if _, old := MovedGlobalPath(k); !old {
			out[k] = v
		}
	}
	moved := false
	for k, v := range m {
		to, old := MovedGlobalPath(k)
		if !old {
			continue
		}
		moved = true
		if _, taken := out[to]; !taken {
			out[to] = v
		}
	}
	return out, moved
}
