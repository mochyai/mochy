package domain

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// GrepTruncatedNote follows output cut at the search's size limit.
const GrepTruncatedNote = "\n\n(Search output was truncated at the size limit; results are incomplete. Use a more specific pattern, path or glob.)"

// GrepText renders a search's output for the model in the requested mode,
// paged by offset and head_limit (5c7889d grep.go:112-470). A "./" that a
// search of "." prints is dropped, and a grep count of 0 left out.
func GrepText(a GrepArgs, out string, cut bool) string {
	var rows []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimPrefix(strings.TrimRight(l, "\r"), "./")
		if strings.TrimSpace(l) == "" || a.mode() == GrepCount && strings.HasSuffix(l, ":0") {
			continue
		}
		rows = append(rows, l)
	}
	limit := grepHeadLimit
	if a.HeadLimit != nil {
		limit = *a.HeadLimit
	}
	offset := max(intOf(a.Offset), 0)
	rows, applied := headLimit(rows, limit, offset)
	info := pageInfo(applied, offset)
	var b strings.Builder
	switch a.mode() {
	case GrepContent:
		b.WriteString(orText(strings.Join(rows, "\n"), "No matches found."))
		if info != "" {
			fmt.Fprintf(&b, "\n\n[Showing results with pagination = %s]", info)
		}
	case GrepCount:
		writeCount(&b, rows, info)
	default:
		writeFiles(&b, rows, info)
	}
	if cut {
		b.WriteString(GrepTruncatedNote)
	}
	return b.String()
}

func writeCount(b *strings.Builder, rows []string, info string) {
	total, files := 0, 0
	for _, r := range rows {
		i := strings.LastIndexByte(r, ':')
		if i < 0 {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(r[i+1:])); err == nil {
			total += n
		}
		files++
	}
	b.WriteString(orText(strings.Join(rows, "\n"), "No matches found."))
	fmt.Fprintf(b, "\n\nFound %d total %s across %d %s.", total, plural(total, "occurrence"), files, plural(files, "file"))
	if info != "" {
		fmt.Fprintf(b, " with pagination = %s", info)
	}
}

func writeFiles(b *strings.Builder, rows []string, info string) {
	if len(rows) == 0 {
		b.WriteString("No files found")
		return
	}
	fmt.Fprintf(b, "Found %d %s", len(rows), plural(len(rows), "file"))
	if info != "" {
		b.WriteString(" " + info)
	}
	b.WriteString("\n" + strings.Join(rows, "\n"))
}

// headLimit skips offset rows and keeps limit of the rest, 0 for all;
// applied is the limit when it cut something.
func headLimit(rows []string, limit, offset int) (kept []string, applied int) {
	if offset >= len(rows) {
		return nil, 0
	}
	rows = rows[offset:]
	if limit > 0 && len(rows) > limit {
		return rows[:limit], limit
	}
	return rows, 0
}

func pageInfo(limit, offset int) string {
	var parts []string
	if limit != 0 {
		parts = append(parts, fmt.Sprintf("limit: %d", limit))
	}
	if offset != 0 {
		parts = append(parts, fmt.Sprintf("offset: %d", offset))
	}
	return strings.Join(parts, ", ")
}

func orText(s, empty string) string {
	if s == "" {
		return empty
	}
	return s
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// maxAttachmentGrepBytes bounds single-line streaming Grep over a text
// attachment, matching MaxSize(UseAttachment) (100 MiB).
// maxAttachmentOutputBytes bounds collected content output bytes, matching
// machine-side maxSearchOutput (2 MiB).
const (
	maxAttachmentGrepBytes   = 100 << 20
	maxAttachmentOutputBytes = 2 << 20
	maxGrepContext           = 1000
)

// GrepAttachmentReader runs a pure-Go regex search matching rg's flags and
// output modes against a single text attachment without starting any machine.
// Single-line searches stream line-by-line in O(context) memory up to 100 MiB;
// multiline searches buffer up to PersistLimit (16 MiB).
func GrepAttachmentReader(a GrepArgs, display string, r io.Reader) (string, error) {
	flags := "(?m"
	if isSet(a.CaseInsensitive) {
		flags += "i"
	}
	if isSet(a.Multiline) {
		flags += "s"
	}
	flags += ")"
	re, err := regexp.Compile(flags + a.Pattern)
	if err != nil {
		return "", fmt.Errorf("search failed: %w", err)
	}
	if isSet(a.Multiline) {
		data, err := io.ReadAll(io.LimitReader(r, PersistLimit+1))
		if err != nil {
			return "", fmt.Errorf("search failed: %w", err)
		}
		cut := len(data) > PersistLimit
		if cut {
			data = data[:PersistLimit]
		}
		return grepAttachmentMultiline(a, re, display, string(data), cut), nil
	}
	return grepAttachmentStream(a, re, display, r)
}

func grepAttachmentStream(a GrepArgs, re *regexp.Regexp, display string, r io.Reader) (string, error) {
	type numberedLine struct {
		num  int
		text string
	}
	mode := a.mode()
	before, after := grepContext(a)
	showLineNum := a.LineNumbers == nil || *a.LineNumbers
	var prev []numberedLine
	if mode == GrepContent && before > 0 {
		prev = make([]numberedLine, 0, min(before, 256))
	}

	br := bufio.NewReader(io.LimitReader(r, maxAttachmentGrepBytes+1))
	var (
		totalBytes  int64
		lineNo      int
		matchCount  int
		afterRem    int
		lastPrinted int
		cut         bool
		contentBuf  strings.Builder
	)
	emitLine := func(num int, sep, text string) {
		if lastPrinted > 0 && num > lastPrinted+1 {
			contentBuf.WriteString("--\n")
		}
		if showLineNum {
			fmt.Fprintf(&contentBuf, "%d%s%s\n", num, sep, text)
		} else {
			contentBuf.WriteString(text)
			contentBuf.WriteByte('\n')
		}
		lastPrinted = num
	}

	for {
		rawLine, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("search failed: %w", err)
		}
		if len(rawLine) == 0 && errors.Is(err, io.EOF) {
			break
		}
		totalBytes += int64(len(rawLine))
		if totalBytes > maxAttachmentGrepBytes {
			cut = true
			break
		}
		line := strings.TrimSuffix(rawLine, "\n")
		line = strings.TrimSuffix(line, "\r")
		lineNo++

		if re.MatchString(line) {
			matchCount++
			if mode == GrepFiles {
				break
			}
			if mode == GrepContent {
				for _, p := range prev {
					if p.num > lastPrinted {
						emitLine(p.num, "-", p.text)
					}
				}
				prev = prev[:0]
				emitLine(lineNo, ":", line)
				afterRem = after
				if contentBuf.Len() >= maxAttachmentOutputBytes {
					cut = true
					break
				}
			}
		} else if mode == GrepContent {
			if afterRem > 0 {
				emitLine(lineNo, "-", line)
				afterRem--
				if contentBuf.Len() >= maxAttachmentOutputBytes {
					cut = true
					break
				}
			} else if before > 0 {
				if len(prev) == before {
					copy(prev, prev[1:])
					prev[len(prev)-1] = numberedLine{num: lineNo, text: line}
				} else {
					prev = append(prev, numberedLine{num: lineNo, text: line})
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}

	var out string
	switch mode {
	case GrepFiles:
		if matchCount > 0 {
			out = display
		}
	case GrepCount:
		if matchCount > 0 {
			out = fmt.Sprintf("%s:%d", display, matchCount)
		}
	default:
		out = contentBuf.String()
	}
	return GrepText(a, out, cut), nil
}

func grepAttachmentMultiline(a GrepArgs, re *regexp.Regexp, display, text string, cut bool) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	switch a.mode() {
	case GrepFiles:
		var out string
		if re.MatchString(norm) {
			out = display
		}
		return GrepText(a, out, cut)
	case GrepCount:
		var out string
		if n := len(re.FindAllStringIndex(norm, -1)); n > 0 {
			out = fmt.Sprintf("%s:%d", display, n)
		}
		return GrepText(a, out, cut)
	}

	lines := strings.Split(norm, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	matched := make([]bool, len(lines))
	starts := make([]int, len(lines))
	off := 0
	for i, l := range lines {
		starts[i] = off
		off += len(l) + 1
	}
	lineIdx := 0
	for _, sp := range re.FindAllStringIndex(norm, -1) {
		s, e := sp[0], sp[1]
		if e > s {
			e--
		}
		for lineIdx < len(lines) && starts[lineIdx]+len(lines[lineIdx]) < s {
			lineIdx++
		}
		for j := lineIdx; j < len(lines) && starts[j] <= e; j++ {
			matched[j] = true
		}
	}
	return GrepText(a, formatGrepContent(a, lines, matched), cut)
}

func grepContext(a GrepArgs) (before, after int) {
	clamp := func(v int) int { return min(max(v, 0), maxGrepContext) }
	before, after = clamp(intOf(a.Before)), clamp(intOf(a.After))
	if c := intOf(a.Context); c > 0 {
		c = clamp(c)
		return c, c
	}
	if c := intOf(a.ContextC); c > 0 {
		c = clamp(c)
		return c, c
	}
	return before, after
}

func formatGrepContent(a GrepArgs, lines []string, matched []bool) string {
	before, after := grepContext(a)
	showLineNum := a.LineNumbers == nil || *a.LineNumbers

	included := make([]bool, len(lines))
	any := false
	for i, m := range matched {
		if !m {
			continue
		}
		any = true
		lo := max(i-before, 0)
		hi := min(i+after, len(lines)-1)
		for j := lo; j <= hi; j++ {
			included[j] = true
		}
	}
	if !any {
		return ""
	}
	var b strings.Builder
	prevIncluded := -2
	for i, inc := range included {
		if !inc {
			continue
		}
		if prevIncluded >= 0 && i > prevIncluded+1 {
			b.WriteString("--\n")
		}
		sep := "-"
		if matched[i] {
			sep = ":"
		}
		if showLineNum {
			fmt.Fprintf(&b, "%d%s%s\n", i+1, sep, lines[i])
		} else {
			b.WriteString(lines[i])
			b.WriteByte('\n')
		}
		prevIncluded = i
	}
	return b.String()
}
