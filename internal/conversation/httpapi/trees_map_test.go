package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

type testMapTool struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	HasImages bool   `json:"has_images"`
}

type testMapNode struct {
	No           int64              `json:"no"`
	ParentNo     int64              `json:"parent_no"`
	AnchorNo     int64              `json:"anchor_no"`
	BranchID     string             `json:"branch_id"`
	CreatedAt    string             `json:"created_at"`
	StartsBranch bool               `json:"starts_branch"`
	HasSiblings  bool               `json:"has_siblings"`
	UID          string             `json:"uid"`
	Notice       bool               `json:"notice"`
	Role         string             `json:"role"`
	Preview      string             `json:"preview"`
	Truncated    bool               `json:"truncated"`
	HasText      bool               `json:"has_text"`
	HasImages    bool               `json:"has_images"`
	HasReasoning bool               `json:"has_reasoning"`
	Origin       wire.Origin        `json:"origin"`
	Incomplete   bool               `json:"incomplete"`
	Superseded   bool               `json:"superseded"`
	ContinuesRun bool               `json:"continues_run"`
	Timing       wire.ContentTiming `json:"timing"`
	Tools        []testMapTool      `json:"tools"`
}

type testTreeMapNodesResp struct {
	Tree     string        `json:"tree"`
	Root     string        `json:"root"`
	Branches []any         `json:"branches"`
	Leaves   []string      `json:"leaves"`
	Nodes    []testMapNode `json:"nodes"`
}

func TestTreeMapViewNodesProjectionAndZeroBlobIO(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, false, 100)
		f.openTree("o1", "t-empty", "b-empty")

		// Bare /map keeps legacy shape without nodes.
		bare := f.do("o1", http.MethodGet, "/trees/t-empty/map", "")
		if bare.Code != http.StatusOK || strings.Contains(bare.Body.String(), `"nodes"`) {
			t.Fatalf("bare map = %d %s", bare.Code, bare.Body)
		}

		// Unknown or repeated view params are 400 with canonical bad_request code.
		for _, path := range []string{
			"/trees/t-empty/map?view=bogus",
			"/trees/t-empty/map?view=nodes&view=bogus",
			"/trees/t-empty/map?view=&view=bogus",
		} {
			badView := f.do("o1", http.MethodGet, path, "")
			if badView.Code != http.StatusBadRequest {
				t.Fatalf("%s = %d %s, want 400", path, badView.Code, badView.Body)
			}
			badErr := decodeBody[httpkit.ErrorBody](t, badView)
			if badErr.Code != "bad_request" {
				t.Fatalf("%s error = %+v, want bad_request", path, badErr)
			}
		}

		// Empty tree with ?view=nodes emits explicit "nodes":[].
		emptyNodes := f.do("o1", http.MethodGet, "/trees/t-empty/map?view=nodes", "")
		if emptyNodes.Code != http.StatusOK || !strings.Contains(emptyNodes.Body.String(), `"nodes":[]`) {
			t.Fatalf("empty view=nodes = %d %s", emptyNodes.Code, emptyNodes.Body)
		}

		f.openTree("o1", "t1", "b1")
		imgKey := f.putImage("o1", "image/png", []byte("png-data"))
		toolImgKey := f.putImage("o1", "image/png", []byte("tool-png"))
		longWhitespaceThenText := strings.Repeat(" ", 420) + "实际内容" + strings.Repeat("字", 20)

		f.appendEntries("b1",
			wire.Node{
				ID:       "u1",
				Role:     wire.RoleUser,
				ClientID: "client-u1",
				Parts: wire.Parts{
					wire.Text{Text: "question"},
					wire.Image{Key: imgKey, Mime: "image/png"},
				},
			},
			wire.Node{
				ID:     "a1",
				Role:   wire.RoleAssistant,
				Origin: wire.Origin{Run: "r1", Model: "sonnet", Mode: wire.ModeAgent},
				Parts: wire.Parts{
					wire.Reasoning{Text: "deep thought", Signature: "sig"},
					wire.ToolCall{CallID: "c1", Name: "Read", Args: `{"path":"/huge/arg"}`},
					wire.ToolCall{CallID: "c2", Name: "Bash", Args: `{"cmd":"fail"}`},
				},
			},
			wire.Node{
				ID:   "tr1",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: strings.Repeat("x", 5000)},
					wire.Image{Key: toolImgKey, Mime: "image/png"},
				},
			},
			wire.Node{
				ID:   "tr2",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c2", Name: "Bash", Status: wire.ToolError, Content: "exit 1"},
				},
			},
			wire.Node{
				ID:   "a2",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.Text{Text: longWhitespaceThenText},
				},
			},
		)

		// Fork sibling branch after tr2 to test branch-ID lookup and reparenting past tool rows.
		f.fork("o1", "b1", "tr2", "b2", wire.BranchUser)
		f.appendEntries("b2",
			wire.Node{
				ID:   "a3",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.Text{Text: "branch two answer"},
				},
			},
		)

		getsBefore := f.blobs.gets(imgKey) + f.blobs.gets(toolImgKey)
		signsBefore := f.blobs.totalSigns()
		f.blobs.failGet[imgKey] = errors.New("map view must not read blobs")
		f.blobs.failGet[toolImgKey] = errors.New("map view must not read blobs")
		f.blobs.failSign[imgKey] = errors.New("map view must not sign URLs")
		f.blobs.failSign[toolImgKey] = errors.New("map view must not sign URLs")

		byTree := f.do("o1", http.MethodGet, "/trees/t1/map?view=nodes", "")
		byBranch := f.do("o1", http.MethodGet, "/trees/b2/map?view=nodes", "")
		if byTree.Code != http.StatusOK || byBranch.Code != http.StatusOK {
			t.Fatalf("byTree=%d %s byBranch=%d %s", byTree.Code, byTree.Body, byBranch.Code, byBranch.Body)
		}
		if byTree.Body.String() != byBranch.Body.String() {
			t.Fatalf("tree vs branch view=nodes differed:\ntree:   %s\nbranch: %s", byTree.Body, byBranch.Body)
		}

		// Zero blob reads and zero URL signing calls for image previews.
		if got := f.blobs.gets(imgKey) + f.blobs.gets(toolImgKey); got != getsBefore {
			t.Fatalf("blob reads = %d, want 0", got-getsBefore)
		}
		if got := f.blobs.totalSigns(); got != signsBefore {
			t.Fatalf("url signs = %d, want 0", got-signsBefore)
		}
		// Registering with Files=nil proves zero CheckRefLive / files.Keys I/O as well.
		noFilesMux := http.NewServeMux()
		httpapi.Register(noFilesMux, f.svc, f.deps, httpapi.Config{
			Branches: allowAllBranches(),
			Clock:    f.clock,
			Log:      slog.New(slog.DiscardHandler),
		})
		noFilesReq := httptest.NewRequest(http.MethodGet, "/trees/t1/map?view=nodes", nil)
		noFilesReq = noFilesReq.WithContext(identity.WithPrincipal(noFilesReq.Context(), kernel.Principal{Owner: "o1"}))
		noFilesRec := httptest.NewRecorder()
		noFilesMux.ServeHTTP(noFilesRec, noFilesReq)
		if noFilesRec.Code != http.StatusOK || noFilesRec.Body.String() != byTree.Body.String() {
			t.Fatalf("nil-files view=nodes = %d %s", noFilesRec.Code, noFilesRec.Body)
		}

		// Foreign owner stays 404 for both tree and branch IDs.
		if rec := f.do("o2", http.MethodGet, "/trees/t1/map?view=nodes", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("foreign tree = %d, want 404", rec.Code)
		}
		if rec := f.do("o2", http.MethodGet, "/trees/b2/map?view=nodes", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("foreign branch = %d, want 404", rec.Code)
		}

		got := decodeBody[testTreeMapNodesResp](t, byTree)
		if got.Tree != "t1" || got.Root != "b1" || len(got.Branches) != 2 {
			t.Fatalf("header = %+v", got)
		}
		// 6 total visible rows minus 2 folded tool rows = 4 map nodes: u1, a1, a2, a3.
		if len(got.Nodes) != 4 {
			t.Fatalf("nodes = %d (%+v), want 4", len(got.Nodes), got.Nodes)
		}

		u1, a1, a2, a3 := got.Nodes[0], got.Nodes[1], got.Nodes[2], got.Nodes[3]
		if u1.Role != "user" || u1.UID != "client-u1" || u1.Preview != "question" || !u1.HasText || !u1.HasImages || u1.Truncated {
			t.Fatalf("u1 = %+v", u1)
		}
		if a1.Role != "assistant" || a1.ParentNo != u1.No || a1.UID != "a1" || !a1.HasReasoning || a1.HasText {
			t.Fatalf("a1 = %+v", a1)
		}
		if a1.AnchorNo <= a1.No {
			t.Fatalf("a1.AnchorNo = %d, want > %d (trailing tool row)", a1.AnchorNo, a1.No)
		}
		if len(a1.Tools) != 2 ||
			a1.Tools[0] != (testMapTool{ID: "c1", Name: "Read", HasImages: true}) ||
			a1.Tools[1] != (testMapTool{ID: "c2", Name: "Bash", Status: "error"}) {
			t.Fatalf("a1.Tools = %+v", a1.Tools)
		}
		// a2 and a3 both reparent cleanly from folded tr2 onto a1!
		if a2.ParentNo != a1.No || a3.ParentNo != a1.No || !a2.HasSiblings || !a3.HasSiblings || a3.BranchID != "b2" {
			t.Fatalf("reparented children: a2=%+v a3=%+v", a2, a3)
		}
		// Leading whitespace (>400 runes) still reports HasText=true and truncates cleanly on UTF-8 runes.
		if !a2.Truncated || !a2.HasText || utf8.RuneCountInString(a2.Preview) != 400 || !utf8.ValidString(a2.Preview) {
			t.Fatalf("a2 truncation = truncated=%v has_text=%v runes=%d", a2.Truncated, a2.HasText, utf8.RuneCountInString(a2.Preview))
		}
		// Ensure heavy payloads (tool args, tool result text, reasoning text) are absent from JSON.
		raw := byTree.Body.String()
		for _, leaked := range []string{"/huge/arg", "deep thought", strings.Repeat("x", 50)} {
			if strings.Contains(raw, leaked) {
				t.Errorf("view=nodes leaked %q in body", leaked)
			}
		}

		// Verify peer session_message text extraction and notice flag.
		f.appendEntries("b1", wire.Node{
			ID:       "peer1",
			Role:     wire.RoleUser,
			ClientID: "inbox_1",
			Display:  json.RawMessage(`{"session_message":{"from_session_id":"other","message":"hello from peer"}}`),
			Parts:    wire.Parts{wire.Text{Text: "<wrapped>raw</wrapped>"}},
		})
		recPeer := f.do("o1", http.MethodGet, "/trees/t1/map?view=nodes", "")
		gotPeer := decodeBody[testTreeMapNodesResp](t, recPeer)
		last := gotPeer.Nodes[len(gotPeer.Nodes)-1]
		if last.Preview != "hello from peer" || !last.HasText || last.Notice {
			t.Fatalf("peer node = %+v", last)
		}

		// Deleted branch returns HTTP 404 via /trees/{deletedBranch}/map?view=nodes.
		f.inTx(func(r app.Repos) error {
			site, err := app.LockDeleteIn(context.Background(), r, "o1", "b2")
			if err != nil {
				return err
			}
			_, err = app.DeleteBranchIn(context.Background(), r, site, nil, f.clock.Now())
			return err
		})
		if delRec := f.do("o1", http.MethodGet, "/trees/b2/map?view=nodes", ""); delRec.Code != http.StatusNotFound {
			t.Fatalf("deleted branch = %d %s, want 404", delRec.Code, delRec.Body)
		}
	})
}

func TestTreeMapViewNodesEdgeCases(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, false, 100)
		f.openTree("o1", "t-edge", "b1")
		utf8Long := strings.Repeat("界", 405)

		f.appendEntries("b1",
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "\uFEFF  \uFEFF"}}},
			// Consecutive injections before a fork point.
			wire.Node{ID: "inj1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "hidden 1"}}},
			wire.Node{ID: "inj2", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "hidden 2"}}},
			wire.Node{
				ID:   "a1",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.Text{Text: utf8Long},
					wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`},
				},
			},
		)

		// Fork a sibling branch at inj2 whose own first two rows are consecutive RoleInjection
		// nodes before a visible assistant node, and interleave tool results across b1 and b2
		// so global row numbers interleave while ParentNo chains stay distinct.
		f.fork("o1", "b1", "inj2", "b2", wire.BranchUser)
		f.appendEntries("b2",
			wire.Node{ID: "inj-b2-1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "h1"}}},
			wire.Node{ID: "inj-b2-2", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "h2"}}},
			wire.Node{
				ID:   "a2",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.ToolCall{CallID: "c2", Name: "Bash", Args: `{}`},
				},
			},
		)
		// Interleave tool results across the two branches: tr-b1 is appended after a2, then tr-b2 after tr-b1.
		f.appendEntries("b1",
			wire.Node{
				ID:   "tr-b1",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
				},
			},
		)
		f.appendEntries("b2",
			wire.Node{
				ID:   "tr-b2",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c2", Name: "Bash", Status: wire.ToolError, Content: "err"},
				},
			},
		)

		rec := f.do("o1", http.MethodGet, "/trees/t-edge/map?view=nodes", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d %s", rec.Code, rec.Body)
		}
		got := decodeBody[testTreeMapNodesResp](t, rec)
		// Visible projected nodes: u1, a1, a2 (all injections & tool rows skipped/folded).
		if len(got.Nodes) != 3 {
			t.Fatalf("nodes = %d (%+v), want 3", len(got.Nodes), got.Nodes)
		}
		u1, a1, a2 := got.Nodes[0], got.Nodes[1], got.Nodes[2]

		// u1: BOM-only text has HasText=false.
		if u1.HasText {
			t.Errorf("u1 BOM-only text reported HasText=true: %+v", u1)
		}
		// JS String.prototype.trim() does NOT strip U+0085 (NEL), so has_text must be true.
		f.appendEntries("b1", wire.Node{ID: "nel1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "\u0085"}}})
		nelRec := f.do("o1", http.MethodGet, "/trees/t-edge/map?view=nodes", "")
		nelGot := decodeBody[testTreeMapNodesResp](t, nelRec)
		if last := nelGot.Nodes[len(nelGot.Nodes)-1]; !last.HasText {
			t.Errorf("U+0085 text reported HasText=false: %+v", last)
		}
		// a1: multi-byte UTF-8 400-rune truncation; AnchorNo reflects its own interleaved tr-b1 (NOT tr-b2).
		if !a1.Truncated || !a1.HasText || utf8.RuneCountInString(a1.Preview) != 400 || !utf8.ValidString(a1.Preview) {
			t.Errorf("a1 UTF-8 truncation = truncated=%v has_text=%v runes=%d", a1.Truncated, a1.HasText, utf8.RuneCountInString(a1.Preview))
		}
		if a1.AnchorNo <= a2.No || a1.AnchorNo >= a2.AnchorNo {
			t.Errorf("interleaved anchors wrong: a1=(no=%d anchor=%d) a2=(no=%d anchor=%d)", a1.No, a1.AnchorNo, a2.No, a2.AnchorNo)
		}
		if len(a1.Tools) != 1 || a1.Tools[0].Status != "" || len(a2.Tools) != 1 || a2.Tools[0].Status != "error" {
			t.Errorf("tool statuses across interleaved branches wrong: a1=%+v a2=%+v", a1.Tools, a2.Tools)
		}

		// a1 and a2 both reparent to u1 across skipped injections; both start diverging branches and are siblings.
		if a1.ParentNo != u1.No || a2.ParentNo != u1.No {
			t.Errorf("parents: a1=%d a2=%d, want %d", a1.ParentNo, a2.ParentNo, u1.No)
		}
		if u1.StartsBranch || !a1.StartsBranch || !a2.StartsBranch {
			t.Errorf("starts_branch: u1=%v a1=%v a2=%v, want false/true/true", u1.StartsBranch, a1.StartsBranch, a2.StartsBranch)
		}
		if u1.HasSiblings || !a1.HasSiblings || !a2.HasSiblings {
			t.Errorf("has_siblings: u1=%v a1=%v a2=%v, want false/true/true", u1.HasSiblings, a1.HasSiblings, a2.HasSiblings)
		}
	})
}
