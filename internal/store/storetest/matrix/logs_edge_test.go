package matrix

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestLogsPGTextIsolationAndInvalidUTF8 verifies dual-engine (SQLite + PG)
// safety of LogRepo.Create and LogRepo.AppendFenced when rejected items or
// duplicate creates carry NUL bytes in Type, and when an invalid UTF-8 stream
// key is passed alongside an existing U+FFFD stream.
func TestLogsPGTextIsolationAndInvalidUTF8(t *testing.T) {
	t.Parallel()
	Run(t, []store.Migrations{storetest.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		const tbl = "st_log"

		// 1. Duplicate Create with NUL byte in Type must return ErrStreamExists
		// and leave the transaction usable on both engines.
		dupKey := "dup-nul-stream"
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if _, err := db.Logs().Create(tx, tbl, dupKey, "", []store.Event{{Type: "ok", Ver: 1, Data: []byte("a")}}); err != nil {
				return err
			}
			_, err := db.Logs().Create(tx, tbl, dupKey, "", []store.Event{{Type: "bad\x00type", Ver: 1, Data: []byte("b")}})
			if !errors.Is(err, store.ErrStreamExists) {
				t.Fatalf("duplicate Create with NUL type = %v, want ErrStreamExists", err)
			}
			// Transaction must still be usable after soft ErrStreamExists.
			res := db.Logs().Append(tx, tbl, []store.AppendItem{{Key: dupKey, ExpectedSeq: 1, Events: []store.Event{{Type: "after", Ver: 1}}}})
			if len(res) != 1 || res[0].Err != nil || res[0].Head != 2 {
				t.Fatalf("append after duplicate Create = %+v", res)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// 2. Mixed batch: valid stream alongside a stale/missing rejected stream
		// whose Event.Type contains NUL. The valid stream must commit while the
		// rejected stream returns its soft error cleanly.
		okKey := "mixed-ok-stream"
		staleKey := "mixed-stale-stream"
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if _, err := db.Logs().Create(tx, tbl, okKey, "", []store.Event{{Type: "init", Ver: 1}}); err != nil {
				return err
			}
			_, err := db.Logs().Create(tx, tbl, staleKey, "", []store.Event{{Type: "init", Ver: 1}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			res := db.Logs().Append(tx, tbl, []store.AppendItem{
				{Key: okKey, ExpectedSeq: 1, Events: []store.Event{{Type: "good", Ver: 1, Data: []byte{0, 1, 2}}}},
				{Key: staleKey, ExpectedSeq: 0, Events: []store.Event{{Type: "bad\x00type", Ver: 1}}},
				{Key: "missing-nul-stream", ExpectedSeq: 0, Events: []store.Event{{Type: "bad\x00type", Ver: 1}}},
				{Key: "empty-nul\x00key", ExpectedSeq: 0, Events: nil},
			})
			if len(res) != 4 {
				t.Fatalf("len(res) = %d, want 4", len(res))
			}
			if res[0].Err != nil || res[0].Head != 2 {
				t.Fatalf("valid stream in mixed NUL batch failed: %+v", res[0])
			}
			if !errors.Is(res[1].Err, store.ErrSeqConflict) {
				t.Fatalf("stale NUL item = %+v, want ErrSeqConflict", res[1])
			}
			if !errors.Is(res[2].Err, store.ErrNotFound) {
				t.Fatalf("missing NUL item = %+v, want ErrNotFound", res[2])
			}
			if !errors.Is(res[3].Err, store.ErrEmptyAppend) {
				t.Fatalf("empty-events NUL key item = %+v, want ErrEmptyAppend", res[3])
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// 3. Invalid UTF-8 stream key must NEVER alias or advance an existing
		// stream keyed by U+FFFD (which json.Marshal would turn invalid UTF-8 into).
		fffdKey := "\uFFFD"
		otherValid := "other-valid-utf8"
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if _, err := db.Logs().Create(tx, tbl, fffdKey, "", []store.Event{{Type: "init", Ver: 1}}); err != nil {
				return err
			}
			_, err := db.Logs().Create(tx, tbl, otherValid, "", []store.Event{{Type: "init", Ver: 1}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_ = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_ = db.Logs().Append(tx, tbl, []store.AppendItem{
				{Key: otherValid, ExpectedSeq: 1, Events: []store.Event{{Type: "e", Ver: 1}}},
				{Key: "\xff", ExpectedSeq: 1, Events: []store.Event{{Type: "e", Ver: 1}}},
			})
			return nil
		})
		// Verify fffdKey head and event count remain consistent at 1!
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			head, _, err := db.Logs().Head(tx, tbl, fffdKey)
			if err != nil {
				return err
			}
			var count int
			for _, err := range db.Logs().Range(tx, tbl, fffdKey, 0, 0) {
				if err != nil {
					return err
				}
				count++
			}
			if head != 1 || count != 1 {
				t.Fatalf("U+FFFD stream corrupted by invalid UTF-8 key: head=%d count=%d, want 1/1", head, count)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}
