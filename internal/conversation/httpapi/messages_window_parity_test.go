package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type parityPart struct {
	T         string `json:"t"`
	Text      string `json:"text"`
	Key       string `json:"key"`
	FileID    string `json:"file_id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	Data      string `json:"data"`
	URL       string `json:"url"`
	Ref       string `json:"ref"`
	SourceRef string `json:"source_ref"`
	QuotedRef string `json:"quoted_ref"`
	OriginKey string `json:"origin_key"`
	CallID    string `json:"call_id"`
	Status    string `json:"status"`
	Args      string `json:"args"`
	Index     *int   `json:"idx"`
	Deleted   bool   `json:"deleted"`
}

type parityResolved struct {
	Key       string `json:"key"`
	FileID    string `json:"file_id"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	URL       string `json:"url"`
	Data      string `json:"data"`
	SourceRef string `json:"source_ref"`
	OriginKey string `json:"origin_key"`
	ExpiresIn *int   `json:"expires_in"`
	Deleted   bool   `json:"deleted"`
}

type parityNode struct {
	ID           kernel.NodeID      `json:"id"`
	Role         wire.Role          `json:"role"`
	Parts        []parityPart       `json:"parts"`
	Origin       wire.Origin        `json:"origin"`
	Incomplete   bool               `json:"incomplete"`
	Superseded   bool               `json:"superseded"`
	ClientID     string             `json:"client_id"`
	ContinuesRun bool               `json:"continues_run"`
	Usage        *wire.TokenUsage   `json:"usage"`
	FinishReason string             `json:"finish_reason"`
	ReasoningMs  int64              `json:"reasoning_ms"`
	Timing       wire.ContentTiming `json:"timing"`
	Display      json.RawMessage    `json:"display"`
	View         struct {
		UID      string                    `json:"uid"`
		Notice   bool                      `json:"notice"`
		InboxSeq int64                     `json:"inbox_seq"`
		Resolved map[string]parityResolved `json:"resolved_attachments"`
	} `json:"view"`
}

type parityRow struct {
	No           int64           `json:"no"`
	ParentNo     int64           `json:"parent_no"`
	BranchID     kernel.BranchID `json:"branch_id"`
	CreatedAt    string          `json:"created_at"`
	StartsBranch bool            `json:"starts_branch"`
	Siblings     *testSiblings   `json:"siblings"`
	Node         parityNode      `json:"node"`
}

type parityBranchResponse struct {
	UsageBefore *struct {
		BeforeNo        int64 `json:"before_no"`
		Input           int64 `json:"input"`
		Output          int64 `json:"output"`
		CacheRead       int64 `json:"cache_read"`
		GeneratedImages int   `json:"generated_images"`
		Rounds          int   `json:"rounds"`
	} `json:"usage_before"`
	BranchID         kernel.BranchID     `json:"branch_id"`
	TreeID           kernel.TreeID       `json:"tree_id"`
	Messages         []parityRow         `json:"messages"`
	More             bool                `json:"more"`
	ContextStart     *testContextStart   `json:"context_start"`
	InstructionsHash string              `json:"instructions_hash"`
	EpochHasMemory   bool                `json:"epoch_has_memory"`
	ContextNotices   []testContextNotice `json:"context_notices"`
}

// expectedNoticesForWindow computes the exact notices belonging to full.Messages[start:end]
// directly from the unpaged ground truth.
func expectedNoticesForWindow(full parityBranchResponse, start, end int) []testContextNotice {
	if start >= end && len(full.Messages) > 0 {
		return nil
	}
	var out []testContextNotice
	for _, n := range full.ContextNotices {
		if start > 0 && n.AfterNo < full.Messages[start].No {
			continue
		}
		if end < len(full.Messages) && n.AfterNo >= full.Messages[end].No {
			continue
		}
		out = append(out, n)
	}
	return out
}

// TestBranchMessagesWindowDifferentialParity proves that pure-SQL bounded
// pagination (ReadBranchWindow) produces 100% identical output to unpaged
// ReadBranchRows across forks, siblings, RoleInjection, RoleTool notice-anchor
// boundaries, Segment compaction outside the window, ContextEpoch/ContextDelta
// hash & memory flags, UsageBefore (including GeneratedImages and zero rounds),
// multi-hop cross-page attachment:/... & SourceRef chains with intermediate
// unfetched rows, internal file filtering, direct wire.BranchDelegate branches,
// empty pages, 404-deleted-before-403-foreign precedence, and parent-branch
// revocation propagation to child-branch messages and attachment downloads.
func TestBranchMessagesWindowDifferentialParity(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-par", "b-root")

		imgOrig := f.putImage("o1", "image/png", []byte("orig-png"))
		imgHop1 := f.putImage("o1", "image/jpeg", []byte("hop1-jpg"))
		imgHop2 := f.putImage("o1", "image/webp", []byte("hop2-webp"))
		fileKey := f.putImage("o1", "text/plain", []byte("internal-note"))

		epochHash := wire.InstructionsHash("base-sys")
		deltaHash := wire.InstructionsHash("updated-sys")
		deltaSet := "updated-sys"

		f.appendEntries("b-root",
			wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{
				Instructions:     "base-sys",
				InstructionsHash: epochHash,
				MemoryFragments:  []string{"remember me"},
				Reason:           wire.EpochReasonInitial,
			}},
			wire.Node{ID: "inj-1", Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "hidden injection"}}},
			wire.Node{
				ID: "u1", Role: wire.RoleUser, ClientID: "inbox:7",
				Display: json.RawMessage(`{"kind":"notice"}`),
				Parts: wire.Parts{
					wire.Text{Text: "hello"},
					wire.Image{Key: imgOrig, Mime: "image/png"},
					wire.File{Key: fileKey, Name: "internal.txt", Mime: "text/plain", Internal: true},
				},
			},
			wire.Node{
				ID:           "a1",
				Role:         wire.RoleAssistant,
				Origin:       wire.Origin{Run: "run-1"},
				FinishReason: "tool_calls",
				ReasoningMs:  123,
				Timing:       wire.ContentTiming{Body: wire.ContentSpan{Start: 1000, End: 1250}},
				Parts: wire.Parts{
					wire.Text{Text: "calling tool"},
					wire.ToolCall{CallID: "tc1", Name: "Read", Args: `{}`},
				},
				Usage: &wire.TokenUsage{Input: 100, Output: 25, CacheRead: 40, GeneratedImages: 1},
			},
			// Hop 1: t1/0 SourceRef -> u1/0
			wire.Node{
				ID:   "t1",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "tc1", Name: "Read", Status: wire.ToolOK, Content: "done"},
					wire.Image{Key: imgHop1, Mime: "image/jpeg", SourceRef: resourceuri.AttachmentRef{Node: "u1", Index: 0}},
				},
			},
			// Skill delta right after RoleTool t1: anchors to a1 (not t1!).
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					SetInstructions:  &deltaSet,
					InstructionsHash: deltaHash,
					SkillsAdded:      []wire.SkillSummary{{Name: "skill-after-tool"}},
				},
				Text: "<system-reminder>skill-after-tool</system-reminder>",
			},
			wire.Node{
				ID:           "a2",
				Role:         wire.RoleAssistant,
				ContinuesRun: true,
				FinishReason: "stop",
				Parts: wire.Parts{
					wire.Text{Text: "zero usage round"},
					// Hop 2: a2/0 SourceRef -> t1/0 (multi-hop chain a2 -> t1 -> u1!)
					wire.Image{Key: imgHop2, Mime: "image/webp", SourceRef: resourceuri.AttachmentRef{Node: "t1", Index: 0}},
				},
				Usage: &wire.TokenUsage{Input: 0, Output: 0, CacheRead: 10},
			},
		)

		// Fork user child & delegate child from a2, plus sibling on b-root.
		f.fork("o1", "b-root", "a2", "b-child", wire.BranchUser)
		f.fork("o1", "b-root", "a2", "b-del", wire.BranchDelegate)
		f.appendEntries("b-root",
			wire.Node{ID: "u-sib", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "sibling branch"}}},
		)

		// Child branch: turns + compaction outside final page + final assistant referencing
		// u1/0, t1/0, and a2/0 across intermediate rows!
		childCommitted := f.appendEntries("b-child",
			wire.Node{ID: "u2", Role: wire.RoleUser, ClientID: "c-u2", Parts: wire.Parts{wire.Text{Text: "child turn 1"}}},
			wire.Node{
				ID:    "a3",
				Role:  wire.RoleAssistant,
				Parts: wire.Parts{wire.Text{Text: "child reply 1"}},
				Usage: &wire.TokenUsage{Input: 50, Output: 10, CacheRead: 5},
			},
			wire.Node{ID: "u3", Role: wire.RoleUser, ClientID: "c-u3", Parts: wire.Parts{wire.Text{Text: "child turn 2"}}},
			wire.Node{
				ID:    "a4",
				Role:  wire.RoleAssistant,
				Parts: wire.Parts{wire.Text{Text: "see attachment:/u1/0, attachment:/t1/0, and attachment:/a2/0"}},
				Usage: &wire.TokenUsage{Input: 30, Output: 15, CacheRead: 0, GeneratedImages: 2},
			},
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{SkillsRemoved: []string{"old-skill"}},
				Text:         "<system-reminder>removed-old-skill</system-reminder>",
			},
		)
		f.appendEntries("b-child", wire.Segment{UpTo: childCommitted[0].Ref, Summary: "compacted-summary"})

		// Delegate branch with its own turns.
		f.appendEntries("b-del",
			wire.Node{ID: "du1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "delegate task"}}},
			wire.Node{ID: "da1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "delegate reply attachment:/u1/0"}}},
		)

		verifyBranchParity := func(branch kernel.BranchID, limits []int) {
			t.Helper()
			fullRec := f.do("o1", http.MethodGet, "/branches/"+string(branch)+"/messages", "")
			if fullRec.Code != http.StatusOK {
				t.Fatalf("%s full: %d %s", branch, fullRec.Code, fullRec.Body)
			}
			full := decodeBody[parityBranchResponse](t, fullRec)

			for _, limit := range limits {
				end := len(full.Messages)
				var before int64
				for step := 0; step < 30; step++ {
					q := fmt.Sprintf("?limit=%d", limit)
					if before > 0 {
						q += fmt.Sprintf("&before=%d", before)
					}
					rec := f.do("o1", http.MethodGet, "/branches/"+string(branch)+"/messages"+q, "")
					if rec.Code != http.StatusOK {
						t.Fatalf("%s limit=%d step=%d: %d %s", branch, limit, step, rec.Code, rec.Body)
					}
					page := decodeBody[parityBranchResponse](t, rec)

					// Independently compute expected slice [start:end], More, notices, UsageBefore.
					start := 0
					wantMore := false
					if limit > 0 && end > limit {
						start = end - limit
						wantMore = true
					}
					wantRows := full.Messages[start:end]
					if wantRows == nil {
						wantRows = []parityRow{}
					}
					if page.More != wantMore {
						t.Fatalf("%s limit=%d step=%d: More=%v, want %v", branch, limit, step, page.More, wantMore)
					}
					if !reflect.DeepEqual(page.Messages, wantRows) {
						t.Fatalf("%s limit=%d step=%d: messages mismatch\ngot:  %+v\nwant: %+v", branch, limit, step, page.Messages, wantRows)
					}
					wantNotices := expectedNoticesForWindow(full, start, end)
					if !reflect.DeepEqual(page.ContextNotices, wantNotices) {
						t.Fatalf("%s limit=%d step=%d: notices mismatch\ngot:  %+v\nwant: %+v", branch, limit, step, page.ContextNotices, wantNotices)
					}
					if page.TreeID != full.TreeID || page.BranchID != full.BranchID {
						t.Fatalf("%s limit=%d step=%d: ids mismatch", branch, limit, step)
					}
					if page.InstructionsHash != full.InstructionsHash || page.EpochHasMemory != full.EpochHasMemory {
						t.Fatalf("%s limit=%d step=%d: context state mismatch", branch, limit, step)
					}
					if !reflect.DeepEqual(page.ContextStart, full.ContextStart) {
						t.Fatalf("%s limit=%d step=%d: context_start %+v != %+v", branch, limit, step, page.ContextStart, full.ContextStart)
					}
					if step == 0 && wantMore {
						wantRounds := 0
						var wantIn, wantOut, wantCache int64
						var wantGen int
						for _, m := range full.Messages[:start] {
							if m.Node.Role == wire.RoleAssistant && m.Node.Usage != nil &&
								(m.Node.Usage.Input > 0 || m.Node.Usage.Output > 0 || m.Node.Usage.GeneratedImages > 0) {
								wantIn += max(0, m.Node.Usage.Input)
								wantOut += max(0, m.Node.Usage.Output)
								wantCache += max(0, m.Node.Usage.CacheRead)
								wantGen += max(0, m.Node.Usage.GeneratedImages)
								wantRounds++
							}
						}
						if wantRounds == 0 && page.UsageBefore != nil {
							t.Fatalf("%s limit=%d: expected nil usage_before, got %+v", branch, limit, page.UsageBefore)
						}
						if wantRounds > 0 {
							firstNo := wantRows[0].No
							if page.UsageBefore == nil || page.UsageBefore.BeforeNo != firstNo ||
								page.UsageBefore.Rounds != wantRounds || page.UsageBefore.Input != wantIn ||
								page.UsageBefore.Output != wantOut || page.UsageBefore.CacheRead != wantCache ||
								page.UsageBefore.GeneratedImages != wantGen {
								t.Fatalf("%s limit=%d: usage_before = %+v, want before=%d rounds=%d in=%d out=%d cache=%d gen=%d",
									branch, limit, page.UsageBefore, firstNo, wantRounds, wantIn, wantOut, wantCache, wantGen)
							}
						}
					} else if step > 0 && page.UsageBefore != nil {
						t.Fatalf("%s limit=%d step=%d: older page had non-nil usage_before", branch, limit, step)
					}
					if !wantMore {
						break
					}
					before = wantRows[0].No
					end = start
				}
			}
		}

		verifyBranchParity("b-child", []int{1, 2, 3, 5})
		verifyBranchParity("b-del", []int{1, 2, 4})

		// Independent ground-truth assertions on b-child (so shared regressions
		// in both unpaged and paged paths cannot pass parity silently).
		childFullRec := f.do("o1", http.MethodGet, "/branches/b-child/messages", "")
		childFull := decodeBody[parityBranchResponse](t, childFullRec)
		if childFull.InstructionsHash != deltaHash || !childFull.EpochHasMemory {
			t.Fatalf("b-child meta: hash=%q mem=%v, want (%q, true)", childFull.InstructionsHash, childFull.EpochHasMemory, deltaHash)
		}
		if childFull.ContextStart == nil || childFull.ContextStart.UID != "a3" || childFull.ContextStart.Summary != "compacted-summary" {
			t.Fatalf("b-child context_start = %+v, want uid=a3 summary=compacted-summary", childFull.ContextStart)
		}
		lastMsg := childFull.Messages[len(childFull.Messages)-1]
		if got := lastMsg.Node.View.Resolved["attachment:/u1/0"].OriginKey; got != "key:"+imgOrig {
			t.Fatalf("u1/0 origin_key = %q, want %q", got, "key:"+imgOrig)
		}
		if got := lastMsg.Node.View.Resolved["attachment:/t1/0"].OriginKey; got != "key:"+imgOrig {
			t.Fatalf("t1/0 origin_key = %q, want %q", got, "key:"+imgOrig)
		}
		if got := lastMsg.Node.View.Resolved["attachment:/a2/0"].OriginKey; got != "key:"+imgHop1 {
			t.Fatalf("a2/0 origin_key = %q, want %q", got, "key:"+imgHop1)
		}

		// Empty page (before=1) returns empty messages, more=false, usage_before=nil.
		emptyRec := f.do("o1", http.MethodGet, "/branches/b-child/messages?before=1&limit=2", "")
		if emptyRec.Code != http.StatusOK {
			t.Fatalf("empty page = %d %s", emptyRec.Code, emptyRec.Body)
		}
		emptyPage := decodeBody[parityBranchResponse](t, emptyRec)
		if len(emptyPage.Messages) != 0 || emptyPage.More || emptyPage.UsageBefore != nil {
			t.Fatalf("empty page = %+v", emptyPage)
		}

		// Zero-round prefix: branch with only user messages -> tail limit=1 has UsageBefore == nil.
		f.openTree("o1", "t-zero", "b-zero")
		f.appendEntries("b-zero",
			wire.Node{ID: "zu1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "u1"}}},
			wire.Node{ID: "zu2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "u2"}}},
		)
		zeroRec := f.do("o1", http.MethodGet, "/branches/b-zero/messages?limit=1", "")
		if zeroRec.Code != http.StatusOK {
			t.Fatalf("zero-round prefix = %d %s", zeroRec.Code, zeroRec.Body)
		}
		zeroPage := decodeBody[parityBranchResponse](t, zeroRec)
		if !zeroPage.More || zeroPage.UsageBefore != nil {
			t.Fatalf("zero-round prefix = %+v, want more=true usage_before=nil", zeroPage)
		}

		// Foreign branch returns 403 on paged request.
		if rec := f.do("o2", http.MethodGet, "/branches/b-child/messages?limit=2", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("foreign paged = %d, want 403", rec.Code)
		}
		// Deleted branch returns 404 BEFORE 403 even for a foreign owner on ?limit=2!
		f.deleteBranch("o1", "b-child")
		if rec := f.do("o2", http.MethodGet, "/branches/b-child/messages?limit=2", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("deleted branch foreign owner paged = %d, want 404 (before 403)", rec.Code)
		}
	})
}

// TestParentRevocationPropagatesToChildWindowAndDownload proves:
//  1. Revoking an attachment bound on parent branch b-parent causes forked
//     child branch b-child's paged GET /branches/b-child/messages?limit=2 to
//     mark both direct/resolved references deleted:true and clear inline Data.
//  2. GET /branches/b-child/attachments/content?ref=attachment:/n1/0 returns
//     410 Gone (even when Service.WithFiles is NOT wired separately and only
//     h.files.Refs() runs in attachmentContent!).
func TestParentRevocationPropagatesToChildWindowAndDownload(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() })
		clk := logicalclock.New(baseTime)
		hb := &hookBlobs{Store: lfs, clock: clk, failGet: map[string]error{}, failSign: map[string]error{}, getCount: map[string]int{}}
		fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
		keys := filesapp.NewKeys(db, fbind, hb, true, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, hb, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)
		reg := wire.NewRegistry()
		st := conversationdata.New(db, reg)
		// Deliberately wire svc WITHOUT WithFiles so httpapi.Register's
		// WithFilesIfUnset guarantees centralized revocation across forks and SourceRef chains.
		svc := app.NewService(st.Bind, st)
		deps := app.Deps{
			Tx:    db,
			Clock: clk,
			Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return svc.Bind(tx, noopFacts{}) },
		}
		mux := http.NewServeMux()
		httpapi.Register(mux, svc, deps, httpapi.Config{
			Files:    keys,
			Space:    space,
			Registry: reg,
			Branches: allowAllBranches(),
			Clock:    clk,
			Log:      slog.New(slog.DiscardHandler),
		})
		f := &convFixture{t: t, db: db, clock: clk, st: st, svc: svc, deps: deps, blobs: hb, keys: keys, reg: reg, h: mux}

		pngBytes := makePNGBytes(t)
		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "parent.png", MediaType: "image/png", Data: pngBytes,
		}, "parent-rev-1")
		if err != nil {
			t.Fatal(err)
		}
		hop1Meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "hop1.png", MediaType: "image/png", Data: pngBytes,
		}, "parent-rev-hop1")
		if err != nil {
			t.Fatal(err)
		}
		hop2Meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "hop2.png", MediaType: "image/png", Data: pngBytes,
		}, "parent-rev-hop2")
		if err != nil {
			t.Fatal(err)
		}
		// Open root b-parent and append n1 (root) + t1 (hop 1: SourceRef -> n1/0).
		f.openTree("o1", "t-rev", "b-parent")
		f.appendEntries("b-parent",
			wire.Node{
				ID: "n1", Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Image{Key: meta.Key, Mime: "image/png", Size: int64(len(pngBytes)), Data: "stale-inline-data"},
				},
			},
			wire.Node{
				ID: "t1", Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.Image{Key: hop1Meta.Key, Mime: "image/png", Size: int64(len(pngBytes)), SourceRef: resourceuri.AttachmentRef{Node: "n1", Index: 0}},
				},
			},
		)
		// Bind reference explicitly on b-parent (matching BindConversationUploadsInTx) and revoke it!
		revAt := clk.Now()
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return fbind.Rows(tx).InsertReferences([]filesdomain.FileReference{{
				Owner:     "o1",
				ObjectID:  meta.ID,
				FileID:    "f-parent-1",
				RefKind:   filesdomain.RefKindConvNode,
				RefScope:  "conv",
				BranchID:  "b-parent",
				NodeID:    "n1",
				RefID:     filesdomain.FormatConvRefID("b-parent", "n1", 0),
				CreatedAt: revAt,
				RevokedAt: &revAt,
			}})
		}); err != nil {
			t.Fatal(err)
		}

		// Fork child branch b-child from t1 and append a2 (hop 2: SourceRef -> t1/0 -> n1/0!)
		// plus a final assistant row referencing both attachment:/n1/0 and attachment:/a2/0.
		f.fork("o1", "b-parent", "t1", "b-child", wire.BranchUser)
		f.appendEntries("b-child",
			wire.Node{
				ID: "a2", Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Image{Key: hop2Meta.Key, Mime: "image/png", Size: int64(len(pngBytes)), Data: "stale-hop2-data", SourceRef: resourceuri.AttachmentRef{Node: "t1", Index: 0}},
				},
			},
			wire.Node{ID: "u-child", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "q"}}},
			wire.Node{ID: "a-child", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "check attachment:/n1/0 and multi-hop attachment:/a2/0"}}},
		)

		// 1. Child branch download AND save-attachment MUST return 410 Gone for BOTH root n1/0 AND
		// multi-hop scaled copy a2/0 (a2 -> t1 -> n1 on b-parent)!
		for _, ref := range []string{"attachment:/n1/0", "attachment:/a2/0"} {
			dl := f.do("o1", http.MethodGet, "/branches/b-child/attachments/content?ref="+url.QueryEscape(ref), "")
			if dl.Code != http.StatusGone {
				t.Fatalf("child download of parent-revoked %s = %d %s, want 410", ref, dl.Code, dl.Body.String())
			}
			saveBody := `{"branch_id":"b-child","ref":"` + ref + `","dest_path":"saved/revoked.png"}`
			sv := f.do("o1", http.MethodPost, "/cloud-space/save-attachment", saveBody)
			if sv.Code != http.StatusGone {
				t.Fatalf("child save-attachment of parent-revoked %s = %d %s, want 410", ref, sv.Code, sv.Body.String())
			}
		}

		// 2. Cross-page (?limit=1, where n1, t1, and a2 are ALL outside the window!):
		// a-child's resolved_attachments MUST mark BOTH n1/0 and multi-hop a2/0 deleted:true!
		tailRec := f.do("o1", http.MethodGet, "/branches/b-child/messages?limit=1", "")
		if tailRec.Code != http.StatusOK {
			t.Fatalf("cross-page child messages limit=1 = %d %s", tailRec.Code, tailRec.Body.String())
		}
		tailPage := decodeBody[parityBranchResponse](t, tailRec)
		if len(tailPage.Messages) != 1 || !tailPage.More {
			t.Fatalf("tailPage = %d msgs, more=%v; want 1, true", len(tailPage.Messages), tailPage.More)
		}
		for _, ref := range []string{"attachment:/n1/0", "attachment:/a2/0"} {
			resAtt, ok := tailPage.Messages[0].Node.View.Resolved[ref]
			if !ok || !resAtt.Deleted || resAtt.Data != "" || resAtt.URL != "" {
				t.Fatalf("cross-page limit=1 resolved %s = %+v (ok=%v), want deleted=true data=\"\" url=\"\"", ref, resAtt, ok)
			}
		}

		// 3. Full paged window (?limit=5) MUST mark n1's image, multi-hop a2's image
		// (clearing inline Data!), and a-child's resolved_attachments as deleted:true!
		msgRec := f.do("o1", http.MethodGet, "/branches/b-child/messages?limit=5", "")
		if msgRec.Code != http.StatusOK {
			t.Fatalf("paged child messages = %d %s", msgRec.Code, msgRec.Body.String())
		}
		page := decodeBody[parityBranchResponse](t, msgRec)
		if len(page.Messages) != 5 {
			t.Fatalf("len(messages) = %d, want 5", len(page.Messages))
		}
		n1Part := page.Messages[0].Node.Parts[0]
		if !n1Part.Deleted || n1Part.Data != "" || n1Part.URL != "" {
			t.Fatalf("revoked parent image on child page = %+v, want deleted=true data=\"\" url=\"\"", n1Part)
		}
		a2Part := page.Messages[2].Node.Parts[0]
		if !a2Part.Deleted || a2Part.Data != "" || a2Part.URL != "" {
			t.Fatalf("multi-hop scaled copy image on child page = %+v, want deleted=true data=\"\" url=\"\"", a2Part)
		}
		resAtt, ok := page.Messages[4].Node.View.Resolved["attachment:/n1/0"]
		if !ok || !resAtt.Deleted || resAtt.Data != "" || resAtt.URL != "" {
			t.Fatalf("resolved parent-revoked attachment on child page = %+v (ok=%v), want deleted=true data=\"\" url=\"\"", resAtt, ok)
		}
	})
}

type failingRefsStore struct {
	filesapp.Store
	err error
}

func (s failingRefsStore) ReferencesByRefIDs(kernel.OwnerID, []string) ([]filesdomain.FileReference, error) {
	return nil, s.err
}

// TestBranchMessagesBatchCheckFailsClosedOnDBError proves that a storage error
// during batched revocation checks fails the HTTP response (500) rather than
// silently treating attachments as non-deleted.
func TestBranchMessagesBatchCheckFailsClosedOnDBError(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() })
		clk := logicalclock.New(baseTime)
		hb := &hookBlobs{Store: lfs, clock: clk, failGet: map[string]error{}, failSign: map[string]error{}, getCount: map[string]int{}}
		fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		failBind := filesapp.Binder{
			Rows: func(h store.Snapshot) filesapp.Store {
				return failingRefsStore{Store: filesdata.Bind(h), err: errors.New("db unavailable")}
			},
			Work: noopReclaims{},
		}
		keys := filesapp.NewKeys(db, failBind, hb, true, clk, fcfg)
		reg := wire.NewRegistry()
		st := conversationdata.New(db, reg)
		svc := app.NewService(st.Bind, st)
		deps := app.Deps{
			Tx:    db,
			Clock: clk,
			Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return svc.Bind(tx, noopFacts{}) },
		}
		mux := http.NewServeMux()
		httpapi.Register(mux, svc, deps, httpapi.Config{
			Files:    keys,
			Registry: reg,
			Branches: allowAllBranches(),
			Clock:    clk,
			Log:      slog.New(slog.DiscardHandler),
		})
		f := &convFixture{t: t, db: db, clock: clk, st: st, svc: svc, deps: deps, blobs: hb, keys: keys, reg: reg, h: mux}
		f.openTree("o1", "t-fail", "b-fail")
		f.appendEntries("b-fail", wire.Node{
			ID: "u1", Role: wire.RoleUser,
			Parts: wire.Parts{wire.Image{Key: "u/o1/some-img", Mime: "image/png"}},
		})
		rec := f.do("o1", http.MethodGet, "/branches/b-fail/messages?limit=2", "")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("batch CheckRefsDeleted DB error = %d %s, want 500 (fail closed)", rec.Code, rec.Body.String())
		}
	})
}
