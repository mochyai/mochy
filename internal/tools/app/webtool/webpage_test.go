package webtool

import (
	"strings"
	"testing"
)

// WebFetch reads HTML as markdown: headings, paragraphs, lists, links,
// code and emphasis keep their structure; scripts, styles and markup are
// dropped; entities are decoded; links are absolute.
func TestReadHTMLMarkdown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, html, want string }{
		{"blocks", `<h1>Go</h1><p>A  language
			for <b>fast</b>, <i>simple</i> code.</p><h2>Install</h2><p>Run it.</p>`,
			"# Go\n\nA language for **fast**, *simple* code.\n\n## Install\n\nRun it."},
		{"links", `<p>See <a href="/doc/">the docs</a> and <a href="#top">top</a>, <a href="javascript:x()">js</a>.</p>`,
			"See [the docs](https://go.dev/doc/) and top, js."},
		{"lists", `<ul><li>one</li><li>two<ol><li>a</li><li>b</li></ol></li></ul><p>after</p>`,
			"- one\n- two\n  1. a\n  2. b\n\nafter"},
		{"code", "<p>Use <code>go build</code>:</p><pre><code>go build ./...\n  go test\n</code></pre><p>done</p>",
			"Use `go build`:\n\n```\ngo build ./...\n  go test\n```\n\ndone"},
		{"dropped", `<style>p{}</style><script>x()</script><noscript>n</noscript><svg><text>s</text></svg><p>kept</p><!-- c -->`,
			"kept"},
		{"entities", `<p>Fish &amp; chips &lt;3&nbsp;ok</p>`, "Fish & chips <3 ok"},
		{"breaks and rules", `<p>a<br>b</p><hr><p>c</p>`, "a\nb\n\n---\n\nc"},
		{"image", `<p><img src="/logo.png" alt="The  logo"> text</p>`, "![The logo](https://go.dev/logo.png) text"},
		{"table", `<table><tr><th>k</th><th>v</th></tr><tr><td>a</td><td>1</td></tr></table>`, "k | v\na | 1"},
		{"unclosed", `<div><p>open <b>bold`, "open **bold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readHTML(tc.html, "https://go.dev/x/page").markdown; got != tc.want {
				t.Fatalf("got\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// The title is the <title>'s text on one line, never in the markdown; the
// favicon is the first rel=icon link, made absolute.
func TestReadHTMLMeta(t *testing.T) {
	t.Parallel()
	p := readHTML(`<html><head><title>
		Go  &amp; you </title><link rel="apple-touch-icon" href="/apple.png"><link rel="Shortcut Icon" href="img/f.ico">
		<link rel="icon" href="/second.ico"></head><body><p>body</p></body></html>`, "https://go.dev/x/page")
	if p.title != "Go & you" || p.favicon != "https://go.dev/x/img/f.ico" || p.markdown != "body" {
		t.Fatalf("%+v", p)
	}
	p = readHTML(`<title>Real</title><body><svg><title>Menu</title></svg><p>x</p><title>Late</title></body>`, "https://go.dev/")
	if p.title != "Real" || p.markdown != "x" {
		t.Fatalf("an icon's or a second title leaked: %+v", p)
	}
	if p := readHTML(`<p>x</p>`, "https://go.dev/"); p.title != "" || p.favicon != "" {
		t.Fatalf("%+v", p)
	}
	if strings.Contains(readHTML(`<title>T</title><p>x</p>`, "").markdown, "T") {
		t.Fatal("the title is in the markdown")
	}
}

func TestReadHTMLDeeplyNestedListsBounded(t *testing.T) {
	t.Parallel()
	// 5000 unclosed <ul> followed by 500 <li> would blow up quadratically (~5 MiB
	// of spaces) if indentation and stack depth were unbounded.
	doc := strings.Repeat("<ul>", 5000) + strings.Repeat("<li>x</li>", 500) + strings.Repeat("</ul>", 5000)
	p := readHTML(doc, "https://example.com/")
	if len(p.markdown) > 50_000 {
		t.Fatalf("markdown grew to %d bytes, want bounded linear output", len(p.markdown))
	}
	if !strings.Contains(p.markdown, "- x") {
		t.Fatalf("missing list items in output: %q", p.markdown[:min(len(p.markdown), 100)])
	}
}
