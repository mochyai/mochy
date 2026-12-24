package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestItemViewFields(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 10, 29, 8, 30, 0, 0, time.UTC)
	updated := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	stopAt := time.Date(2026, 10, 30, 11, 59, 0, 0, time.UTC)
	stop := &wire.RunStop{Kind: "rate_limited", Channel: "primary", ProviderID: "p1", Error: "429", At: stopAt}

	it := domain.ListItem{
		Entry: domain.Entry{
			Tree:           "t1",
			Branch:         "b1",
			Origin:         domain.OriginUser,
			Title:          "Deploy",
			CreatedAt:      created,
			LastActivityAt: updated,
			ActiveRunID:    "r2",
			LastEndedSeq:   1,
		},
		Unread: true,
		Responders: []domain.Responder{
			{Mode: "chat", Model: "m1", Upstream: "model-alpha", Agent: "a1"},
			{Mode: "agent", Model: "m2"},
		},
		ActiveRun: &domain.RunView{Run: "r2", ClientRun: "c2", Status: domain.RunRunning},
		LatestRun: &domain.RunView{Run: "r1", ClientRun: "c1", Status: domain.RunFailed, FinalNo: 7, Stop: stop},
		UnreadRuns: []domain.RunView{
			{Run: "r1", ClientRun: "c1", Status: domain.RunFailed, FinalNo: 7, Stop: stop},
		},
	}

	raw, err := json.Marshal(ItemView(it))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["created_at"] != "2026-10-29T08:30:00Z" {
		t.Fatalf("created_at = %v", got["created_at"])
	}
	if got["updated_at"] != "2026-10-30T12:00:00Z" {
		t.Fatalf("updated_at = %v", got["updated_at"])
	}
	if _, hasOrigin := got["origin"]; hasOrigin {
		t.Fatalf("user branch without spawn should omit origin: %s", raw)
	}

	responders := got["responders"].([]any)
	r0 := responders[0].(map[string]any)
	if r0["upstream"] != "model-alpha" || r0["model"] != "m1" || r0["agent_id"] != "a1" {
		t.Fatalf("responder[0] = %v", r0)
	}
	r1 := responders[1].(map[string]any)
	if _, hasUpstream := r1["upstream"]; hasUpstream {
		t.Fatalf("responder[1] should omit empty upstream: %v", r1)
	}

	active := got["active_run"].(map[string]any)
	if active["run_id"] != "c2" || active["final_message_id"] != float64(0) {
		t.Fatalf("active_run = %v", active)
	}
	if _, hasStop := active["stop"]; hasStop {
		t.Fatalf("active_run should omit nil stop: %v", active)
	}
	if strings.Contains(string(raw), `"exec_id"`) {
		t.Fatalf("run JSON must not carry exec_id: %s", raw)
	}

	latest := got["latest_run"].(map[string]any)
	if latest["final_message_id"] != float64(7) {
		t.Fatalf("latest_run final_message_id = %v", latest["final_message_id"])
	}
	gotStop := latest["stop"].(map[string]any)
	if gotStop["kind"] != "rate_limited" || gotStop["channel"] != "primary" || gotStop["provider_id"] != "p1" {
		t.Fatalf("latest_run stop = %v", gotStop)
	}

	unread := got["unread_runs"].([]any)[0].(map[string]any)
	if unread["final_message_id"] != float64(7) || unread["stop"] == nil {
		t.Fatalf("unread_runs[0] = %v", unread)
	}
}

func TestItemViewDelegationOriginWithoutSpawn(t *testing.T) {
	t.Parallel()
	bare := domain.ListItem{
		Entry: domain.Entry{
			Tree:   "t1",
			Branch: "sub1",
			Origin: domain.OriginDelegation,
		},
	}
	raw, err := json.Marshal(ItemView(bare))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Origin *OriginJSON `json:"origin"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Origin == nil || got.Origin.Kind != string(domain.OriginDelegation) {
		t.Fatalf("origin = %+v, raw = %s", got.Origin, raw)
	}

	withSpawn := domain.ListItem{
		Entry: domain.Entry{
			Tree:   "t1",
			Branch: "sub2",
			Origin: domain.OriginDelegation,
			Spawn: &domain.Spawn{
				ParentTree:   "t1",
				ParentBranch: "main",
				RootTree:     "t1",
				Depth:        1,
				ToolCall:     "call_1",
				AgentID:      "explorer",
				AgentName:    "Explorer",
				Task:         "Inspect routes",
			},
		},
	}
	v := ItemView(withSpawn)
	if v.Origin == nil || v.Origin.Kind != string(domain.OriginDelegation) ||
		v.Origin.ParentBranch != "main" || v.Origin.Task != "Inspect routes" {
		t.Fatalf("spawn origin = %+v", v.Origin)
	}
}

func TestCursorRoundTripAndMalformed(t *testing.T) {
	t.Parallel()
	if got, err := EncodeCursor(nil); got != "" || err != nil {
		t.Fatalf("EncodeCursor(nil) = %q, %v; want empty", got, err)
	}
	cases := []domain.TreeCursor{
		{Pinned: true, LastActivityAt: time.Date(2026, 10, 30, 12, 0, 0, 123456789, time.UTC), Tree: "t-pin"},
		{Pinned: false, LastActivityAt: time.Time{}, Tree: "t-zero"},
	}
	for _, want := range cases {
		enc, err := EncodeCursor(&want)
		if err != nil || enc == "" || strings.ContainsAny(enc, "+/=") {
			t.Fatalf("cursor %q (%v) is not URL-safe raw base64", enc, err)
		}
		got, err := ParseCursor(enc)
		if err != nil {
			t.Fatalf("ParseCursor(%q): %v", enc, err)
		}
		if got.Pinned != want.Pinned || !got.LastActivityAt.Equal(want.LastActivityAt) || got.Tree != want.Tree {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	for _, bad := range []string{
		"",
		"!!!not-base64!!!",
		"bm90IGpzb24",                 // "not json"
		"e30",                         // {}
		"eyJwIjpmYWxzZSwidCI6InQxIn0", // missing a
		"eyJhIjoiMjAyNi0xMC0zMFQxMjowMDowMFoiLCJ0IjoidDEifQ",                      // missing p
		"eyJwIjpmYWxzZSwiYSI6IjIwMjYtMTAtMzBUMTI6MDA6MDBaIiwidCI6IiJ9",            // empty t
		"eyJwIjpmYWxzZSwiYSI6IjIwMjYtMTAtMzBUMTI6MDA6MDBaIiwidCI6InQxIiwieCI6MX0", // unknown field
		"eyJwIjpmYWxzZSwiYSI6IjIwMjYtMTAtMzBUMTI6MDA6MDBaIiwidCI6InQxIn17fQ",      // trailing data
		"eyJwIjpmYWxzZSwiYSI6IjIwMjYtMTAtMzBUMTI6MDA6MDBaIiwidCI6InQxIn1d",        // trailing ]
		"eyJwIjpmYWxzZSwiYSI6IjIwMjYtMTAtMzBUMTI6MDA6MDBaIiwidCI6InQgMSJ9",        // t is not an id
	} {
		if _, err := ParseCursor(bad); !errors.Is(err, kernel.ErrInvalidPageCursor) {
			t.Errorf("ParseCursor(%q) err = %v, want ErrInvalidPageCursor", bad, err)
		}
	}
}

// A next_cursor an earlier server minted, from the JSON
// {"p":true,"a":"2026-10-30T12:00:00.123456789Z","t":"t-pin"}: during a
// rolling deploy servers of both versions read each other's tokens.
func TestCursorKeepsTheTokenEarlierServersMinted(t *testing.T) {
	t.Parallel()
	const golden = "eyJwIjp0cnVlLCJhIjoiMjAyNi0xMC0zMFQxMjowMDowMC4xMjM0NTY3ODlaIiwidCI6InQtcGluIn0"
	at := time.Date(2026, 10, 30, 20, 0, 0, 123456789, time.FixedZone("UTC+8", 8*3600))
	want := domain.TreeCursor{Pinned: true, LastActivityAt: at, Tree: "t-pin"}
	if got, err := EncodeCursor(&want); got != golden || err != nil {
		t.Fatalf("EncodeCursor = %q, %v; want %q", got, err, golden)
	}
	got, err := ParseCursor(golden)
	if err != nil || got.Pinned != want.Pinned || !got.LastActivityAt.Equal(at) || got.Tree != want.Tree {
		t.Fatalf("ParseCursor(golden) = %+v, %v; want %+v", got, err, want)
	}
}

func TestSnapshotViewUnchangedAndEmptyBranches(t *testing.T) {
	t.Parallel()
	cur := domain.TreeCursor{Pinned: false, LastActivityAt: time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC), Tree: "t2"}
	snap := domain.Snapshot{
		Trees: []domain.TreeView{
			{Tree: "t1", Version: 12, Items: []domain.ListItem{{Entry: domain.Entry{Tree: "t1", Branch: "b1"}}}},
			{Tree: "t2", Version: 4, Deleted: true, Items: []domain.ListItem{}},
			{Tree: "t3", Version: 2, Items: []domain.ListItem{}},
			{Tree: "t4", Version: 5, Items: []domain.ListItem{{Entry: domain.Entry{Tree: "t4", Branch: "b4"}}}},
		},
		NextCursor: &cur,
	}
	known := map[kernel.TreeID]kernel.Seq{"t1": 12, "t4": 4, "t99": 7}
	view, err := SnapshotView(snap, known)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want, err := EncodeCursor(&cur)
	if err != nil {
		t.Fatal(err)
	}
	if got["next_cursor"] != want {
		t.Fatalf("next_cursor = %v, want %q", got["next_cursor"], want)
	}
	trees := got["trees"].(map[string]any)
	t1 := trees["t1"].(map[string]any)
	if t1["version"] != float64(12) || t1["unchanged"] != true {
		t.Fatalf("t1 = %v", t1)
	}
	if _, hasBranches := t1["branches"]; hasBranches {
		t.Fatalf("unchanged tree must omit branches: %s", raw)
	}
	t2 := trees["t2"].(map[string]any)
	if t2["deleted"] != true || len(t2["branches"].([]any)) != 0 {
		t.Fatalf("deleted tree must keep empty branches array: %v", t2)
	}
	t3 := trees["t3"].(map[string]any)
	if _, hasBranches := t3["branches"]; !hasBranches || len(t3["branches"].([]any)) != 0 {
		t.Fatalf("emptied tree must keep empty branches array: %v", t3)
	}
	t4 := trees["t4"].(map[string]any)
	if _, hasUnchanged := t4["unchanged"]; hasUnchanged || len(t4["branches"].([]any)) != 1 {
		t.Fatalf("version mismatch t4 must emit full branches: %v", t4)
	}

	// Unpaged snapshot without known omits next_cursor and unchanged.
	noCursor, err := SnapshotView(domain.Snapshot{Trees: []domain.TreeView{{Tree: kernel.TreeID("t3"), Version: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	rawNoCursor, err := json.Marshal(noCursor)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNoCursor), "next_cursor") || strings.Contains(string(rawNoCursor), "unchanged") {
		t.Fatalf("nil NextCursor / no known should omit next_cursor and unchanged: %s", rawNoCursor)
	}
}
func TestSnapshotViewFailsOnACursorItCannotWrite(t *testing.T) {
	t.Parallel()
	cur := domain.TreeCursor{LastActivityAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), Tree: "t1"}
	if _, err := SnapshotView(domain.Snapshot{NextCursor: &cur}); err == nil {
		t.Fatal("SnapshotView with an unencodable cursor succeeded; a page must not end silently")
	}
}
