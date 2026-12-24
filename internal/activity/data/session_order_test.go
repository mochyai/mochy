package data_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func TestPinnedSessionOrderUsesLineActivity(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		rows := []domain.Entry{
			{Branch: "first", Group: "line", Primary: true, Pinned: true, LastActivityAt: t0},
			{Branch: "second", Group: "other", Primary: true, Pinned: true, LastActivityAt: t0.Add(time.Second)},
			{Branch: "recent", Group: "line", LastActivityAt: t0.Add(2 * time.Second)},
			{Branch: "hidden", LastActivityAt: t0.Add(time.Nanosecond)},
		}
		err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			for _, r := range rows {
				r.Owner = "alice"
				r.Tree = "tree"
				r.Listed = r.Branch != "hidden"
				if err := h.s.Bind(tx).Entries.Put(ctx, r); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		err = h.db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
			pins, err := h.s.SessionEntries(sn, app.SessionPage{Owner: "alice", Pins: true})
			if err != nil {
				return err
			}
			if len(pins) != 2 || pins[0].Branch != "first" || pins[1].Branch != "second" {
				t.Fatalf("pins: %+v", pins)
			}
			page, err := h.s.SessionEntries(sn, app.SessionPage{Owner: "alice", Recent: true, OnlyLive: true, Live: []kernel.BranchID{"hidden"}, Limit: 1})
			if err != nil {
				return err
			}
			if len(page) != 1 || page[0].Branch != "hidden" {
				t.Fatalf("active hidden session: %+v", page)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

// Cursor pagination over sessions with non-ASCII titles and tied timestamps
// across mixed-case and non-ASCII branch IDs visits every row exactly once,
// matching the engine's own full-read order with no omissions or duplicates.
func TestSessionCursorPaginationWithNonASCIITitles(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		rows := []domain.Entry{
			{Owner: "alice", Tree: "t1", Branch: "b-a", Title: "Ébauche", Listed: true, LastActivityAt: t0.Add(3 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-B", Title: "élan", Listed: true, LastActivityAt: t0.Add(3 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-é", Title: "部署方案", Listed: true, LastActivityAt: t0.Add(3 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-É", Title: "Кириллица", Listed: true, LastActivityAt: t0.Add(3 * time.Second)},
			{Owner: "alice", Tree: "t2", Branch: "b-中文", Title: "Überblick", Listed: true, LastActivityAt: t0.Add(2 * time.Second)},
			{Owner: "alice", Tree: "t2", Branch: "b-1", Title: "Alpha", Listed: true, LastActivityAt: t0.Add(2 * time.Second)},
			{Owner: "alice", Tree: "t3", Branch: "b-2", Title: "zebra", Listed: true, LastActivityAt: t0.Add(time.Second)},
			{Owner: "bob", Tree: "tb", Branch: "b-other", Title: "Ébauche", Listed: true, LastActivityAt: t0.Add(4 * time.Second)},
		}
		err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			for _, r := range rows {
				if err := h.s.Bind(tx).Entries.Put(ctx, r); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		wantTitles := map[kernel.BranchID]string{
			"b-a":  "Ébauche",
			"b-B":  "élan",
			"b-é":  "部署方案",
			"b-É":  "Кириллица",
			"b-中文": "Überblick",
			"b-1":  "Alpha",
			"b-2":  "zebra",
		}

		err = h.db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
			full, err := h.s.SessionEntries(sn, app.SessionPage{Owner: "alice"})
			if err != nil {
				return err
			}
			if len(full) != len(wantTitles) {
				t.Fatalf("full read got %d entries, want %d: %+v", len(full), len(wantTitles), full)
			}
			for i, e := range full {
				if want, ok := wantTitles[e.Branch]; !ok || e.Title != want {
					t.Fatalf("full read unexpected entry %+v", e)
				}
				if i > 0 && full[i-1].LastActivityAt.Before(e.LastActivityAt) {
					t.Fatalf("full read out of LastActivityAt descending order at %d: %+v before %+v", i, full[i-1], e)
				}
			}

			for _, limit := range []int{1, 2, 3} {
				var paged []app.SessionEntry
				seen := map[kernel.BranchID]bool{}
				req := app.SessionPage{Owner: "alice", Limit: limit}
				for step := 0; step <= len(wantTitles)+2; step++ {
					page, err := h.s.SessionEntries(sn, req)
					if err != nil {
						return err
					}
					if len(page) > limit {
						t.Fatalf("limit=%d step=%d returned %d entries, exceeds limit", limit, step, len(page))
					}
					if len(page) == 0 {
						break
					}
					for _, e := range page {
						if seen[e.Branch] {
							t.Fatalf("limit=%d duplicate branch %q across cursor pages", limit, e.Branch)
						}
						seen[e.Branch] = true
						paged = append(paged, e)
					}
					if len(page) < limit {
						break
					}
					last := page[len(page)-1]
					req.Before = last.LastActivityAt
					req.AfterID = last.Branch
				}
				if len(paged) != len(full) {
					t.Fatalf("limit=%d paged %d entries, want %d", limit, len(paged), len(full))
				}
				for i := range full {
					if paged[i].Branch != full[i].Branch || paged[i].Title != full[i].Title {
						t.Fatalf("limit=%d entry[%d] = (%q, %q), want (%q, %q)",
							limit, i, paged[i].Branch, paged[i].Title, full[i].Branch, full[i].Title)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
