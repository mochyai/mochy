package domain

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/tool"
)

// GrepTruncatedNote follows output cut at the search's size limit.
const GrepTruncatedNote = "\n\n(Search output was truncated at the size limit; results are incomplete. Use a more specific pattern, path or glob.)"

// GrepText renders a search's output for the model in the requested mode,
// paged by offset and head_limit (5c7889d grep.go:112-470). A "./" that a
// search of "." prints is dropped, and a grep count of 0 left out.
func GrepText(a GrepArgs, out string, cut bool) string {
	text, _ := GrepTextWithDisplay(a, out, cut, "")
	return text
}

// maxGrepDisplayMatches caps structured content lines in GrepDisplay before
// the 32 KiB serialized byte budget.
const maxGrepDisplayMatches = 200

// GrepTextWithDisplay renders Grep output identically to GrepText and returns
// structured GrepDisplay when lines are unambiguous. defaultFile is non-empty
// when the search targeted a single known file (so rg omits the filename
// prefix). Returns nil display when external content-mode output has ambiguous
// or unnumbered lines rather than guessing.
func GrepTextWithDisplay(a GrepArgs, out string, cut bool, defaultFile string) (string, *GrepDisplay) {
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
	var disp *GrepDisplay
	switch a.mode() {
	case GrepContent:
		b.WriteString(orText(strings.Join(rows, "\n"), "No matches found."))
		if info != "" {
			fmt.Fprintf(&b, "\n\n[Showing results with pagination = %s]", info)
		}
		disp = buildGrepContentDisplay(a, rows, cut, defaultFile)
	case GrepCount:
		total, files, items, ok := writeCountItems(&b, rows, info)
		if ok {
			d := capGrepCountDisplay(GrepDisplay{
				Mode:       GrepCount,
				Counts:     items,
				NumFiles:   files,
				NumMatches: total,
				Truncated:  cut,
				NoMatches:  len(rows) == 0 && !cut,
			})
			disp = &d
		}
	default:
		writeFiles(&b, rows, info)
		d := capGrepFilesDisplay(GrepDisplay{
			Mode:      GrepFiles,
			Filenames: rows,
			NumFiles:  len(rows),
			Truncated: cut,
			NoMatches: len(rows) == 0 && !cut,
		})
		disp = &d
	}
	if cut {
		b.WriteString(GrepTruncatedNote)
	}
	return b.String(), disp
}

func writeCountItems(b *strings.Builder, rows []string, info string) (int, int, []GrepCountItem, bool) {
	total, files := 0, 0
	items := make([]GrepCountItem, 0, len(rows))
	allParsed := true
	for _, r := range rows {
		i := strings.LastIndexByte(r, ':')
		if i < 0 {
			allParsed = false
			continue
		}
		v, err := strconv.Atoi(strings.TrimSpace(r[i+1:]))
		if err != nil {
			allParsed = false
			items = append(items, GrepCountItem{File: r[:i], Count: 0})
			files++
			continue
		}
		total += v
		items = append(items, GrepCountItem{File: r[:i], Count: v})
		files++
	}
	b.WriteString(orText(strings.Join(rows, "\n"), "No matches found."))
	fmt.Fprintf(b, "\n\nFound %d total %s across %d %s.", total, plural(total, "occurrence"), files, plural(files, "file"))
	if info != "" {
		fmt.Fprintf(b, " with pagination = %s", info)
	}
	return total, files, items, allParsed
}

func capGrepFilesDisplay(d GrepDisplay) GrepDisplay {
	if len(d.Filenames) == 0 {
		return d
	}
	all := d.Filenames
	kept := tool.FitDisplayPrefix(len(all), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Filenames = all[:n]
		cp.DisplayLimited = n < len(all)
		return cp
	})
	d.Filenames = all[:kept]
	d.DisplayLimited = kept < len(all)
	return d
}

func capGrepCountDisplay(d GrepDisplay) GrepDisplay {
	if len(d.Counts) == 0 {
		return d
	}
	all := d.Counts
	kept := tool.FitDisplayPrefix(len(all), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Counts = all[:n]
		cp.DisplayLimited = n < len(all)
		return cp
	})
	d.Counts = all[:kept]
	d.DisplayLimited = kept < len(all)
	return d
}

// buildGrepContentDisplay parses unambiguous content-mode rows into a bounded
// GrepDisplay. Returns nil when line numbers are disabled or any non-separator
// line cannot be unambiguously split into (file, line, isMatch, text).
func buildGrepContentDisplay(a GrepArgs, rows []string, cut bool, defaultFile string) *GrepDisplay {
	if len(rows) == 0 {
		return &GrepDisplay{
			Mode:      GrepContent,
			Truncated: cut,
			NoMatches: !cut,
		}
	}
	if a.LineNumbers != nil && !*a.LineNumbers {
		return nil
	}
	items := make([]GrepLineItem, 0, len(rows))
	for _, r := range rows {
		if strings.TrimSpace(r) == "--" {
			continue
		}
		var (
			item GrepLineItem
			ok   bool
		)
		if defaultFile != "" {
			item, ok = parseOneFileGrepLine(defaultFile, r)
		} else {
			item, ok = parseMultiFileGrepLine(r)
		}
		if !ok {
			return nil
		}
		items = append(items, item)
	}
	return buildGrepContentDisplayFromItems(items, cut)
}

func parseOneFileGrepLine(file, line string) (GrepLineItem, bool) {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(line) || (line[i] != ':' && line[i] != '-') {
		return GrepLineItem{}, false
	}
	n, err := strconv.Atoi(line[:i])
	if err != nil || n <= 0 {
		return GrepLineItem{}, false
	}
	return GrepLineItem{
		File:    file,
		Line:    n,
		Text:    line[i+1:],
		IsMatch: line[i] == ':',
	}, true
}

// parseMultiFileGrepLine accepts a line iff there is exactly one valid
// "<file><sep><digits><sep><text>" interpretation (sep in {':', '-'}).
// Ambiguous filenames containing ":<digits>:" or "-<digits>-" return false so
// callers omit structured matches rather than guessing.
func parseMultiFileGrepLine(line string) (GrepLineItem, bool) {
	var found GrepLineItem
	matches := 0
	for i := 1; i < len(line); i++ {
		sep := line[i]
		if sep != ':' && sep != '-' {
			continue
		}
		j := i + 1
		for j < len(line) && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j == i+1 || j >= len(line) || line[j] != sep {
			continue
		}
		n, err := strconv.Atoi(line[i+1 : j])
		if err != nil || n <= 0 {
			continue
		}
		matches++
		if matches > 1 {
			return GrepLineItem{}, false
		}
		found = GrepLineItem{
			File:    line[:i],
			Line:    n,
			Text:    line[j+1:],
			IsMatch: sep == ':',
		}
	}
	if matches != 1 {
		return GrepLineItem{}, false
	}
	return found, true
}

// buildGrepContentDisplayFromItems computes full NumFiles/NumMatches before
// applying the 200-line / 32 KiB display cap, prioritizing match lines over
// context lines and skipping individual oversized lines rather than stopping.
// Returns nil when NumMatches > 0 but zero match lines fit within the budget.
func buildGrepContentDisplayFromItems(items []GrepLineItem, cut bool) *GrepDisplay {
	files := map[string]struct{}{}
	numMatches := 0
	for _, it := range items {
		files[it.File] = struct{}{}
		if it.IsMatch {
			numMatches++
		}
	}
	return capGrepContentItems(len(files), numMatches, items, cut, false)
}

func capGrepContentItems(numFiles, numMatches int, items []GrepLineItem, cut, preLimited bool) *GrepDisplay {
	d := GrepDisplay{
		Mode:           GrepContent,
		NumFiles:       numFiles,
		NumMatches:     numMatches,
		Truncated:      cut,
		DisplayLimited: preLimited,
		NoMatches:      len(items) == 0 && numMatches == 0 && !cut,
	}
	if len(items) == 0 {
		if numMatches > 0 {
			return nil
		}
		return &d
	}
	if !preLimited && len(items) <= maxGrepDisplayMatches {
		d.Matches = items
		if n, ok := tool.EncodedLen(d); ok && n <= tool.MaxDisplayBytes {
			return &d
		}
	}
	// Fit individual lines within tool.MaxDisplayBytes, prioritizing match lines
	// over context lines and skipping oversized lines so one huge line never
	// blocks subsequent matches.
	chosen := make([]bool, len(items))
	keptCount := 0
	keptMatches := 0
	// Measure base JSON envelope overhead with DisplayLimited=true.
	base := d
	base.DisplayLimited = true
	base.Matches = nil
	baseLen, ok := tool.EncodedLen(base)
	if !ok {
		return nil
	}
	budget := tool.MaxDisplayBytes - baseLen - len(`,"matches":[]`)
	used := 0
	tryPick := func(i int) bool {
		if chosen[i] || keptCount >= maxGrepDisplayMatches {
			return false
		}
		itemLen, ok := tool.EncodedLen(items[i])
		if !ok {
			return false
		}
		itemBytes := itemLen + 1 // +1 for comma separator
		if used+itemBytes > budget {
			return false
		}
		chosen[i] = true
		used += itemBytes
		keptCount++
		if items[i].IsMatch {
			keptMatches++
		}
		return true
	}
	for i, it := range items {
		if it.IsMatch {
			tryPick(i)
		}
	}
	if numMatches > 0 && keptMatches == 0 {
		return nil
	}
	for i, it := range items {
		if !it.IsMatch {
			tryPick(i)
		}
	}
	selected := make([]GrepLineItem, 0, keptCount)
	for i, it := range items {
		if chosen[i] {
			selected = append(selected, it)
		}
	}
	d.DisplayLimited = preLimited || len(selected) < len(items)
	d.Matches = selected
	// Final exact serialized size verification (dropping trailing non-matches, then matches if needed).
	for len(d.Matches) > 0 {
		if n, ok := tool.EncodedLen(d); ok && n <= tool.MaxDisplayBytes {
			break
		}
		d.Matches = d.Matches[:len(d.Matches)-1]
		d.DisplayLimited = true
	}
	if numMatches > 0 {
		hasMatch := false
		for _, m := range d.Matches {
			if m.IsMatch {
				hasMatch = true
				break
			}
		}
		if !hasMatch {
			return nil
		}
	}
	if n, ok := tool.EncodedLen(d); !ok || n > tool.MaxDisplayBytes {
		return nil
	}
	return &d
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

// GrepAttachmentReaderWithDisplay runs a pure-Go regex search matching rg's
// flags and output modes against a single text attachment without starting any
// machine, capturing structured GrepDisplay directly during emission.
// Single-line searches stream line-by-line in O(context) memory up to 100 MiB;
// multiline searches buffer up to PersistLimit (16 MiB).
func GrepAttachmentReaderWithDisplay(a GrepArgs, display string, r io.Reader) (string, *GrepDisplay, error) {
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
		return "", nil, fmt.Errorf("search failed: %w", err)
	}
	if isSet(a.Multiline) {
		data, err := io.ReadAll(io.LimitReader(r, PersistLimit+1))
		if err != nil {
			return "", nil, fmt.Errorf("search failed: %w", err)
		}
		cut := len(data) > PersistLimit
		if cut {
			data = data[:PersistLimit]
		}
		text, disp := grepAttachmentMultiline(a, re, display, string(data), cut)
		return text, disp, nil
	}
	return grepAttachmentStream(a, re, display, r)
}

// attachmentDisplayCollector bounds structured GrepLineItem storage in O(1)
// memory during attachment streaming while preserving exact offset/head_limit
// paging parity with GrepText.
type attachmentDisplayCollector struct {
	showLineNum bool
	offset      int
	limit       int
	rowIdx      int
	numFiles    int
	numMatches  int
	overflowed  bool
	matches     []seqGrepItem
	contexts    []seqGrepItem
}

type seqGrepItem struct {
	seq  int
	item GrepLineItem
}

func newAttachmentDisplayCollector(a GrepArgs) *attachmentDisplayCollector {
	limit := grepHeadLimit
	if a.HeadLimit != nil {
		limit = *a.HeadLimit
	}
	return &attachmentDisplayCollector{
		showLineNum: a.LineNumbers == nil || *a.LineNumbers,
		offset:      max(intOf(a.Offset), 0),
		limit:       limit,
	}
}

func (c *attachmentDisplayCollector) addSep() {
	c.rowIdx++
}

func (c *attachmentDisplayCollector) addLine(file string, line int, text string, isMatch bool) {
	if !c.showLineNum && strings.TrimSpace(text) == "" {
		return
	}
	c.rowIdx++
	if c.rowIdx <= c.offset {
		return
	}
	if c.limit > 0 && c.rowIdx > c.offset+c.limit {
		return
	}
	c.numFiles = 1
	if isMatch {
		c.numMatches++
		if len(c.matches) < maxGrepDisplayMatches {
			c.matches = append(c.matches, seqGrepItem{seq: c.rowIdx, item: GrepLineItem{File: file, Line: line, Text: text, IsMatch: true}})
		} else {
			c.overflowed = true
		}
		return
	}
	if len(c.contexts) < maxGrepDisplayMatches {
		c.contexts = append(c.contexts, seqGrepItem{seq: c.rowIdx, item: GrepLineItem{File: file, Line: line, Text: text, IsMatch: false}})
	} else {
		c.overflowed = true
	}
}

func (c *attachmentDisplayCollector) finish(cut bool) *GrepDisplay {
	// Merge matches and contexts back in original line order.
	merged := make([]GrepLineItem, 0, len(c.matches)+len(c.contexts))
	mi, ci := 0, 0
	for mi < len(c.matches) && ci < len(c.contexts) {
		if c.matches[mi].seq < c.contexts[ci].seq {
			merged = append(merged, c.matches[mi].item)
			mi++
		} else {
			merged = append(merged, c.contexts[ci].item)
			ci++
		}
	}
	for ; mi < len(c.matches); mi++ {
		merged = append(merged, c.matches[mi].item)
	}
	for ; ci < len(c.contexts); ci++ {
		merged = append(merged, c.contexts[ci].item)
	}
	return capGrepContentItems(c.numFiles, c.numMatches, merged, cut, c.overflowed)
}

func grepAttachmentStream(a GrepArgs, re *regexp.Regexp, display string, r io.Reader) (string, *GrepDisplay, error) {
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
		collector   = newAttachmentDisplayCollector(a)
	)
	emitLine := func(num int, sep, text string) {
		if lastPrinted > 0 && num > lastPrinted+1 {
			contentBuf.WriteString("--\n")
			collector.addSep()
		}
		if showLineNum {
			fmt.Fprintf(&contentBuf, "%d%s%s\n", num, sep, text)
		} else {
			contentBuf.WriteString(text)
			contentBuf.WriteByte('\n')
		}
		collector.addLine(display, num, text, sep == ":")
		lastPrinted = num
	}

	for {
		rawLine, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", nil, fmt.Errorf("search failed: %w", err)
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
		text, disp := GrepTextWithDisplay(a, out, cut, display)
		return text, disp, nil
	case GrepCount:
		if matchCount > 0 {
			out = fmt.Sprintf("%s:%d", display, matchCount)
		}
		text, disp := GrepTextWithDisplay(a, out, cut, display)
		return text, disp, nil
	default:
		out = contentBuf.String()
		text := GrepText(a, out, cut)
		return text, collector.finish(cut), nil
	}
}

func grepAttachmentMultiline(a GrepArgs, re *regexp.Regexp, display, text string, cut bool) (string, *GrepDisplay) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	switch a.mode() {
	case GrepFiles:
		var out string
		if re.MatchString(norm) {
			out = display
		}
		return GrepTextWithDisplay(a, out, cut, display)
	case GrepCount:
		var out string
		if n := len(re.FindAllStringIndex(norm, -1)); n > 0 {
			out = fmt.Sprintf("%s:%d", display, n)
		}
		return GrepTextWithDisplay(a, out, cut, display)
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
	out, disp := formatGrepContent(a, display, lines, matched, cut)
	rendered := GrepText(a, out, cut)
	return rendered, disp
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

func formatGrepContent(a GrepArgs, display string, lines []string, matched []bool, cut bool) (string, *GrepDisplay) {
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
		return "", &GrepDisplay{Mode: GrepContent, Truncated: cut, NoMatches: !cut}
	}
	var b strings.Builder
	collector := newAttachmentDisplayCollector(a)
	prevIncluded := -2
	for i, inc := range included {
		if !inc {
			continue
		}
		if prevIncluded >= 0 && i > prevIncluded+1 {
			b.WriteString("--\n")
			collector.addSep()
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
		collector.addLine(display, i+1, lines[i], matched[i])
		prevIncluded = i
	}
	return b.String(), collector.finish(cut)
}
