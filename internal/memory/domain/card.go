package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Card origins and valid dimension kinds.
const (
	OriginBackground = "background"
	OriginExplicit   = "explicit"
)

var validCardKinds = map[string]bool{
	"user":       true,
	"preference": true,
	"feedback":   true,
	"project":    true,
	"reference":  true,
	"event":      true,
}

var (
	// ErrInvalidCard indicates malformed frontmatter, missing required fields,
	// forbidden URI schemes, or a card exceeding MaxCardBytes.
	ErrInvalidCard = errors.New("memory: invalid card")
)

// CardDimensions holds multi-dimensional topic card metadata.
type CardDimensions struct {
	Topic  []string
	Kind   string
	Period string
}

// CardSource records a structured physical provenance reference (zero pseudo-URIs).
type CardSource struct {
	TreeID    string
	BranchID  string
	FromSeq   int64
	ToSeq     int64
	At        string
	NodeID    string
	Idx       int
	HasAttach bool
}

// Card is one Markdown topic card under global/cards/ or sections/<name>/cards/.
type Card struct {
	ID              string
	Title           string
	Summary         string
	Dimensions      CardDimensions
	Sources         []CardSource
	Links           []string
	Supersedes      []string
	Origin          string
	Pinned          bool
	FrontpageHidden bool
	UpdatedAt       time.Time
	Body            string
}

// IsCardRelPath reports whether relPath is a Markdown card path under
// global/cards/*.md or sections/<section>/cards/*.md.
func IsCardRelPath(relPath string) bool {
	if err := ValidateRelPath(relPath); err != nil || !strings.HasSuffix(relPath, ".md") {
		return false
	}
	if strings.HasPrefix(relPath, GlobalCardsPrefix) {
		rest := strings.TrimPrefix(relPath, GlobalCardsPrefix)
		return rest != "" && !strings.Contains(rest, "/")
	}
	if rest, ok := strings.CutPrefix(relPath, SectionsPrefix); ok {
		parts := strings.Split(rest, "/")
		return len(parts) == 3 && SectionOfRelPath(relPath) != "" && parts[1] == CardsSubdir && parts[2] != ""
	}
	return false
}

// SectionOfRelPath returns GlobalSectionID for paths under global/,
// "<section>" for paths under sections/<section>/..., or "" for any other
// path, an invalid one included. It is the one definition of what is a
// section: a name with a leading underscore under sections/ is none, as
// memory keeps those names for its own, so sections/_global/ never stands
// for the global identity, and its cards and summary are no memory anywhere.
func SectionOfRelPath(relPath string) string {
	if ValidateRelPath(relPath) != nil {
		return ""
	}
	if strings.HasPrefix(relPath, GlobalDir+"/") {
		return GlobalSectionID
	}
	if rest, ok := strings.CutPrefix(relPath, SectionsPrefix); ok {
		sec, _, hasSlash := strings.Cut(rest, "/")
		if hasSlash && sec != "" && !strings.HasPrefix(sec, "_") {
			return sec
		}
	}
	return ""
}

// SummaryRelPathOfSection returns the summary.md relative path for section
// (GlobalSectionID or "" -> "global/summary.md", "<name>" -> "sections/<name>/summary.md").
func SummaryRelPathOfSection(section string) string {
	if section == "" || section == GlobalSectionID {
		return GlobalSummaryRelPath
	}
	return SectionsPrefix + section + "/" + V2SummaryFilename
}

// Slugify converts arbitrary text into a safe lowercase hyphenated filename stem.
func Slugify(s string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "note"
	}
	return out
}

// CardIDFromSeed deterministically derives a short stable card ID from seed.
func CardIDFromSeed(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "c-" + hex.EncodeToString(sum[:6])
}

// ParseCard parses and validates a Markdown topic card with YAML frontmatter.
// On read it remains lenient on non-numeric source sequence fields so legacy
// cards written by earlier versions continue to load.
func ParseCard(raw []byte) (Card, error) {
	if len(raw) > MaxCardBytes {
		return Card{}, fmt.Errorf("%w: size %d exceeds %d bytes", ErrInvalidCard, len(raw), MaxCardBytes)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return Card{}, fmt.Errorf("%w: missing YAML frontmatter", ErrInvalidCard)
	}
	rest := text[len("---\n"):]
	endIdx := strings.Index(rest, "\n---\n")
	endLen := len("\n---\n")
	if endIdx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			endIdx = len(rest) - len("\n---")
			endLen = len("\n---")
		} else {
			return Card{}, fmt.Errorf("%w: unterminated YAML frontmatter", ErrInvalidCard)
		}
	}
	fm := rest[:endIdx]
	body := strings.TrimLeft(rest[endIdx+endLen:], "\n")

	c, err := parseFrontmatter(fm)
	if err != nil {
		return Card{}, err
	}
	c.Body = body
	if err := ValidateCard(c, len(raw)); err != nil {
		return Card{}, err
	}
	return c, nil
}

func parseFrontmatter(fm string) (Card, error) {
	var c Card
	lines := strings.Split(fm, "\n")
	section := ""
	subSection := ""
	var curSrc *CardSource
	flushSrc := func() {
		if curSrc != nil {
			c.Sources = append(c.Sources, *curSrc)
			curSrc = nil
		}
	}
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(rawLine) - len(strings.TrimLeft(rawLine, " "))
		if indent == 0 {
			flushSrc()
			section, subSection = "", ""
			k, v, ok := splitKV(trimmed)
			if !ok {
				return Card{}, fmt.Errorf("%w: bad frontmatter line %q", ErrInvalidCard, trimmed)
			}
			switch k {
			case "id":
				c.ID = unquoteYAML(v)
			case "title":
				c.Title = unquoteYAML(v)
			case "summary":
				c.Summary = unquoteYAML(v)
			case "origin":
				c.Origin = unquoteYAML(v)
			case "pinned":
				c.Pinned = unquoteYAML(v) == "true"
			case "frontpage_hidden":
				c.FrontpageHidden = unquoteYAML(v) == "true"
			case "updated_at":
				if u := unquoteYAML(v); u != "" {
					t, err := time.Parse(time.RFC3339, u)
					if err != nil {
						return Card{}, fmt.Errorf("%w: invalid updated_at %q", ErrInvalidCard, u)
					}
					c.UpdatedAt = t
				}
			case "links":
				if v != "" {
					c.Links = parseInlineList(v)
				} else {
					section = "links"
				}
			case "supersedes":
				if v != "" {
					c.Supersedes = parseInlineList(v)
				} else {
					section = "supersedes"
				}
			case "dimensions":
				section = "dimensions"
			case "sources":
				switch {
				case v == "":
					section = "sources"
				case strings.HasPrefix(v, "["):
					c.Sources = append(c.Sources, flowSources(v)...)
				}
			}
			continue
		}
		switch section {
		case "links":
			if item, ok := strings.CutPrefix(trimmed, "- "); ok {
				c.Links = append(c.Links, unquoteYAML(item))
			}
		case "supersedes":
			if item, ok := strings.CutPrefix(trimmed, "- "); ok {
				c.Supersedes = append(c.Supersedes, unquoteYAML(item))
			}
		case "dimensions":
			if item, ok := strings.CutPrefix(trimmed, "- "); ok && subSection == "topic" {
				c.Dimensions.Topic = append(c.Dimensions.Topic, unquoteYAML(item))
				continue
			}
			k, v, ok := splitKV(trimmed)
			if !ok {
				continue
			}
			subSection = ""
			switch k {
			case "topic":
				if v != "" {
					c.Dimensions.Topic = parseInlineList(v)
				} else {
					subSection = "topic"
				}
			case "kind":
				c.Dimensions.Kind = unquoteYAML(v)
			case "period":
				c.Dimensions.Period = unquoteYAML(v)
			}
		case "sources":
			if item, ok := strings.CutPrefix(trimmed, "- "); ok {
				flushSrc()
				curSrc = &CardSource{}
				if strings.HasPrefix(item, "{") && strings.HasSuffix(item, "}") {
					parseInlineSource(curSrc, item[1:len(item)-1])
					flushSrc()
				} else if k, v, ok := splitKV(item); ok {
					applySourceKV(curSrc, k, v)
				}
			} else if curSrc != nil {
				if k, v, ok := splitKV(trimmed); ok {
					applySourceKV(curSrc, k, v)
				}
			}
		}
	}
	flushSrc()
	return c, nil
}

func splitKV(line string) (string, string, bool) {
	k, v, ok := strings.Cut(line, ":")
	if !ok {
		return "", "", false
	}
	return strings.TrimSpace(k), strings.TrimSpace(v), true
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func parseInlineList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "[]" || s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if v := unquoteYAML(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// flowSources reads a flow list of source maps, [{k: v, ...}, ...].
func flowSources(v string) []CardSource {
	var out []CardSource
	for rest := v; ; {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			return out
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			return out
		}
		var src CardSource
		parseInlineSource(&src, rest[open+1:open+end])
		out = append(out, src)
		rest = rest[open+end+1:]
	}
}

func parseInlineSource(dst *CardSource, inner string) {
	for part := range strings.SplitSeq(inner, ",") {
		if k, v, ok := splitKV(part); ok {
			applySourceKV(dst, k, v)
		}
	}
}

func applySourceKV(dst *CardSource, k, v string) {
	val := unquoteYAML(v)
	switch k {
	case "tree_id":
		dst.TreeID = val
	case "branch_id":
		dst.BranchID = val
	case "from_seq":
		if val != "" {
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return
			}
			dst.FromSeq = n
		}
	case "to_seq":
		if val != "" {
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return
			}
			dst.ToSeq = n
		}
	case "at":
		dst.At = val
	case "node_id":
		dst.NodeID = val
		dst.HasAttach = true
	case "idx":
		if val != "" {
			n, err := strconv.Atoi(val)
			if err != nil {
				return
			}
			dst.Idx = n
			dst.HasAttach = true
		}
	}
}

// ValidateCard checks card invariants: required fields, origin, dimensions,
// relative links (zero pseudo-URIs), source ranges, and the 16 KiB hard ceiling.
func ValidateCard(c Card, rawBytes int) error {
	if rawBytes > MaxCardBytes {
		return fmt.Errorf("%w: size %d exceeds %d bytes", ErrInvalidCard, rawBytes, MaxCardBytes)
	}
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Title) == "" || strings.TrimSpace(c.Summary) == "" {
		return fmt.Errorf("%w: id, title, and summary are required", ErrInvalidCard)
	}
	if c.Origin != "" && c.Origin != OriginBackground && c.Origin != OriginExplicit {
		return fmt.Errorf("%w: invalid origin %q", ErrInvalidCard, c.Origin)
	}
	if c.Dimensions.Kind != "" && !validCardKinds[c.Dimensions.Kind] {
		return fmt.Errorf("%w: invalid dimensions.kind %q", ErrInvalidCard, c.Dimensions.Kind)
	}
	for _, link := range c.Links {
		if err := ValidateRelPath(link); err != nil {
			return fmt.Errorf("%w: invalid link %q", ErrInvalidCard, link)
		}
	}
	for _, src := range c.Sources {
		if strings.Contains(src.TreeID, ":") || strings.Contains(src.BranchID, ":") {
			return fmt.Errorf("%w: source coordinates must not contain URI schemes", ErrInvalidCard)
		}
		if src.FromSeq < 0 || (src.ToSeq > 0 && src.ToSeq < src.FromSeq) {
			return fmt.Errorf("%w: invalid source seq range [%d, %d]", ErrInvalidCard, src.FromSeq, src.ToSeq)
		}
	}
	return nil
}

// FormatCard serializes c into canonical Markdown with YAML frontmatter and
// validates that it fits within MaxCardBytes.
func FormatCard(c Card) ([]byte, error) {
	if c.Origin == "" {
		c.Origin = OriginBackground
	}
	if err := ValidateCard(c, 0); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", yamlQuote(c.ID))
	fmt.Fprintf(&b, "title: %s\n", yamlQuote(c.Title))
	fmt.Fprintf(&b, "summary: %s\n", yamlQuote(c.Summary))
	if len(c.Dimensions.Topic) > 0 || c.Dimensions.Kind != "" || c.Dimensions.Period != "" {
		b.WriteString("dimensions:\n")
		if len(c.Dimensions.Topic) > 0 {
			b.WriteString("  topic: [")
			for i, t := range c.Dimensions.Topic {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(yamlQuote(t))
			}
			b.WriteString("]\n")
		}
		if c.Dimensions.Kind != "" {
			fmt.Fprintf(&b, "  kind: %s\n", yamlQuote(c.Dimensions.Kind))
		}
		if c.Dimensions.Period != "" {
			fmt.Fprintf(&b, "  period: %s\n", yamlQuote(c.Dimensions.Period))
		}
	}
	if len(c.Sources) > 0 {
		b.WriteString("sources:\n")
		for _, s := range c.Sources {
			fmt.Fprintf(&b, "  - tree_id: %s\n", yamlQuote(s.TreeID))
			fmt.Fprintf(&b, "    branch_id: %s\n", yamlQuote(s.BranchID))
			fmt.Fprintf(&b, "    from_seq: %d\n", s.FromSeq)
			fmt.Fprintf(&b, "    to_seq: %d\n", s.ToSeq)
			if s.At != "" {
				fmt.Fprintf(&b, "    at: %s\n", yamlQuote(s.At))
			}
			if s.HasAttach {
				fmt.Fprintf(&b, "    node_id: %s\n", yamlQuote(s.NodeID))
				fmt.Fprintf(&b, "    idx: %d\n", s.Idx)
			}
		}
	}
	if len(c.Links) > 0 {
		b.WriteString("links:\n")
		for _, l := range c.Links {
			fmt.Fprintf(&b, "  - %s\n", yamlQuote(l))
		}
	}
	if len(c.Supersedes) > 0 {
		b.WriteString("supersedes:\n")
		for _, sup := range c.Supersedes {
			fmt.Fprintf(&b, "  - %s\n", yamlQuote(sup))
		}
	}
	fmt.Fprintf(&b, "origin: %s\n", yamlQuote(c.Origin))
	if c.Pinned {
		b.WriteString("pinned: true\n")
	}
	if c.FrontpageHidden {
		b.WriteString("frontpage_hidden: true\n")
	}
	if !c.UpdatedAt.IsZero() {
		fmt.Fprintf(&b, "updated_at: %s\n", yamlQuote(c.UpdatedAt.UTC().Format(time.RFC3339)))
	}
	b.WriteString("---\n\n")
	body := strings.TrimSpace(c.Body)
	if body != "" {
		b.WriteString(body)
		b.WriteByte('\n')
	}
	out := b.Bytes()
	if err := ValidateCard(c, len(out)); err != nil {
		return nil, err
	}
	return out, nil
}

func yamlQuote(s string) string {
	return strconv.Quote(s)
}

// MovedGlobalPath returns p's path under GlobalDir when p is under LegacyGlobalPrefix.
func MovedGlobalPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, LegacyGlobalPrefix)
	if !ok {
		return "", false
	}
	return GlobalDir + "/" + rest, true
}

// RelinkCard points the links of a card's frontmatter from _global/ to global/,
// changing no other byte. Used during one-time upgrade seeding.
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

func relinkValues(line string, i int) string {
	var b strings.Builder
	b.WriteString(line[:i])
	atValue := true
	var quote byte
	for i < len(line) {
		if quote == 0 && line[i] == '#' {
			b.WriteString(line[i:])
			break
		}
		if atValue && strings.HasPrefix(line[i:], LegacyGlobalPrefix) {
			b.WriteString(GlobalDir + "/")
			i += len(LegacyGlobalPrefix)
			atValue = false
			continue
		}
		c := line[i]
		b.WriteByte(c)
		i++
		if quote != 0 {
			if c == '\\' && quote == '"' && i < len(line) {
				b.WriteByte(line[i])
				i++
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
		case '[', ',':
			atValue = true
		case ' ', '\t':
		default:
			atValue = false
		}
	}
	return b.String()
}
