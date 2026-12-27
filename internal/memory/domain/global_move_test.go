package domain

import (
	"strings"
	"testing"
)

// Relinking a card rewrites only the links into the old global directory,
// block or flow, quoted or not, and keeps every other byte: other fields,
// comments, line endings, the text and its indentation.
func TestRelinkCardChangesOnlyOldGlobalLinks(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"block list": {
			in:   "---\nid: c-1\ntitle: T\nsummary: S\ncustom: _global/cards/keep.md\nlinks:\n  - _global/cards/a.md\n# a note\n  - \"_global/cards/b.md\"\n  - 'sections/my_global/cards/c.md'\n  - sections/w/cards/_global/d.md\nsupersedes:\n  - _global/cards/x.md\n---\n    code block: _global/cards/a.md\n",
			want: "---\nid: c-1\ntitle: T\nsummary: S\ncustom: _global/cards/keep.md\nlinks:\n  - global/cards/a.md\n# a note\n  - \"global/cards/b.md\"\n  - 'sections/my_global/cards/c.md'\n  - sections/w/cards/_global/d.md\nsupersedes:\n  - _global/cards/x.md\n---\n    code block: _global/cards/a.md\n",
		},
		"flow list, CRLF": {
			in:   "---\r\nid: c-1\r\nlinks: [_global/cards/a.md, \"_global/b.md\", sections/my_global/c.md]\r\n---\r\ntext\r\n",
			want: "---\r\nid: c-1\r\nlinks: [global/cards/a.md, \"global/b.md\", sections/my_global/c.md]\r\n---\r\ntext\r\n",
		},
		"scalar": {
			in:   "---\nid: c-1\nlinks: _global/cards/a.md\n---\n",
			want: "---\nid: c-1\nlinks: global/cards/a.md\n---\n",
		},
	} {
		got, changed := RelinkCard([]byte(c.in))
		if !changed || string(got) != c.want {
			t.Fatalf("%s: changed %v\n got %q\nwant %q", name, changed, got, c.want)
		}
		if again, changed := RelinkCard(got); changed || string(again) != c.want {
			t.Fatalf("%s: a second relink changed %q", name, again)
		}
	}
	for name, in := range map[string]string{
		"no old link":    "---\nid: c-1\nlinks:\n  - global/cards/a.md\n---\n_global/cards/a.md in the text\n",
		"no frontmatter": "links:\n  - _global/cards/a.md\n",
	} {
		if got, changed := RelinkCard([]byte(in)); changed || string(got) != in {
			t.Fatalf("%s: relinked to %q", name, got)
		}
	}
}

// A summary's links move with the files they point at, inline ones
// included; a path that merely ends in the old name does not.
func TestRelinkSummaryMovesLinkTargets(t *testing.T) {
	in := "- Likes tea, see [notes](_global/notes.md)\n\n## Active Cards\n- [A](_global/cards/a.md) — a\n- [W](sections/my_global/cards/w.md)\n"
	want := "- Likes tea, see [notes](global/notes.md)\n\n## Active Cards\n- [A](global/cards/a.md) — a\n- [W](sections/my_global/cards/w.md)\n"
	if got := RelinkSummary(in); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// Baselines follow their files: keys move under global/ unless one is
// already there, and every baseline summary's links move as the files'
// do, so a pending edit compares the same before and after.
func TestMoveGlobalBaselinesKeepsPendingEdits(t *testing.T) {
	base := "- Likes tea\n\n## Active Cards\n- [A](_global/cards/a.md) — a\n- [B](_global/cards/b.md) — b\n"
	cur := "- Likes green tea\n\n## Active Cards\n- [A](_global/cards/a.md) — a\n"
	tokens, sums, changed := MoveGlobalBaselines(
		map[string]string{"_global/summary.md": "t-old", "sections/w/summary.md": "t-w", "_global/x.md": "t-x", "global/x.md": "t-kept"},
		map[string]string{"_global/summary.md": base, "sections/w/summary.md": "w"},
	)
	if !changed || len(tokens) != 3 || tokens["global/summary.md"] != "t-old" || tokens["global/x.md"] != "t-kept" || tokens["sections/w/summary.md"] != "t-w" {
		t.Fatalf("tokens = %v, changed %v", tokens, changed)
	}
	if len(sums) != 2 || sums["sections/w/summary.md"] != "w" {
		t.Fatalf("summaries = %v", sums)
	}
	before := UnifiedDiff(GlobalSummaryRelPath, base, cur)
	after := UnifiedDiff(GlobalSummaryRelPath, sums["global/summary.md"], RelinkSummary(cur))
	if RelinkSummary(before) != after || !strings.Contains(after, "- [B](global/cards/b.md)") || !strings.Contains(after, "+- Likes green tea") {
		t.Fatalf("pending edit before:\n%s\nafter:\n%s", before, after)
	}
	if _, _, changed := MoveGlobalBaselines(tokens, sums); changed {
		t.Fatal("moving moved baselines changed them")
	}
}
