package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

type testWindowPage struct {
	UsageBefore *struct {
		BeforeNo      int64 `json:"before_no"`
		Rounds        int
		Input, Output int64
		CacheRead     int64 `json:"cache_read"`
	} `json:"usage_before"`
	Messages       []testRow           `json:"messages"`
	More           bool                `json:"more"`
	ContextNotices []testContextNotice `json:"context_notices"`
}

func skillDelta(name string) wire.ContextDeltaEntry {
	return wire.ContextDeltaEntry{
		ContextDelta: wire.ContextDelta{SkillsAdded: []wire.SkillSummary{{Name: name}}},
		Text:         "<system-reminder>\n" + name + "\n</system-reminder>",
	}
}

// walkPages reads b's history tail first in pages of limit rows.
func walkPages(t *testing.T, f *convFixture, b string, limit int) []testWindowPage {
	t.Helper()
	var pages []testWindowPage
	var before int64
	for range 50 {
		q := fmt.Sprintf("?limit=%d", limit)
		if before > 0 {
			q += fmt.Sprintf("&before=%d", before)
		}
		rec := f.do("o1", http.MethodGet, "/branches/"+b+"/messages"+q, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("page %d: %d %s", len(pages), rec.Code, rec.Body)
		}
		page := decodeBody[testWindowPage](t, rec)
		pages = append(pages, page)
		if !page.More {
			return pages
		}
		if len(page.Messages) == 0 || before > 0 && page.Messages[0].No >= before {
			t.Fatalf("cursor did not advance before %d: %+v", before, page)
		}
		before = page.Messages[0].No
	}
	t.Fatal("history never ended")
	return nil
}

// A page carries exactly the notices a client places among its own rows, so
// every notice arrives once, in the page it belongs to, and none sits above
// rows it does not follow.
func TestBranchMessagesWindowsContextNotices(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-n", "b-n")
		c := f.appendEntries("b-n",
			skillDelta("before-all"),
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "u1"}}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "a1"}}},
			skillDelta("after-a1"),
			wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "u2"}}},
			wire.Node{ID: "a2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "a2"}}},
			wire.Node{ID: "u3", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "u3"}}},
			wire.Node{ID: "a3", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "a3"}}},
			skillDelta("after-a3"),
		)
		full := decodeBody[testWindowPage](t, f.do("o1", http.MethodGet, "/branches/b-n/messages", ""))
		if len(full.ContextNotices) != 3 {
			t.Fatalf("full history notices = %+v, want 3", full.ContextNotices)
		}
		wantAfter := map[string]int64{"before-all": 0, "after-a1": c[2].No, "after-a3": c[7].No}

		rec := f.do("o1", http.MethodGet, fmt.Sprintf("/branches/b-n/messages?before=%d", c[1].No), "")
		if rec.Code != http.StatusOK {
			t.Fatalf("empty page: %d %s", rec.Code, rec.Body)
		}
		if page := decodeBody[testWindowPage](t, rec); len(page.Messages) != 0 || page.More || len(page.ContextNotices) != 0 {
			t.Fatalf("before first row: %+v", page)
		}
		pages := walkPages(t, f, "b-n", 2)
		if len(pages) != 3 {
			t.Fatalf("pages = %d, want 3", len(pages))
		}
		var seen []string
		for i, page := range pages {
			first, last := page.Messages[0].No, page.Messages[len(page.Messages)-1].No
			for _, n := range page.ContextNotices {
				name := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(n.Text, "<system-reminder>"), "</system-reminder>"))
				seen = append(seen, name)
				if n.AfterNo != wantAfter[name] {
					t.Fatalf("notice %s after_no = %d, want %d", name, n.AfterNo, wantAfter[name])
				}
				oldest := i == len(pages)-1
				if (n.AfterNo < first && !oldest) || (i > 0 && n.AfterNo > last) {
					t.Fatalf("page %d [%d..%d] carries notice %s after %d", i, first, last, name, n.AfterNo)
				}
			}
		}
		slices.Sort(seen)
		if !slices.Equal(seen, []string{"after-a1", "after-a3", "before-all"}) {
			t.Fatalf("notices across pages = %v, want each once", seen)
		}
		// The tail page (u3, a3) carries only the notice that follows it.
		if got := pages[0].ContextNotices; len(got) != 1 || got[0].AfterNo != c[7].No {
			t.Fatalf("tail page notices = %+v", got)
		}
	})
}

// A fork inherits only the path through the fork point. Gaps in row
// numbers do not represent missing rounds.
func TestBranchMessagesUsageBeforeTail(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "tree", "parent")
		round := func(id string) wire.Node {
			return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: id}}, Usage: &wire.TokenUsage{Input: 10, Output: 2, CacheRead: 4}}
		}
		var parent, child []wire.Entry
		for i := range 80 {
			parent = append(parent, round(fmt.Sprintf("p%d", i)))
		}
		f.appendEntries("parent", parent...)
		f.fork("o1", "parent", "p79", "child", wire.BranchUser)
		f.appendEntries("parent", round("sibling"))
		for i := range 20 {
			child = append(child, round(fmt.Sprintf("c%d", i)))
		}
		c := f.appendEntries("child", child...)
		pages := walkPages(t, f, "child", 20)
		if len(pages) != 5 || len(pages[0].Messages) != 20 {
			t.Fatalf("unexpected pages: %+v", pages)
		}
		u := pages[0].UsageBefore
		if u == nil || u.BeforeNo != c[0].No || u.Rounds != 80 || u.Input != 800 || u.Output != 160 || u.CacheRead != 320 {
			t.Fatalf("usage before tail = %+v", u)
		}
		for _, page := range pages[1:] {
			if page.UsageBefore != nil {
				t.Fatal("older page replaced the tail prefix")
			}
		}
	})
}
