package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func serve(f *fake, as kernel.OwnerID, method, target, body string) *httptest.ResponseRecorder {
	d := f.deps(logicalclock.New(t0))
	h := http.NewServeMux()
	access := actapp.NewBranchAccess(fakeReadDB{}, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		return []actapp.SessionEntry{{Tree: q.Tree, Branch: q.Branch}}, nil
	}))
	Register(h, app.NewService(d.Bind, f), d, Config{Branches: access})
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if as != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: as}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStatus(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		as           kernel.OwnerID
		method, path string
		body         string
		want         int
	}{
		{"map without principal", "", "GET", "/trees/t/map", "", http.StatusUnauthorized},
		{"patch without principal", "", "PATCH", "/branches/r", `{"pinned":true}`, http.StatusUnauthorized},
		{"map", "o", "GET", "/trees/t/map", "", http.StatusOK},
		{"map of another owner", "x", "GET", "/trees/t/map", "", http.StatusNotFound},
		{"map of a missing tree", "o", "GET", "/trees/none/map", "", http.StatusNotFound},
		{"map of a malformed id", "o", "GET", "/trees/a:b/map", "", http.StatusBadRequest},
		{"history", "o", "GET", "/branches/c/history?limit=10", "", http.StatusOK},
		{"history of another owner", "x", "GET", "/branches/c/history", "", http.StatusNotFound},
		{"history of a missing branch", "o", "GET", "/branches/none/history", "", http.StatusNotFound},
		{"history before off the path", "o", "GET", "/branches/c/history?before=z:3", "", http.StatusBadRequest},
		{"history malformed before", "o", "GET", "/branches/c/history?before=c", "", http.StatusBadRequest},
		{"history limit too large", "o", "GET", "/branches/c/history?limit=501", "", http.StatusBadRequest},
		{"patch nothing", "o", "PATCH", "/branches/r", `{}`, http.StatusBadRequest},
		{"patch unknown field", "o", "PATCH", "/branches/r", `{"color":"red"}`, http.StatusBadRequest},
		{"patch empty title", "o", "PATCH", "/branches/r", `{"title":"  "}`, http.StatusBadRequest},
		{"patch unchanged", "o", "PATCH", "/branches/r", `{"title":"hello","pinned":false}`, http.StatusNoContent},
		{"patch missing branch", "o", "PATCH", "/branches/none", `{"pinned":true}`, http.StatusNotFound},
		{"patch of another owner", "x", "PATCH", "/branches/r", `{"pinned":true}`, http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			rec := serve(f, c.as, c.method, c.path, c.body)
			if rec.Code != c.want {
				t.Fatalf("status %d, want %d; body %s", rec.Code, c.want, rec.Body)
			}
			if c.want == http.StatusNoContent && f.saves != 0 {
				t.Errorf("%d meta saves for a no-op", f.saves)
			}
		})
	}
}

func TestTreeMapBody(t *testing.T) {
	t.Parallel()
	rec := serve(newFake(), "o", "GET", "/trees/t/map", "")
	var got treeMapJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Tree != "t" || got.Root != "r" || len(got.Branches) != 2 {
		t.Fatalf("map = %+v", got)
	}
	c, r := got.Branches[0], got.Branches[1]
	if c.ID != "c" || c.Parent != "r" || c.ForkAt == nil || *c.ForkAt != (refJSON{"r", 1}) || r.ForkAt != nil {
		t.Errorf("branches = %+v", got.Branches)
	}
	// Neither branch has a node of its own, so c does not grow from r's
	// tail and both are leaves.
	if len(got.Leaves) != 2 || got.Leaves[0] != "c" || got.Leaves[1] != "r" {
		t.Errorf("leaves = %v, want [c r]", got.Leaves)
	}
}

func TestHistoryBodyAtGenesis(t *testing.T) {
	t.Parallel()
	rec := serve(newFake(), "o", "GET", "/branches/c/history", "")
	if body := strings.TrimSpace(rec.Body.String()); body != `{"entries":[]}` {
		t.Fatalf("body = %s", body)
	}
}

func TestHistoryIncludesInstructionsHash(t *testing.T) {
	t.Parallel()
	f := newFake()
	encode := func(e wire.Entry) wire.RawEntry {
		t.Helper()
		raw, err := wire.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	f.logs = map[kernel.BranchID][]wire.RawEntry{
		"r": {
			encode(wire.Root{}),
			encode(wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}),
			encode(wire.Node{
				ID:   "e1",
				Role: wire.RoleInjection,
				ContextEpoch: &wire.ContextEpoch{
					Instructions:     "be helpful",
					InstructionsHash: "hash-epoch-1",
					Reason:           wire.EpochReasonInitial,
				},
			}),
			encode(wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "hello"}}}),
			encode(wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "more"}}}),
		},
	}
	rv := f.views["r"]
	rv.Head = 5
	rv.Path = domain.Path{{Branch: "r", UpTo: 5}}
	f.views["r"] = rv

	// Even with limit=1 (so page 1 only contains u2), history walks backwards to find e1's instructions_hash.
	rec := serve(f, "o", "GET", "/branches/r/history?limit=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got historyJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.InstructionsHash != "hash-epoch-1" {
		t.Fatalf("instructions_hash = %q, want %q", got.InstructionsHash, "hash-epoch-1")
	}
	if got.EpochHasMemory || strings.Contains(rec.Body.String(), `"epoch_has_memory"`) {
		t.Fatalf("memory-free epoch unexpectedly exposed epoch_has_memory: %s", rec.Body.String())
	}
	if len(got.Entries) != 1 || got.Next != "r:5" {
		t.Fatalf("page = (%d entries, next=%q), want (1 entry, next=r:5)", len(got.Entries), got.Next)
	}

	// An epoch carrying non-empty memory fragments exposes epoch_has_memory: true on page 1.
	f.logs["r"][2] = encode(wire.ContextEpochEntry{
		ContextEpoch: wire.ContextEpoch{
			Instructions:     "be helpful",
			InstructionsHash: "hash-epoch-1",
			MemoryFragments:  []string{"pinned memory"},
			Reason:           wire.EpochReasonInitial,
		},
	})
	recMem := serve(f, "o", "GET", "/branches/r/history?limit=1", "")
	if recMem.Code != http.StatusOK {
		t.Fatalf("memory history status = %d, body = %s", recMem.Code, recMem.Body.String())
	}
	var gotMem historyJSON
	if err := json.Unmarshal(recMem.Body.Bytes(), &gotMem); err != nil {
		t.Fatal(err)
	}
	if !gotMem.EpochHasMemory || gotMem.InstructionsHash != "hash-epoch-1" {
		t.Fatalf("memory history = (%q, epoch_has_memory=%v), want (hash-epoch-1, true)", gotMem.InstructionsHash, gotMem.EpochHasMemory)
	}

	// An orphan delta without any preceding ContextEpoch yields empty instructions_hash.
	orphan := "orphan"
	f.logs["c"] = []wire.RawEntry{
		encode(wire.Root{}),
		encode(wire.Node{
			ID:           "d_orphan",
			Role:         wire.RoleInjection,
			ContextDelta: &wire.ContextDelta{SetInstructions: &orphan, InstructionsHash: wire.InstructionsHash(orphan)},
		}),
	}
	cv := f.views["c"]
	cv.Head = 2
	cv.Path = domain.Path{{Branch: "c", UpTo: 2}}
	f.views["c"] = cv
	recOrphan := serve(f, "o", "GET", "/branches/c/history", "")
	if recOrphan.Code != http.StatusOK {
		t.Fatalf("orphan status = %d", recOrphan.Code)
	}
	var gotOrphan historyJSON
	if err := json.Unmarshal(recOrphan.Body.Bytes(), &gotOrphan); err != nil {
		t.Fatal(err)
	}
	if gotOrphan.InstructionsHash != "" {
		t.Fatalf("orphan delta InstructionsHash = %q, want empty", gotOrphan.InstructionsHash)
	}
}

// Page 1 of a branch's history resolves the instructions hash reading back
// only as far as the latest Epoch, doubling scan pages up to a fixed batch
// ceiling so both total reads and peak per-batch memory stay bounded however
// long the path. The hash is the one the Epoch and the Deltas after it give;
// a path with no Epoch has none.
func TestHistoryInstructionsHashReadsBackToTheEpoch(t *testing.T) {
	t.Parallel()
	encode := func(es ...wire.Entry) []wire.RawEntry {
		t.Helper()
		out := make([]wire.RawEntry, len(es))
		for i, e := range es {
			raw, err := wire.Encode(e)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = raw
		}
		return out
	}
	users := func(id string, n int) []wire.Entry {
		out := make([]wire.Entry, n)
		for i := range out {
			out[i] = wire.Node{ID: kernel.NodeID(fmt.Sprintf("%s%d", id, i)), Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "x"}}}
		}
		return out
	}
	epoch := wire.Node{ID: "e", Role: wire.RoleInjection,
		ContextEpoch: &wire.ContextEpoch{Instructions: "a", InstructionsHash: "hash-epoch", Reason: wire.EpochReasonInitial}}
	b := "b"
	delta := wire.Node{ID: "d", Role: wire.RoleInjection,
		ContextDelta: &wire.ContextDelta{SetInstructions: &b, InstructionsHash: "hash-delta"}}
	const limit, page, maxBatch = 10, 100, 800
	// back is the entries before the newest page down to the latest Epoch
	// (to the root when there is none); maxReads counts the newest page.
	for _, c := range []struct {
		name           string
		root, child    []wire.Entry
		want           string
		back, maxReads int
	}{
		{"no epoch on a long path", users("r", 5000), users("c", 150), "", 140 + 5000, 1 + 2 + 8},
		{"epoch just past the newest page of a long prefix", users("r", 250),
			slices.Concat(users("c", 4850), []wire.Entry{epoch}, users("c", 149)), "hash-epoch", 140, 1 + 2},
		{"epoch at the root's start", slices.Concat([]wire.Entry{epoch}, users("r", 250)), users("c", 150), "hash-epoch", 140 + 251, 1 + 2 + 2},
		{"delta after an older epoch", slices.Concat([]wire.Entry{epoch}, users("r", 250)),
			slices.Concat(users("c", 10), []wire.Entry{delta}, users("c", 140)), "hash-delta", 141 + 251, 1 + 2 + 2},
		{"orphan delta", users("r", 250), slices.Concat([]wire.Entry{delta}, users("c", 150)), "", 141 + 250, 1 + 2 + 2},
		{"epoch on the newest page", users("r", 250), slices.Concat(users("c", 145), []wire.Entry{epoch}, users("c", 5)), "hash-epoch", 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			f.logs = map[kernel.BranchID][]wire.RawEntry{
				"r": encode(slices.Concat([]wire.Entry{wire.Root{}}, c.root)...),
				"c": encode(slices.Concat([]wire.Entry{wire.Forked{Parent: "r", At: wire.NodeRef{Branch: "r", Seq: kernel.Seq(len(c.root) + 1)}}}, c.child)...),
			}
			cv := f.views["c"]
			cv.Head = kernel.Seq(len(c.child) + 1)
			cv.Path = domain.Path{{Branch: "r", UpTo: kernel.Seq(len(c.root) + 1)}, {Branch: "c", UpTo: cv.Head}}
			f.views["c"] = cv

			rec := serve(f, "o", "GET", fmt.Sprintf("/branches/c/history?limit=%d", limit), "")
			var got historyJSON
			if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
				t.Fatalf("status = %d %v, body = %s", rec.Code, err, rec.Body)
			}
			if got.InstructionsHash != c.want || len(got.Entries) != limit {
				t.Fatalf("instructions_hash = %q with %d entries, want %q with %d", got.InstructionsHash, len(got.Entries), c.want, limit)
			}
			if maxRows := limit + 2*c.back + page; f.readRows > maxRows {
				t.Errorf("%d rows read, want at most %d for an epoch %d entries back", f.readRows, maxRows, c.back)
			}
			if f.reads > c.maxReads {
				t.Errorf("%d range reads, want at most %d", f.reads, c.maxReads)
			}
			if f.maxBatch > maxBatch {
				t.Errorf("peak batch = %d rows, want at most %d", f.maxBatch, maxBatch)
			}
		})
	}
}

// Raw /branches/{id}/history exposes native context_epoch and context_delta
// kinds verbatim and resolves instructions_hash across native, legacy, and
// mixed paths (ignoring superseded legacy deltas and hashing empty
// instructions as sha256("")).
func TestHistoryNativeContextEntriesJSON(t *testing.T) {
	t.Parallel()
	encode := func(e wire.Entry) wire.RawEntry {
		t.Helper()
		raw, err := wire.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	empty := ""
	updated := "be brief"
	supersededInstr := "abandoned"
	f := newFake()
	f.logs = map[kernel.BranchID][]wire.RawEntry{
		"r": {
			encode(wire.Root{}),
			encode(wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}}),
			encode(wire.ContextEpochEntry{
				Text: "<system-reminder>\nenv\n</system-reminder>",
				ContextEpoch: wire.ContextEpoch{
					Instructions:     "be helpful",
					InstructionsHash: wire.InstructionsHash("be helpful"),
					Reason:           wire.EpochReasonInitial,
				},
			}),
			encode(wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ok"}}}),
			encode(wire.ContextDeltaEntry{
				Text: "<system-reminder>\ndelta\n</system-reminder>",
				ContextDelta: wire.ContextDelta{
					SetInstructions:  &updated,
					InstructionsHash: wire.InstructionsHash(updated),
				},
			}),
			encode(wire.Node{
				ID:         "d_sup",
				Role:       wire.RoleInjection,
				Superseded: true,
				ContextDelta: &wire.ContextDelta{
					SetInstructions:  &supersededInstr,
					InstructionsHash: wire.InstructionsHash(supersededInstr),
				},
			}),
		},
		"c": {
			encode(wire.Root{}),
			encode(wire.Node{
				ID:   "e_leg",
				Role: wire.RoleInjection,
				ContextEpoch: &wire.ContextEpoch{
					Instructions:     "legacy",
					InstructionsHash: wire.InstructionsHash("legacy"),
					Reason:           wire.EpochReasonInitial,
				},
			}),
			encode(wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					SetInstructions: &empty,
				},
			}),
		},
	}
	rv := f.views["r"]
	rv.Head = 6
	rv.Path = domain.Path{{Branch: "r", UpTo: 6}}
	f.views["r"] = rv

	rec := serve(f, "o", "GET", "/branches/r/history?limit=10", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Entries []struct {
			Ref  refJSON         `json:"ref"`
			Kind string          `json:"kind"`
			V    int             `json:"v"`
			Body json.RawMessage `json:"body"`
		} `json:"entries"`
		InstructionsHash string `json:"instructions_hash"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.InstructionsHash != wire.InstructionsHash(updated) {
		t.Fatalf("instructions_hash = %q, want %q", got.InstructionsHash, wire.InstructionsHash(updated))
	}
	if len(got.Entries) != 5 {
		t.Fatalf("entries = %d, want 5", len(got.Entries))
	}
	if got.Entries[1].Kind != wire.KindContextEpoch || got.Entries[1].V != 1 {
		t.Fatalf("epoch entry = %+v body=%s", got.Entries[1], got.Entries[1].Body)
	}
	var gotEp wire.ContextEpochEntry
	if err := json.Unmarshal(got.Entries[1].Body, &gotEp); err != nil || gotEp.Text != "<system-reminder>\nenv\n</system-reminder>" {
		t.Errorf("epoch body = %+v, err=%v", gotEp, err)
	}
	if got.Entries[3].Kind != wire.KindContextDelta || got.Entries[3].V != 1 {
		t.Fatalf("delta entry = %+v body=%s", got.Entries[3], got.Entries[3].Body)
	}
	var gotDelta wire.ContextDeltaEntry
	if err := json.Unmarshal(got.Entries[3].Body, &gotDelta); err != nil || gotDelta.SetInstructions == nil || *gotDelta.SetInstructions != updated {
		t.Errorf("delta body = %+v, err=%v", gotDelta, err)
	}

	// Mixed: legacy epoch + native delta setting explicit empty instructions
	// resolves to sha256("").
	cv := f.views["c"]
	cv.Head = 3
	cv.Path = domain.Path{{Branch: "c", UpTo: 3}}
	f.views["c"] = cv
	recMix := serve(f, "o", "GET", "/branches/c/history?limit=10", "")
	if recMix.Code != http.StatusOK {
		t.Fatalf("mixed status = %d, body = %s", recMix.Code, recMix.Body.String())
	}
	var gotMix historyJSON
	if err := json.Unmarshal(recMix.Body.Bytes(), &gotMix); err != nil {
		t.Fatal(err)
	}
	if gotMix.InstructionsHash != wire.InstructionsHash("") {
		t.Fatalf("mixed empty instructions_hash = %q, want %q", gotMix.InstructionsHash, wire.InstructionsHash(""))
	}
}

type fakeReadDB struct{ store.DB }

func (fakeReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return fn(ctx, nil)
}

// TestHiddenBranchReadEndpointsReturn404 verifies that all 5 conversation
// read endpoints refuse hidden branches/trees (absent from activity_entries)
// with 404 while keeping visible branches readable.
func TestHiddenBranchReadEndpointsReturn404(t *testing.T) {
	t.Parallel()
	f := newFake()
	genR, _ := domain.NewRootLog("o", "t", "r")
	genC, _ := domain.NewRootLog("o", "t", "c")
	rawR, err := wire.Encode(genR)
	if err != nil {
		t.Fatal(err)
	}
	rawC, err := wire.Encode(genC)
	if err != nil {
		t.Fatal(err)
	}
	f.logs = map[kernel.BranchID][]wire.RawEntry{"r": {rawR}, "c": {rawC}}
	// Add a separate hidden tree ("ht"/"hb") with no activity_entries row.
	_, hv := domain.NewRootLog("o", "ht", "hb")
	f.trees["ht"] = domain.NewTree("ht", "o", "hb", t0)
	f.views["hb"] = hv
	f.metas["hb"] = domain.MetaSnapshot{Branch: "hb", Kind: "user"}
	// Visible tree ("t", root "r") has an activity row; hidden tree ("ht") does not.
	entries := func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		if q.Owner != "o" {
			return nil, nil
		}
		if q.Branch != "" && q.Branch != "r" && q.Branch != "c" {
			return nil, nil
		}
		if q.Tree != "" && q.Tree != "t" {
			return nil, nil
		}
		return []actapp.SessionEntry{{Tree: "t", Branch: "r"}}, nil
	}
	access := actapp.NewBranchAccess(fakeReadDB{}, actapp.NewGetSessions(entries))
	d := f.deps(logicalclock.New(t0))
	h := http.NewServeMux()
	Register(h, app.NewService(d.Bind, f), d, Config{Branches: access})

	do := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o"}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Visible branch/tree succeeds.
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/branches/r/messages", ""},
		{"GET", "/trees/t/messages", ""},
		{"GET", "/branches/r/history?limit=10", ""},
		{"GET", "/trees/t/map", ""},
		{"POST", "/branches/r/attachments/resolve", `{"refs":["attachment:/n1/0"]}`},
	} {
		if rec := do(tc.method, tc.path, tc.body); rec.Code != http.StatusOK {
			t.Fatalf("visible %s %s = %d, want 200 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Hidden branch/tree returns 404 on every read endpoint.
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/branches/hb/messages", ""},
		{"GET", "/trees/ht/messages", ""},
		{"GET", "/branches/hb/history?limit=10", ""},
		{"GET", "/trees/ht/map", ""},
		{"POST", "/branches/hb/attachments/resolve", `{"refs":["attachment:/n1/0"]}`},
	} {
		if rec := do(tc.method, tc.path, tc.body); rec.Code != http.StatusNotFound {
			t.Fatalf("hidden %s %s = %d, want 404 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
