package webtool

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// page is what WebFetch reads from an HTML document: its body as markdown,
// and the title and favicon its card shows.
type page struct {
	markdown, title, favicon string
}

// skipped hold no readable text; their content is dropped.
var skipped = map[atom.Atom]bool{atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true,
	atom.Svg: true, atom.Iframe: true, atom.Select: true}

var headings = map[atom.Atom]string{atom.H1: "# ", atom.H2: "## ", atom.H3: "### ", atom.H4: "#### ", atom.H5: "##### ", atom.H6: "###### "}

// blocks start and end on a line of their own; the rest are inline.
var blocks = map[atom.Atom]bool{atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Main: true,
	atom.Header: true, atom.Footer: true, atom.Nav: true, atom.Aside: true, atom.Blockquote: true, atom.Table: true,
	atom.Ul: true, atom.Ol: true, atom.Dl: true, atom.Dt: true, atom.Dd: true, atom.Figure: true,
	atom.Figcaption: true, atom.Form: true, atom.Address: true}

var blankLines = regexp.MustCompile(`\n{3,}`)

const (
	maxListIndent = 16
	maxListDepth  = 64
	maxLinkDepth  = 64
)

// mdWriter turns the tokens of one document into markdown. It is a
// streaming reader, not a renderer: enough structure (headings, lists,
// links, code, emphasis) for a model to read the page.
type mdWriter struct {
	out       bytes.Buffer
	base      *url.URL
	skip      int      // depth inside skipped elements
	pre       int      // depth inside <pre>
	lists     []bool   // open lists, true when ordered (bounded by maxListDepth)
	counts    []int    // items so far in each open list
	listExtra int      // open lists beyond maxListDepth
	links     []string // hrefs of the open <a>s, "" when not a link (bounded by maxLinkDepth)
	linkExtra int      // open links beyond maxLinkDepth
	space     bool     // a space is owed before the next word
	inTitle   bool     // inside a <title>, whose text never reaches the markdown
	titled    bool     // the document's title has been read
	p         page
}

// readHTML reads doc, fetched from base, into its markdown, title and
// favicon. Links and the favicon are made absolute against base.
func readHTML(doc, base string) page {
	w := &mdWriter{}
	if u, err := url.Parse(base); err == nil {
		w.base = u
	}
	z := html.NewTokenizer(strings.NewReader(doc))
	for {
		switch z.Next() {
		case html.ErrorToken:
			w.p.title = strings.Join(strings.Fields(w.p.title), " ")
			w.p.markdown = strings.TrimSpace(blankLines.ReplaceAllString(w.out.String(), "\n\n"))
			return w.p
		case html.TextToken:
			w.text(string(z.Text()))
		case html.StartTagToken, html.SelfClosingTagToken:
			w.start(z.Token())
		case html.EndTagToken:
			w.end(z.Token().DataAtom)
		}
	}
}

func (w *mdWriter) text(s string) {
	switch {
	case w.inTitle:
		if !w.titled {
			w.p.title += s
		}
	case w.skip > 0:
	case w.pre > 0:
		w.out.WriteString(s)
	case s == "":
	default:
		// Runs of white space are one space, owed until the next word.
		words := strings.Fields(s)
		w.space = w.space || len(words) == 0 || isSpace(s[0])
		for _, word := range words {
			w.writeSpaceIfOwed()
			w.out.WriteString(word)
			w.space = true
		}
		w.space = len(s) > 0 && isSpace(s[len(s)-1]) || len(words) == 0 && w.space
	}
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// writeSpace separates two words unless a line or an opening bracket
// already does.
func (w *mdWriter) writeSpace() {
	b := w.out.Bytes()
	if len(b) > 0 && !strings.ContainsRune(" \n[(", rune(b[len(b)-1])) {
		w.out.WriteByte(' ')
	}
}

// lines ends the current line and leaves n-1 blank lines before what
// follows; nothing is added at the start of the document.
func (w *mdWriter) lines(n int) {
	w.space = false
	b := bytes.TrimRight(w.out.Bytes(), " \t")
	w.out.Truncate(len(b))
	if len(b) == 0 {
		return
	}
	have := len(b) - len(bytes.TrimRight(b, "\n"))
	for ; have < n; have++ {
		w.out.WriteByte('\n')
	}
}

func (w *mdWriter) start(t html.Token) {
	a := t.DataAtom
	switch {
	case skipped[a]:
		if t.Type == html.StartTagToken {
			w.skip++
		}
		return
	case w.skip > 0:
		return
	case a == atom.Title:
		// The document's own title is the first one outside an <svg>.
		w.inTitle = true
		return
	case a == atom.Link:
		w.favicon(t)
		return
	}
	if h, ok := headings[a]; ok {
		w.lines(2)
		w.out.WriteString(h)
		return
	}
	switch a {
	case atom.Br, atom.Tr:
		w.lines(1)
	case atom.Hr:
		w.lines(2)
		w.out.WriteString("---")
		w.lines(2)
	case atom.Ul, atom.Ol:
		w.listLines()
		if len(w.lists) < maxListDepth {
			w.lists, w.counts = append(w.lists, a == atom.Ol), append(w.counts, 0)
		} else {
			w.listExtra++
		}
	case atom.Li:
		w.item()
	case atom.Pre:
		w.lines(2)
		w.out.WriteString("```\n")
		w.pre++
	case atom.Code, atom.Kbd, atom.Samp:
		if w.pre == 0 {
			w.writeSpaceIfOwed()
			w.out.WriteByte('`')
		}
	case atom.Strong, atom.B:
		w.writeSpaceIfOwed()
		w.out.WriteString("**")
	case atom.Em, atom.I:
		w.writeSpaceIfOwed()
		w.out.WriteString("*")
	case atom.A:
		if len(w.links) < maxLinkDepth {
			href := w.href(attr(t, "href"))
			if href != "" {
				w.writeSpaceIfOwed()
				w.out.WriteByte('[')
			}
			w.links = append(w.links, href)
		} else {
			w.linkExtra++
		}
	case atom.Img:
		if src, alt := w.href(attr(t, "src")), attr(t, "alt"); src != "" {
			w.writeSpaceIfOwed()
			w.out.WriteString("![" + strings.Join(strings.Fields(alt), " ") + "](" + src + ")")
		}
	case atom.Td, atom.Th:
		b := w.out.Bytes()
		if len(b) > 0 && b[len(b)-1] != '\n' {
			w.out.WriteString(" | ")
		}
		w.space = false
	default:
		if blocks[a] {
			w.lines(2)
		}
	}
}

func (w *mdWriter) writeSpaceIfOwed() {
	if w.space {
		w.writeSpace()
		w.space = false
	}
}

// item starts a list item at its list's depth (indentation capped at maxListIndent).
func (w *mdWriter) item() {
	w.lines(1)
	if len(w.lists) == 0 {
		w.out.WriteString("- ")
		return
	}
	d := len(w.lists) - 1
	w.out.WriteString(strings.Repeat("  ", min(d, maxListIndent)))
	if w.lists[d] {
		w.counts[d]++
		w.out.WriteString(strconv.Itoa(w.counts[d]) + ". ")
		return
	}
	w.out.WriteString("- ")
}

// listLines separates a top-level list by a blank line, a nested one by a
// line.
func (w *mdWriter) listLines() {
	if len(w.lists) == 0 {
		w.lines(2)
		return
	}
	w.lines(1)
}

func (w *mdWriter) end(a atom.Atom) {
	switch {
	case skipped[a]:
		w.skip = max(w.skip-1, 0)
		return
	case w.skip > 0:
		return
	case a == atom.Title:
		w.inTitle, w.titled = false, w.titled || strings.TrimSpace(w.p.title) != ""
		return
	}
	if _, ok := headings[a]; ok {
		w.lines(2)
		return
	}
	switch a {
	case atom.Ul, atom.Ol:
		if w.listExtra > 0 {
			w.listExtra--
		} else if n := len(w.lists); n > 0 {
			w.lists, w.counts = w.lists[:n-1], w.counts[:n-1]
		}
		w.listLines()
	case atom.Pre:
		w.pre = max(w.pre-1, 0)
		w.lines(1)
		w.out.WriteString("```")
		w.lines(2)
	case atom.Code, atom.Kbd, atom.Samp:
		if w.pre == 0 {
			w.out.WriteByte('`')
		}
	case atom.Strong, atom.B:
		w.out.WriteString("**")
	case atom.Em, atom.I:
		w.out.WriteString("*")
	case atom.A:
		if w.linkExtra > 0 {
			w.linkExtra--
		} else if n := len(w.links); n > 0 {
			if href := w.links[n-1]; href != "" {
				w.out.WriteString("](" + href + ")")
			}
			w.links = w.links[:n-1]
		}
	case atom.Tr:
		w.lines(1)
	default:
		if blocks[a] {
			w.lines(2)
		}
	}
}

// favicon keeps the first <link rel="icon"> (or "shortcut icon").
func (w *mdWriter) favicon(t html.Token) {
	if w.p.favicon != "" || !slices.Contains(strings.Fields(strings.ToLower(attr(t, "rel"))), "icon") {
		return
	}
	w.p.favicon = w.href(attr(t, "href"))
}

// href is ref made absolute against the page; a fragment, script or data
// reference is no link.
func (w *mdWriter) href(ref string) string {
	ref = strings.TrimSpace(ref)
	lower := strings.ToLower(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if w.base != nil {
		u = w.base.ResolveReference(u)
	}
	return u.String()
}

func attr(t html.Token, key string) string {
	for _, a := range t.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
