package httpapi_test

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

func TestBranchMessagesPaginationParamsValidation(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")

		badQueries := []string{
			"?limit=0",
			"?limit=-1",
			"?limit=abc",
			"?limit=",
			"?limit=9999999999999999999999",
			"?before=0",
			"?before=-5",
			"?before=abc",
			"?before=",
			"?before=9223372036854775808",
			"?limit=10&before=bad",
			"?limit=bad&before=10",
		}
		for _, q := range badQueries {
			t.Run(q, func(t *testing.T) {
				rec := f.do("o1", http.MethodGet, "/branches/b1/messages"+q, "")
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("GET %s = %d %s, want 400", q, rec.Code, rec.Body)
				}
			})
		}
	})
}

func TestBranchMessagesPaginationBoundariesAndWalk(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-empty", "b-empty")

		// 0 rows: empty array, more omitted.
		for _, q := range []string{"", "?limit=10", "?before=5"} {
			rec := f.do("o1", http.MethodGet, "/branches/b-empty/messages"+q, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("empty %q: status %d %s", q, rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), `"more"`) {
				t.Fatalf("empty %q: expected more omitted, got %s", q, rec.Body)
			}
			got := decodeBody[testBranchMessages](t, rec)
			if len(got.Messages) != 0 || !strings.Contains(rec.Body.String(), `"messages":[]`) {
				t.Fatalf("empty %q: got %+v", q, got)
			}
		}

		// 7 rows: check no-params, exact limit, limit+1, before<=oldest, and full walk.
		f.openTree("o1", "t1", "b1")
		entries := make([]wire.Entry, 7)
		for i := range entries {
			role := wire.RoleUser
			if i%2 == 1 {
				role = wire.RoleAssistant
			}
			entries[i] = wire.Node{
				ID:    kernel.NodeID(fmt.Sprintf("n%d", i+1)),
				Role:  role,
				Parts: wire.Parts{wire.Text{Text: fmt.Sprintf("msg-%d", i+1)}},
			}
		}
		f.appendEntries("b1", entries...)

		// No params -> full list, more omitted.
		fullRec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if fullRec.Code != http.StatusOK {
			t.Fatalf("full: %d %s", fullRec.Code, fullRec.Body)
		}
		if strings.Contains(fullRec.Body.String(), `"more"`) {
			t.Fatalf("no params should omit more: %s", fullRec.Body)
		}
		full := decodeBody[testBranchMessages](t, fullRec)
		if len(full.Messages) != 7 {
			t.Fatalf("full len = %d, want 7", len(full.Messages))
		}

		// Exactly limit rows (7) -> more omitted.
		exactRec := f.do("o1", http.MethodGet, "/branches/b1/messages?limit=7", "")
		if exactRec.Code != http.StatusOK || strings.Contains(exactRec.Body.String(), `"more"`) {
			t.Fatalf("exact limit=7: %d %s", exactRec.Code, exactRec.Body)
		}
		exact := decodeBody[testBranchMessages](t, exactRec)
		if !reflect.DeepEqual(exact.Messages, full.Messages) {
			t.Fatalf("exact limit=7 messages differed from full")
		}

		// limit+1 rows (limit=6 on 7 rows) -> last 6 rows, more: true.
		plusOneRec := f.do("o1", http.MethodGet, "/branches/b1/messages?limit=6", "")
		if plusOneRec.Code != http.StatusOK {
			t.Fatalf("limit=6: %d %s", plusOneRec.Code, plusOneRec.Body)
		}
		plusOne := decodeBody[testBranchMessages](t, plusOneRec)
		if !plusOne.More || !reflect.DeepEqual(plusOne.Messages, full.Messages[1:]) {
			t.Fatalf("limit=6: more=%v len=%d, want more=true tail[1:]", plusOne.More, len(plusOne.Messages))
		}

		// Walk backwards with limit=3 using before=<oldest.No>: reconstructs full list.
		var pages [][]testRow
		var before int64
		for step := 0; step < 10; step++ {
			q := "?limit=3"
			if before > 0 {
				q = fmt.Sprintf("?limit=3&before=%d", before)
			}
			rec := f.do("o1", http.MethodGet, "/branches/b1/messages"+q, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("step %d (%s): %d %s", step, q, rec.Code, rec.Body)
			}
			page := decodeBody[testBranchMessages](t, rec)
			pages = append(pages, page.Messages)
			if !page.More {
				if strings.Contains(rec.Body.String(), `"more"`) {
					t.Fatalf("final page should omit more: %s", rec.Body)
				}
				break
			}
			if len(page.Messages) == 0 {
				t.Fatalf("step %d: more=true with empty messages", step)
			}
			before = page.Messages[0].No
		}
		if len(pages) != 3 || len(pages[0]) != 3 || len(pages[1]) != 3 || len(pages[2]) != 1 {
			t.Fatalf("unexpected page sizes: %d pages", len(pages))
		}
		slices.Reverse(pages)
		var walked []testRow
		for _, p := range pages {
			walked = append(walked, p...)
		}
		if !reflect.DeepEqual(walked, full.Messages) {
			t.Fatalf("walked pages did not match full list")
		}

		// before <= oldest.No returns empty array and omits more.
		olderRec := f.do("o1", http.MethodGet, fmt.Sprintf("/branches/b1/messages?before=%d&limit=3", full.Messages[0].No), "")
		if olderRec.Code != http.StatusOK || strings.Contains(olderRec.Body.String(), `"more"`) {
			t.Fatalf("before<=oldest: %d %s", olderRec.Code, olderRec.Body)
		}
		older := decodeBody[testBranchMessages](t, olderRec)
		if len(older.Messages) != 0 {
			t.Fatalf("before<=oldest len = %d, want 0", len(older.Messages))
		}
	})
}

func TestBranchMessagesPaginationDefaultLimitAndCap(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-big", "b-big")

		const total = 205
		entries := make([]wire.Entry, total)
		for i := range entries {
			entries[i] = wire.Node{
				ID:    kernel.NodeID(fmt.Sprintf("m%03d", i+1)),
				Role:  wire.RoleUser,
				Parts: wire.Parts{wire.Text{Text: fmt.Sprintf("msg-%d", i+1)}},
			}
		}
		f.appendEntries("b-big", entries...)

		// No params returns all 205 rows (not capped) and omits more.
		fullRec := f.do("o1", http.MethodGet, "/branches/b-big/messages", "")
		if fullRec.Code != http.StatusOK || strings.Contains(fullRec.Body.String(), `"more"`) {
			t.Fatalf("no params: %d", fullRec.Code)
		}
		full := decodeBody[testBranchMessages](t, fullRec)
		if len(full.Messages) != total {
			t.Fatalf("no params len = %d, want %d", len(full.Messages), total)
		}

		// limit > 200 is capped at 200.
		capRec := f.do("o1", http.MethodGet, "/branches/b-big/messages?limit=500", "")
		if capRec.Code != http.StatusOK {
			t.Fatalf("limit=500: %d %s", capRec.Code, capRec.Body)
		}
		capped := decodeBody[testBranchMessages](t, capRec)
		if len(capped.Messages) != 200 || !capped.More {
			t.Fatalf("limit=500: len=%d more=%v, want 200 true", len(capped.Messages), capped.More)
		}
		if capped.Messages[0].No != full.Messages[5].No || capped.Messages[199].No != full.Messages[204].No {
			t.Fatalf("limit=500 window = [%d..%d], want [%d..%d]",
				capped.Messages[0].No, capped.Messages[199].No, full.Messages[5].No, full.Messages[204].No)
		}

		// before without limit defaults limit to 50.
		beforeNo := full.Messages[100].No
		defRec := f.do("o1", http.MethodGet, fmt.Sprintf("/branches/b-big/messages?before=%d", beforeNo), "")
		if defRec.Code != http.StatusOK {
			t.Fatalf("before without limit: %d %s", defRec.Code, defRec.Body)
		}
		def := decodeBody[testBranchMessages](t, defRec)
		if len(def.Messages) != 50 || !def.More {
			t.Fatalf("before without limit: len=%d more=%v, want 50 true", len(def.Messages), def.More)
		}
		if def.Messages[0].No != full.Messages[50].No || def.Messages[49].No != full.Messages[99].No {
			t.Fatalf("before without limit window = [%d..%d], want [%d..%d]",
				def.Messages[0].No, def.Messages[49].No, full.Messages[50].No, full.Messages[99].No)
		}
	})
}

func TestBranchMessagesPaginationResolvesAttachmentsAcrossPageBoundary(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		t.Run("resolved_attachments and origin_key resolve across window boundary", func(t *testing.T) {
			a := newAncestry(t, db, true)

			// b-y has 8 visible rows: u1, a1, a2, t3, u4, uy, ay, z9.
			// Requesting limit=2 returns only [ay, z9], while u1/0, a1/1, t3/0 are in earlier pages.
			rec := a.do("o1", http.MethodGet, "/branches/b-y/messages?limit=2", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("tail page: %d %s", rec.Code, rec.Body)
			}
			body := decodeBody[struct {
				Messages []testResolvedRow `json:"messages"`
				More     bool              `json:"more"`
			}](t, rec)
			if !body.More || len(body.Messages) != 2 || body.Messages[0].Node.ID != "ay" || body.Messages[1].Node.ID != "z9" {
				t.Fatalf("tail page = more:%v rows:%+v, want more:true [ay z9]", body.More, body.Messages)
			}
			byNode := resolvedByNode(body.Messages)
			a.checkAyResolved(t, "paginated tail", byNode["ay"])

			// Append a scaled copy referencing ancestor a1/1 (outside the tail window) and verify origin_key.
			copy2 := a.putImage("o1", "image/jpeg", []byte("copy2"))
			a.appendEntries("b-y",
				wire.Node{ID: "a-call", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "c2", Name: "Read", Args: `{}`}}},
				wire.Node{ID: "t-copy", Role: wire.RoleTool, Parts: wire.Parts{
					wire.ToolResult{CallID: "c2", Name: "Read", Status: wire.ToolOK, Content: "ok"},
					wire.Image{Key: copy2, Mime: "image/jpeg", SourceRef: resourceuri.AttachmentRef{Node: "a1", Index: 1}},
				}},
			)
			rec = a.do("o1", http.MethodGet, "/branches/b-y/messages?limit=1", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("copy tail: %d %s", rec.Code, rec.Body)
			}
			got := decodeBody[testBranchMessages](t, rec)
			if !got.More || len(got.Messages) != 1 || got.Messages[0].Node.ID != "t-copy" {
				t.Fatalf("copy tail = %+v", got)
			}
			imgPart := got.Messages[0].Node.Parts[1]
			if imgPart.OriginKey != "key:"+a.kA || imgPart.SourceRef != "attachment:/a1/1" {
				t.Fatalf("scaled copy outside window: origin_key=%q source_ref=%q, want key:%s attachment:/a1/1",
					imgPart.OriginKey, imgPart.SourceRef, a.kA)
			}
		})

		t.Run("media work does not run on rows outside window", func(t *testing.T) {
			f := newConvFixture(t, db, false, 100)
			f.openTree("o1", "t-skip", "b-skip")
			oldKey := f.putImage("o1", "image/png", []byte("old-image"))
			newKey := f.putImage("o1", "image/png", []byte("new-image"))
			f.appendEntries("b-skip",
				wire.Node{ID: "u-skip-1", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: oldKey, Mime: "image/png"}}},
				wire.Node{ID: "a-skip-1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "first"}}},
				wire.Node{ID: "u-skip-2", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: newKey, Mime: "image/png"}}},
			)

			rec := f.do("o1", http.MethodGet, "/branches/b-skip/messages?limit=1", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("tail: %d %s", rec.Code, rec.Body)
			}
			if f.blobs.gets(oldKey) != 0 {
				t.Fatalf("old image outside window was fetched %d times, want 0", f.blobs.gets(oldKey))
			}
			if f.blobs.gets(newKey) != 1 {
				t.Fatalf("new image inside window was fetched %d times, want 1", f.blobs.gets(newKey))
			}
		})
	})
}

func TestBranchMessagesPaginationContextStartAndInstructionsHashConsistent(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-meta", "b-meta")

		wantHash := wire.InstructionsHash("system prompt v1")
		c := f.appendEntries("b-meta",
			wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{
				Instructions:     "system prompt v1",
				InstructionsHash: wantHash,
				Reason:           wire.EpochReasonInitial,
			}},
			wire.Node{ID: "u1", Role: wire.RoleUser, ClientID: "client-u1", Parts: wire.Parts{wire.Text{Text: "one"}}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "two"}}},
			wire.Node{ID: "u2", Role: wire.RoleUser, ClientID: "client-u2", Parts: wire.Parts{wire.Text{Text: "three"}}},
			wire.Node{ID: "a2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "four"}}},
			wire.Node{ID: "u3", Role: wire.RoleUser, ClientID: "client-u3", Parts: wire.Parts{wire.Text{Text: "five"}}},
		)
		// Compact up to u1, so context_start points at a1 (row index 1), which is outside the tail window of size 2.
		f.appendEntries("b-meta", wire.Segment{UpTo: c[1].Ref, Summary: "summary-1"})

		full := decodeBody[testBranchMessages](t, f.do("o1", http.MethodGet, "/branches/b-meta/messages", ""))
		if full.ContextStart == nil || full.ContextStart.UID != "a1" || full.ContextStart.Summary != "summary-1" {
			t.Fatalf("full context_start = %+v", full.ContextStart)
		}
		if full.InstructionsHash != wantHash {
			t.Fatalf("full instructions_hash = %q, want %q", full.InstructionsHash, wantHash)
		}

		// Check every page returns the exact same context_start and instructions_hash.
		var before int64
		for step := 0; step < 5; step++ {
			q := "?limit=2"
			if before > 0 {
				q = fmt.Sprintf("?limit=2&before=%d", before)
			}
			rec := f.do("o1", http.MethodGet, "/branches/b-meta/messages"+q, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("page %d: %d %s", step, rec.Code, rec.Body)
			}
			page := decodeBody[testBranchMessages](t, rec)
			if !reflect.DeepEqual(page.ContextStart, full.ContextStart) {
				t.Fatalf("page %d context_start = %+v, want %+v", step, page.ContextStart, full.ContextStart)
			}
			if page.InstructionsHash != wantHash {
				t.Fatalf("page %d instructions_hash = %q, want %q", step, page.InstructionsHash, wantHash)
			}
			if !page.More {
				break
			}
			before = page.Messages[0].No
		}
	})
}
