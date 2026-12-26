package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
)

type testPart struct {
	T         string `json:"t"`
	Text      string `json:"text"`
	Key       string `json:"key"`
	URL       string `json:"url"`
	Mime      string `json:"mime"`
	Data      string `json:"data"`
	Ref       string `json:"ref"`
	SourceRef string `json:"source_ref"`
	QuotedRef string `json:"quoted_ref"`
	OriginKey string `json:"origin_key"`
	CallID    string `json:"call"`
	Name      string `json:"name"`
	Args      string `json:"args"`
	Index     *int   `json:"idx"`
}

type testNode struct {
	ID           string             `json:"id"`
	Role         string             `json:"role"`
	Parts        []testPart         `json:"parts"`
	Origin       wire.Origin        `json:"origin"`
	Extras       wire.Extras        `json:"extras"`
	ClientID     string             `json:"client_id"`
	Usage        *wire.TokenUsage   `json:"usage"`
	FinishReason string             `json:"finish_reason"`
	ReasoningMs  int64              `json:"reasoning_ms"`
	Timing       wire.ContentTiming `json:"timing"`
	Display      json.RawMessage    `json:"display"`
	View         map[string]any     `json:"view"`
}

type testSiblingOption struct {
	No       int64  `json:"no"`
	BranchID string `json:"branch_id"`
}

type testSiblings struct {
	Current int                 `json:"current"`
	Total   int                 `json:"total"`
	Options []testSiblingOption `json:"options"`
}

type testRow struct {
	No           int64         `json:"no"`
	ParentNo     int64         `json:"parent_no"`
	BranchID     string        `json:"branch_id"`
	CreatedAt    string        `json:"created_at"`
	StartsBranch bool          `json:"starts_branch"`
	Siblings     *testSiblings `json:"siblings"`
	Node         testNode      `json:"node"`
}

type testSkillChanges struct {
	Added   []string `json:"added"`
	Updated []string `json:"updated"`
	Removed []string `json:"removed"`
}

type testContextNotice struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	AfterNo   int64             `json:"after_no"`
	CreatedAt string            `json:"created_at"`
	Skills    *testSkillChanges `json:"skills"`
	Text      string            `json:"text"`
}

type testBranchMessages struct {
	BranchID         string              `json:"branch_id"`
	TreeID           string              `json:"tree_id"`
	Messages         []testRow           `json:"messages"`
	More             bool                `json:"more"`
	ContextStart     *testContextStart   `json:"context_start"`
	InstructionsHash string              `json:"instructions_hash"`
	ContextNotices   []testContextNotice `json:"context_notices"`
}

type testContextStart struct {
	No      int64  `json:"no"`
	UID     string `json:"uid"`
	Summary string `json:"summary"`
}

type testTreeBranch struct {
	BranchID string    `json:"branch_id"`
	Messages []testRow `json:"messages"`
}

type testTreeMessages struct {
	TreeID   string           `json:"tree_id"`
	Branches []testTreeBranch `json:"branches"`
}

func TestMessagesStatusDistinction(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")
		f.openTree("o1", "t-del", "b-del")
		f.deleteBranch("o1", "b-del")

		cases := []struct {
			name   string
			owner  kernel.OwnerID
			path   string
			status int
			errMsg string
		}{
			{"branch unauthenticated", "", "/branches/b1/messages", http.StatusUnauthorized, "Unauthorized"},
			{"branch ok", "o1", "/branches/b1/messages", http.StatusOK, ""},
			{"branch foreign returns 403", "o2", "/branches/b1/messages", http.StatusForbidden, "Forbidden"},
			{"branch missing returns 404", "o1", "/branches/missing/messages", http.StatusNotFound, "Not Found"},
			{"branch deleted returns 404", "o1", "/branches/b-del/messages", http.StatusNotFound, "Not Found"},
			{"branch deleted foreign returns 404", "o2", "/branches/b-del/messages", http.StatusNotFound, "Not Found"},
			{"branch malformed returns 404", "o1", "/branches/a:b/messages", http.StatusNotFound, "Not Found"},
			{"branch given tree id returns 404", "o1", "/branches/t1/messages", http.StatusNotFound, "Not Found"},

			{"tree unauthenticated", "", "/trees/t1/messages", http.StatusUnauthorized, "Unauthorized"},
			{"tree by tree id ok", "o1", "/trees/t1/messages", http.StatusOK, ""},
			{"tree by branch id ok", "o1", "/trees/b1/messages", http.StatusOK, ""},
			{"tree foreign by tree id returns 403", "o2", "/trees/t1/messages", http.StatusForbidden, "Forbidden"},
			{"tree foreign by branch id returns 403", "o2", "/trees/b1/messages", http.StatusForbidden, "Forbidden"},
			{"tree missing returns 404", "o1", "/trees/missing/messages", http.StatusNotFound, "Not Found"},
			{"tree deleted by tree id returns 404", "o1", "/trees/t-del/messages", http.StatusNotFound, "Not Found"},
			{"tree deleted by branch id returns 404", "o1", "/trees/b-del/messages", http.StatusNotFound, "Not Found"},
			{"tree malformed returns 404", "o1", "/trees/a:b/messages", http.StatusNotFound, "Not Found"},

			// Existing routes retain their original 404/400 behavior.
			{"legacy history foreign stays 404", "o2", "/branches/b1/history", http.StatusNotFound, "Not Found"},
			{"legacy map foreign stays 404", "o2", "/trees/t1/map", http.StatusNotFound, "Not Found"},
			{"legacy map malformed stays 400", "o1", "/trees/a:b/map", http.StatusBadRequest, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := f.do(tc.owner, http.MethodGet, tc.path, "")
				if rec.Code != tc.status {
					t.Fatalf("GET %s as %q = %d %s, want %d", tc.path, tc.owner, rec.Code, rec.Body, tc.status)
				}
				if tc.errMsg != "" {
					body := decodeBody[map[string]string](t, rec)
					if body["message"] != tc.errMsg || body["error"] == "" {
						t.Fatalf("error body = %v, want message=%q with code", body, tc.errMsg)
					}
				}
			})
		}
	})
}

func TestBranchMessagesShapeSiblingsAndContextStart(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")

		// Empty branch returns empty messages array and explicit null context_start.
		emptyRec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if emptyRec.Code != http.StatusOK || !strings.Contains(emptyRec.Body.String(), `"context_start":null`) ||
			!strings.Contains(emptyRec.Body.String(), `"messages":[]`) {
			t.Fatalf("empty branch = %d %s", emptyRec.Code, emptyRec.Body)
		}

		idx0 := 0
		c1 := f.appendEntries("b1",
			wire.Node{ID: "u1", Role: wire.RoleUser, ClientID: "client-u1", Parts: wire.Parts{wire.Text{Text: "hello"}}},
			wire.Node{
				ID:           "a1",
				Role:         wire.RoleAssistant,
				Origin:       wire.Origin{Run: "r1", Agent: "ag1", Mode: wire.ModeAgent, Model: "m1", Upstream: "gpt-5"},
				Extras:       wire.Extras{Origin: wire.PrivateOriginPrefix + "secret", Values: map[string]json.RawMessage{"sig": json.RawMessage(`"x"`)}},
				Usage:        &wire.TokenUsage{Input: 10, CacheRead: 2, Output: 5, Total: 15},
				FinishReason: "tool_calls",
				ReasoningMs:  1200,
				Timing:       wire.ContentTiming{Body: wire.ContentSpan{Start: 100, End: 200}},
				Display:      json.RawMessage(`{"tag":"ok"}`),
				Parts: wire.Parts{
					wire.Text{Text: "checking"},
					wire.ToolCall{CallID: "call1", Name: "read", Args: `{}`, Index: &idx0},
				},
			},
			wire.Node{
				ID:    "tr1",
				Role:  wire.RoleTool,
				Parts: wire.Parts{wire.ToolResult{CallID: "call1", Name: "read", Status: wire.ToolOK, Content: "done"}},
			},
		)
		// Fork sibling reply after u1, then compact b1 up to u1 (a closed node).
		f.fork("o1", "b1", "u1", "b2", wire.BranchUser)
		c2 := f.appendEntries("b2",
			wire.Node{ID: "a2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "alt"}}},
		)
		f.appendEntries("b1",
			wire.Segment{UpTo: c1[0].Ref, Summary: "compacted"},
			wire.Node{ID: wire.UnnamedReplyPrefix + "99", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "after"}}},
		)

		rec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		got := decodeBody[testBranchMessages](t, rec)
		if got.BranchID != "b1" || got.TreeID != "t1" || len(got.Messages) != 4 {
			t.Fatalf("got = %+v", got)
		}
		u, a := got.Messages[0], got.Messages[1]
		if u.No != c1[0].No || u.ParentNo != 0 || u.BranchID != "b1" || u.StartsBranch || u.Siblings != nil || u.Node.ClientID != "client-u1" {
			t.Fatalf("user row = %+v", u)
		}
		if _, err := time.Parse(time.RFC3339Nano, u.CreatedAt); err != nil {
			t.Fatalf("created_at %q invalid RFC3339: %v", u.CreatedAt, err)
		}
		if a.ParentNo != u.No || !a.StartsBranch || a.Siblings == nil || a.Siblings.Current != 1 || a.Siblings.Total != 2 {
			t.Fatalf("assistant row = %+v", a)
		}
		if len(a.Siblings.Options) != 2 || a.Siblings.Options[0] != (testSiblingOption{No: c1[1].No, BranchID: "b1"}) ||
			a.Siblings.Options[1] != (testSiblingOption{No: c2[0].No, BranchID: "b2"}) {
			t.Fatalf("siblings = %+v", a.Siblings)
		}
		if a.Node.Extras.Origin != "" || len(a.Node.Extras.Values) != 0 {
			t.Fatalf("private extras leaked: %+v", a.Node.Extras)
		}
		if a.Node.Usage == nil || a.Node.Usage.Total != 15 || a.Node.FinishReason != "tool_calls" || a.Node.ReasoningMs != 1200 {
			t.Fatalf("assistant metadata = %+v", a.Node)
		}
		if len(a.Node.Parts) != 2 || a.Node.Parts[1].Index == nil || *a.Node.Parts[1].Index != 0 {
			t.Fatalf("assistant parts = %+v", a.Node.Parts)
		}
		// Segment ended at u1, so context_start is named assistant reply a1 (uid == "a1").
		if got.ContextStart == nil || got.ContextStart.No != c1[1].No || got.ContextStart.UID != "a1" || got.ContextStart.Summary != "compacted" {
			t.Fatalf("context_start = %+v, want no=%d uid='a1' summary='compacted'", got.ContextStart, c1[1].No)
		}

		// Segment ending at tr1 (closed) points context_start at the unnamed assistant reply (uid empty).
		f.appendEntries("b1", wire.Segment{UpTo: c1[2].Ref, Summary: "compacted-2"})
		rec = f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		got = decodeBody[testBranchMessages](t, rec)
		if got.ContextStart == nil || got.ContextStart.No != got.Messages[3].No || got.ContextStart.UID != "" || got.ContextStart.Summary != "compacted-2" {
			t.Fatalf("unnamed reply context_start = %+v", got.ContextStart)
		}

		// Segment ending at a2 on b2 (strictly before u2) points context_start to user ClientID.
		c2u := f.appendEntries("b2",
			wire.Node{ID: "u2", Role: wire.RoleUser, ClientID: "client-u2", Parts: wire.Parts{wire.Text{Text: "follow-up"}}},
			wire.Segment{UpTo: c2[0].Ref, Summary: "compacted-b2"},
		)
		rec = f.do("o1", http.MethodGet, "/branches/b2/messages", "")
		got = decodeBody[testBranchMessages](t, rec)
		if got.ContextStart == nil || got.ContextStart.No != c2u[0].No || got.ContextStart.UID != "client-u2" || got.ContextStart.Summary != "compacted-b2" {
			t.Fatalf("user context_start = %+v, want no=%d uid='client-u2' summary='compacted-b2'", got.ContextStart, c2u[0].No)
		}
	})
}

func TestMessagesImageSigningAndInlineFallback(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		t.Run("public signs blob URLs", func(t *testing.T) {
			f := newConvFixture(t, db, true, 100)
			f.openTree("o1", "t-pub", "b-pub")
			goodKey := f.putImage("o1", "image/png", []byte("png-bytes"))
			badKey := f.putImage("o1", "image/jpeg", []byte("bad-sign"))
			f.blobs.failSign[badKey] = errors.New("sign failed")
			toolKey := f.putImage("o1", "image/webp", []byte("tool-img"))

			f.appendEntries("b-pub",
				wire.Node{
					ID:   "u1",
					Role: wire.RoleUser,
					Parts: wire.Parts{
						wire.Text{Text: "look"},
						wire.Image{Key: goodKey, Mime: "image/png"},
						wire.Image{Key: badKey, Mime: "image/jpeg"},
						wire.Image{Mime: "image/gif", Data: "R0lGOD=="},
					},
				},
				wire.Node{
					ID:   "a1",
					Role: wire.RoleAssistant,
					Parts: wire.Parts{
						wire.ToolCall{CallID: "c1", Name: "view", Args: `{}`},
					},
				},
				wire.Node{
					ID:      "tr1",
					Role:    wire.RoleTool,
					Display: json.RawMessage(`{"image_gen":{"model":"img-1"}}`),
					Usage:   &wire.TokenUsage{Input: 1, Total: 1, GeneratedImages: 1},
					Parts: wire.Parts{
						wire.ToolResult{CallID: "c1", Name: "view", Status: wire.ToolOK, Content: "ok"},
						wire.Image{Key: toolKey, Mime: "image/webp", SourceRef: resourceuri.AttachmentRef{Node: "u1", Index: 0}},
					},
				},
			)

			rec := f.do("o1", http.MethodGet, "/branches/b-pub/messages", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			got := decodeBody[testBranchMessages](t, rec)
			uParts := got.Messages[0].Node.Parts
			if uParts[1].Key != goodKey || !strings.HasPrefix(uParts[1].URL, "/api/blob/") || uParts[1].Data != "" || uParts[1].Ref != "attachment:/u1/0" {
				t.Fatalf("good image = %+v", uParts[1])
			}
			if uParts[2].Key != badKey || uParts[2].URL != "" || uParts[2].Data != "" || uParts[2].Ref != "attachment:/u1/1" {
				t.Fatalf("unsignable image = %+v", uParts[2])
			}
			if uParts[3].Key != "" || uParts[3].Data != "R0lGOD==" || uParts[3].URL != "" || uParts[3].Ref != "" {
				t.Fatalf("inline fallback image = %+v", uParts[3])
			}
			tNode := got.Messages[2].Node
			tParts := tNode.Parts
			if len(tParts) != 2 || tParts[1].Key != toolKey || !strings.HasPrefix(tParts[1].URL, "/api/blob/") ||
				tParts[1].Ref != "attachment:/tr1/0" || tParts[1].SourceRef != "attachment:/u1/0" || tParts[1].OriginKey != "key:"+goodKey {
				t.Fatalf("tool image = %+v", tParts)
			}
			if tNode.Usage == nil || tNode.Usage.GeneratedImages != 1 || string(tNode.Display) != `{"image_gen":{"model":"img-1"}}` {
				t.Fatalf("tool node image_gen/usage = %+v", tNode)
			}
		})

		t.Run("non-public inlines bytes and falls back to signed URL", func(t *testing.T) {
			f := newConvFixture(t, db, false, 100)
			f.openTree("o1", "t-inl", "b-inl")
			inlineKey := f.putImage("o1", "image/png", []byte("pixel!"))
			unreadableKey := f.putImage("o1", "image/png", []byte("gone!"))
			f.blobs.failGet[unreadableKey] = errors.New("read failed")

			f.appendEntries("b-inl", wire.Node{
				ID:   "u-inl-1",
				Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Image{Key: inlineKey, Mime: "image/png"},
					wire.Image{Key: unreadableKey, Mime: "image/png"},
				},
			})

			rec := f.do("o1", http.MethodGet, "/branches/b-inl/messages", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			got := decodeBody[testBranchMessages](t, rec)
			ps := got.Messages[0].Node.Parts
			wantB64 := base64.StdEncoding.EncodeToString([]byte("pixel!"))
			if ps[0].Key != inlineKey || ps[0].Data != wantB64 || ps[0].URL != "" {
				t.Fatalf("inlined image = %+v, want data=%q no url", ps[0], wantB64)
			}
			if ps[1].Key != unreadableKey || ps[1].Data != "" || !strings.HasPrefix(ps[1].URL, "/api/blob/") {
				t.Fatalf("fallback signed image = %+v", ps[1])
			}

			// Nil files handler degrades cleanly without panicking.
			noFiles := http.NewServeMux()
			httpapi.Register(noFiles, f.svc, f.deps, httpapi.Config{Branches: allowAllBranches()})
			req := httptest.NewRequest(http.MethodGet, "/branches/b-inl/messages", nil)
			req = req.WithContext(withPrincipal(req.Context(), "o1"))
			nfRec := httptest.NewRecorder()
			noFiles.ServeHTTP(nfRec, req)
			if nfRec.Code != http.StatusOK {
				t.Fatalf("nil files status %d: %s", nfRec.Code, nfRec.Body)
			}
		})

		t.Run("non-public enforces response-level inline byte budget", func(t *testing.T) {
			f := newConvFixture(t, db, false, 100)
			f.openTree("o1", "t-bud", "b-bud")
			k1 := f.putImage("o1", "image/png", []byte("aaaaaa"))      // 6B -> fits (rem=6)
			kBig := f.putImage("o1", "image/png", []byte("123456789")) // 9B -> exceeds rem=6, signed without Get
			k2 := f.putImage("o1", "image/png", []byte("bbbbbb"))      // 6B -> fits (rem=0)
			k3 := f.putImage("o1", "image/png", []byte("cccc"))        // 4B -> budget exhausted, signed without Get
			k4 := f.putImage("o1", "image/png", []byte("ddddd"))       // 5B on sibling branch -> budget exhausted in tree response

			f.appendEntries("b-bud", wire.Node{
				ID:   "u-bud-1",
				Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Image{Key: k1, Mime: "image/png"},
					wire.Image{Key: kBig, Mime: "image/png"},
					wire.Image{Key: k2, Mime: "image/png"},
					wire.Image{Key: k3, Mime: "image/png"},
				},
			})
			f.fork("o1", "b-bud", "u-bud-1", "b-bud-2", wire.BranchUser)
			f.appendEntries("b-bud-2", wire.Node{
				ID:   "a-bud-2",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.Image{Key: k4, Mime: "image/png"},
				},
			})

			mux := http.NewServeMux()
			httpapi.Register(mux, f.svc, f.deps, httpapi.Config{
				Files:          f.keys,
				Imports:        f.imp,
				Registry:       f.reg,
				Branches:       allowAllBranches(),
				Clock:          f.clock,
				Log:            slog.New(slog.DiscardHandler),
				MaxInlineBytes: 12,
			})
			doBudget := func(path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req = req.WithContext(withPrincipal(req.Context(), "o1"))
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s status %d: %s", path, rec.Code, rec.Body)
				}
				return rec
			}

			// Branch endpoint: k1 and k2 inline (12B total); kBig and k3 fall back to signed URL without Get.
			branchGot := decodeBody[testBranchMessages](t, doBudget("/branches/b-bud/messages"))
			ps := branchGot.Messages[0].Node.Parts
			if ps[0].Data != base64.StdEncoding.EncodeToString([]byte("aaaaaa")) || ps[0].URL != "" {
				t.Fatalf("k1 = %+v, want inline", ps[0])
			}
			if ps[1].Data != "" || !strings.HasPrefix(ps[1].URL, "/api/blob/") {
				t.Fatalf("kBig = %+v, want signed URL fallback", ps[1])
			}
			if ps[2].Data != base64.StdEncoding.EncodeToString([]byte("bbbbbb")) || ps[2].URL != "" {
				t.Fatalf("k2 = %+v, want inline", ps[2])
			}
			if ps[3].Data != "" || !strings.HasPrefix(ps[3].URL, "/api/blob/") {
				t.Fatalf("k3 = %+v, want signed URL fallback", ps[3])
			}
			if f.blobs.gets(kBig) != 0 || f.blobs.gets(k3) != 0 {
				t.Fatalf("over-budget blobs were read via Get: kBig=%d k3=%d", f.blobs.gets(kBig), f.blobs.gets(k3))
			}

			// Tree endpoint: budget applies across all branches in the response, so b-bud-2's k4 falls back to signed URL.
			treeGot := decodeBody[testTreeMessages](t, doBudget("/trees/t-bud/messages"))
			if len(treeGot.Branches) != 2 {
				t.Fatalf("tree branches = %+v, want 2", treeGot.Branches)
			}
			var b2Part testPart
			for _, br := range treeGot.Branches {
				if br.BranchID == "b-bud-2" {
					b2Part = br.Messages[0].Node.Parts[0]
				}
			}
			if b2Part.Key != k4 || b2Part.Data != "" || !strings.HasPrefix(b2Part.URL, "/api/blob/") {
				t.Fatalf("b-bud-2 k4 = %+v, want signed URL fallback", b2Part)
			}
			if f.blobs.gets(k4) != 0 {
				t.Fatalf("k4 read via Get %d times after budget exhausted, want 0", f.blobs.gets(k4))
			}
		})
	})
}

func TestTreeMessagesByTreeOrBranchID(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-empty", "b-empty")
		emptyRec := f.do("o1", http.MethodGet, "/trees/t-empty/messages", "")
		if emptyRec.Code != http.StatusOK || !strings.Contains(emptyRec.Body.String(), `"branches":[]`) {
			t.Fatalf("empty tree = %d %s", emptyRec.Code, emptyRec.Body)
		}

		f.openTree("o1", "t1", "b1")
		imgKey := f.putImage("o1", "image/png", []byte("tree-img"))
		f.appendEntries("b1",
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "root"}, wire.Image{Key: imgKey, Mime: "image/png"}}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ans-1"}}},
		)
		f.fork("o1", "b1", "u1", "b2", wire.BranchUser)
		f.appendEntries("b2",
			wire.Node{ID: "a2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ans-2"}}},
		)

		byTree := f.do("o1", http.MethodGet, "/trees/t1/messages", "")
		byBranch := f.do("o1", http.MethodGet, "/trees/b2/messages", "")
		if byTree.Code != http.StatusOK || byBranch.Code != http.StatusOK {
			t.Fatalf("byTree=%d byBranch=%d", byTree.Code, byBranch.Code)
		}
		gt := decodeBody[testTreeMessages](t, byTree)
		gb := decodeBody[testTreeMessages](t, byBranch)
		if gt.TreeID != "t1" || gb.TreeID != "t1" || len(gt.Branches) != 2 || len(gb.Branches) != 2 {
			t.Fatalf("tree=%+v branch=%+v", gt, gb)
		}
		if gt.Branches[0].BranchID != "b1" || len(gt.Branches[0].Messages) != 2 ||
			gt.Branches[1].BranchID != "b2" || len(gt.Branches[1].Messages) != 1 {
			t.Fatalf("branches = %+v", gt.Branches)
		}
		// Shared root image is signed via the same encoder.
		if u := gt.Branches[0].Messages[0].Node.Parts[1].URL; !strings.HasPrefix(u, "/api/blob/") {
			t.Fatalf("tree root image url = %q", u)
		}
		if byTree.Body.String() != byBranch.Body.String() {
			t.Fatalf("tree vs branch response differed:\ntree:   %s\nbranch: %s", byTree.Body, byBranch.Body)
		}
	})
}

// Every row's node carries the view on both message reads, empty when it
// says nothing: uid, notice and inbox_seq are written only when set.
func TestMessageRowsCarryTheView(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")
		f.appendEntries("b1",
			wire.Node{ID: "n3", Role: wire.RoleUser, ClientID: "inbox_3", Display: json.RawMessage(`{"system_reminder":true}`),
				Parts: wire.Parts{wire.Text{Text: "task done"}}},
			wire.Node{ID: "u1", Role: wire.RoleUser, ClientID: "client-u1", Parts: wire.Parts{wire.Text{Text: "hello"}}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "call1", Name: "read", Args: `{}`}}},
			wire.Node{ID: "tr1", Role: wire.RoleTool, Parts: wire.Parts{wire.ToolResult{CallID: "call1", Name: "read", Status: wire.ToolOK, Content: "ok"}}},
			wire.Node{ID: wire.UnnamedReplyPrefix + "9", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "after"}}},
		)
		want := []map[string]any{
			{"uid": "inbox_3", "notice": true, "inbox_seq": 3.0},
			{"uid": "client-u1"},
			{"uid": "a1"},
			{},
			{},
		}
		check := func(path string, rows []testRow) {
			t.Helper()
			if len(rows) != len(want) {
				t.Fatalf("%s: %d rows, want %d", path, len(rows), len(want))
			}
			for i, r := range rows {
				if !reflect.DeepEqual(r.Node.View, want[i]) {
					t.Errorf("%s row %d: view = %v, want %v", path, i, r.Node.View, want[i])
				}
			}
		}

		rec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("branch status %d: %s", rec.Code, rec.Body)
		}
		check("branch", decodeBody[testBranchMessages](t, rec).Messages)

		rec = f.do("o1", http.MethodGet, "/trees/t1/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("tree status %d: %s", rec.Code, rec.Body)
		}
		tree := decodeBody[testTreeMessages](t, rec)
		if len(tree.Branches) != 1 {
			t.Fatalf("tree branches = %d, want 1", len(tree.Branches))
		}
		check("tree", tree.Branches[0].Messages)
	})
}

func TestBranchMessagesSkillNoticesAndSummaryOmitEmpty(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")

		c1 := f.appendEntries("b1",
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hello"}}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c1", Name: "read", Args: "{}"},
			}},
			wire.Node{ID: "tr1", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c1", Name: "read", Status: wire.ToolOK, Content: "ok"},
			}},
		)

		// Before any skill delta, context_notices is omitted from the JSON payload.
		rec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"context_notices"`) {
			t.Fatalf("expected omitted context_notices, got %d %s", rec.Code, rec.Body)
		}

		// Commit a skill-update ContextDeltaEntry plus an empty-summary Segment.
		c2 := f.appendEntries("b1",
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					SkillsAdded:   []wire.SkillSummary{{Name: "zeta"}, {Name: "alpha"}},
					SkillsRemoved: []string{"old-skill"},
				},
				Text: "<system-reminder>\nskill changes\n</system-reminder>",
			},
			wire.Segment{UpTo: c1[0].Ref, Summary: ""},
		)

		rec = f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), `"summary"`) {
			t.Fatalf("empty summary should be omitted: %s", rec.Body)
		}
		got := decodeBody[testBranchMessages](t, rec)
		if len(got.ContextNotices) != 1 {
			t.Fatalf("context_notices = %+v, want 1", got.ContextNotices)
		}
		n := got.ContextNotices[0]
		wantID := "ctx:" + wire.FormatRef(c2[0].Ref)
		if n.ID != wantID || n.Kind != "skill_update" || n.AfterNo != c1[1].No ||
			n.Text != "<system-reminder>\nskill changes\n</system-reminder>" ||
			n.Skills == nil ||
			!reflect.DeepEqual(n.Skills.Added, []string{"alpha", "zeta"}) ||
			len(n.Skills.Updated) != 0 ||
			!reflect.DeepEqual(n.Skills.Removed, []string{"old-skill"}) {
			t.Fatalf("notice = %+v (want id=%q after_no=%d)", n, wantID, c1[1].No)
		}
		if _, err := time.Parse(time.RFC3339Nano, n.CreatedAt); err != nil {
			t.Fatalf("created_at %q invalid RFC3339: %v", n.CreatedAt, err)
		}
	})
}

func TestMessagesStripInternalFieldsOverHTTP(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")
		imgKey := f.putImage("o1", "image/png", []byte("png"))
		idx0 := 0
		f.appendEntries("b1",
			wire.Node{
				ID:   "u1",
				Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Text{Text: "hi"},
					wire.Image{Key: imgKey, Mime: "image/png"},
					wire.File{Key: "u/o1/internal", Name: "secret.txt", Internal: true},
				},
			},
			wire.Node{
				ID:          "a1",
				Role:        wire.RoleAssistant,
				Annotations: wire.Annotations{Sources: []wire.SourceID{"external"}},
				Extras: wire.Extras{
					Origin:  "anthropic/claude",
					Values:  map[string]json.RawMessage{"claude_signature": json.RawMessage(`"sig-blob"`)},
					Runtime: map[string]json.RawMessage{"protocol_endpoint": json.RawMessage(`"ep"`)},
				},
				Parts: wire.Parts{
					wire.Reasoning{Text: "plan", Signature: "thinking-proof"},
					wire.Text{Text: "calling"},
					wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`, Index: &idx0},
					wire.ToolCall{CallID: "c2", Name: "Glob", Args: `{}`},
				},
			},
			wire.Node{
				ID:   "tr1",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{
						CallID:  "c1",
						Name:    "Read",
						Status:  wire.ToolOK,
						Content: "ok",
						Spill:   &tool.SpillRef{Path: "/var/spill/1", Bytes: 999},
						File:    &tool.FileState{World: "w1", Path: "/src/a.go", Version: "v1"},
					},
					wire.Image{Key: imgKey, Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "u1", Index: 0}},
				},
			},
		)

		checkRows := func(label string, rawRows []any) {
			t.Helper()
			if len(rawRows) != 3 {
				t.Fatalf("%s: got %d rows, want 3", label, len(rawRows))
			}
			for ri, rawRow := range rawRows {
				node := rawRow.(map[string]any)["node"].(map[string]any)
				for _, k := range []string{"annotations", "extras", "notices"} {
					if _, exists := node[k]; exists {
						t.Errorf("%s row[%d]: leaked node.%s", label, ri, k)
					}
				}
				parts, _ := node["parts"].([]any)
				for pi, rawPart := range parts {
					part := rawPart.(map[string]any)
					for _, k := range []string{"sig", "spill", "file", "internal", "source", "quoted"} {
						if _, exists := part[k]; exists {
							t.Errorf("%s row[%d].parts[%d]: leaked %s", label, ri, pi, k)
						}
					}
				}
			}
			// Verify explicit idx=0 vs omitted idx=nil preserved.
			aParts := rawRows[1].(map[string]any)["node"].(map[string]any)["parts"].([]any)
			if aParts[2].(map[string]any)["idx"] != float64(0) {
				t.Errorf("%s: tool_call[0] idx = %v, want 0", label, aParts[2].(map[string]any)["idx"])
			}
			if _, hasNilIdx := aParts[3].(map[string]any)["idx"]; hasNilIdx {
				t.Errorf("%s: tool_call[1] nil idx should be omitted", label)
			}
		}

		bRec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if bRec.Code != http.StatusOK {
			t.Fatalf("branch messages = %d %s", bRec.Code, bRec.Body)
		}
		var bMap map[string]any
		if err := json.Unmarshal(bRec.Body.Bytes(), &bMap); err != nil {
			t.Fatal(err)
		}
		checkRows("branch", bMap["messages"].([]any))

		tRec := f.do("o1", http.MethodGet, "/trees/t1/messages", "")
		if tRec.Code != http.StatusOK {
			t.Fatalf("tree messages = %d %s", tRec.Code, tRec.Body)
		}
		var tMap map[string]any
		if err := json.Unmarshal(tRec.Body.Bytes(), &tMap); err != nil {
			t.Fatal(err)
		}
		branches := tMap["branches"].([]any)
		checkRows("tree", branches[0].(map[string]any)["messages"].([]any))
	})
}
