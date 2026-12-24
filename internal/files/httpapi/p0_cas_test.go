package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestAtomicOverwriteMovePreservesDestOnSourceConflict verifies BE-P0-1:
// overwriting dst during MoveEntryWithOptions runs target reference-impact
// check, replacement, and source move in one transaction so any source version
// conflict leaves dst intact.
func TestAtomicOverwriteMovePreservesDestOnSourceConflict(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)
		ctx := t.Context()
		pSrc, err := domain.ParsePath("src.txt")
		if err != nil {
			t.Fatal(err)
		}
		pDst, err := domain.ParsePath("dst.txt")
		if err != nil {
			t.Fatal(err)
		}
		srcV1, err := f.space.Put(ctx, "o1", pSrc, []byte("src-v1"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		dstOrig, err := f.space.Put(ctx, "o1", pDst, []byte("dst-important"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		// Advance src concurrently so srcV1.Token is stale.
		srcV2, err := f.space.Put(ctx, "o1", pSrc, []byte("src-v2"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}

		// Overwrite move with stale src token MUST fail and keep dst untouched.
		_, err = f.space.MoveEntryWithOptions(ctx, "o1", pSrc, pDst, filesapp.MoveOptions{
			Expected:    srcV1.Token,
			Overwrite:   true,
			ExpectedDst: dstOrig.Token,
		}, nil)
		if !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale overwrite move err = %v, want ErrVersionConflict", err)
		}
		gotDst, err := f.space.Stat(ctx, "o1", pDst)
		if err != nil || gotDst.FileID != dstOrig.FileID || gotDst.ObjectID != dstOrig.ObjectID {
			t.Fatalf("dst did not survive failed overwrite move: %+v, err=%v", gotDst, err)
		}

		// With fresh src token and no refs on dst, atomic overwrite succeeds in one tx.
		moved, err := f.space.MoveEntryWithOptions(ctx, "o1", pSrc, pDst, filesapp.MoveOptions{
			Expected:    srcV2.Token,
			Overwrite:   true,
			ExpectedDst: dstOrig.Token,
		}, nil)
		if err != nil {
			t.Fatalf("fresh overwrite move: %v", err)
		}
		if moved.FileID != srcV2.FileID || moved.Path != pDst {
			t.Fatalf("moved = %+v, want file_id=%s path=%s", moved, srcV2.FileID, pDst)
		}
		if _, err := f.space.Stat(ctx, "o1", pSrc); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("src still exists after move: %v", err)
		}
	})
}

// TestFileIDIdentityCASOnHTTPDeleteAndMove verifies BE-P0-2:
// once file A is deleted or moved away and file B occupies A's old path, HTTP
// DELETE/move addressed by A's FileID never touches file B.
func TestFileIDIdentityCASOnHTTPDeleteAndMove(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)
		ctx := t.Context()
		pOld, err := domain.ParsePath("shared.txt")
		if err != nil {
			t.Fatal(err)
		}
		pMoved, err := domain.ParsePath("moved-a.txt")
		if err != nil {
			t.Fatal(err)
		}
		pMoved2, err := domain.ParsePath("moved-a-again.txt")
		if err != nil {
			t.Fatal(err)
		}

		fileA, err := f.space.Put(ctx, "o1", pOld, []byte("file-A"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		// Move file A away to moved-a.txt, then create file B at shared.txt.
		if _, err := f.space.MoveEntry(ctx, "o1", pOld, pMoved, fileA.Token, nil); err != nil {
			t.Fatal(err)
		}
		fileB, err := f.space.Put(ctx, "o1", pOld, []byte("file-B"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		if fileB.FileID == fileA.FileID {
			t.Fatalf("fileB reused fileA's FileID %s", fileA.FileID)
		}

		// Moving by fileA's FileID moves fileA (from moved-a.txt -> moved-a-again.txt)
		// and NEVER touches fileB at shared.txt.
		mvRec := f.do("o1", http.MethodPost, "/cloud-space/entries/"+string(fileA.FileID)+"/move",
			strings.NewReader(`{"dest_path":"moved-a-again.txt"}`), "application/json")
		if mvRec.Code != http.StatusOK {
			t.Fatalf("move by FileID = %d %s", mvRec.Code, mvRec.Body.String())
		}
		gotB, err := f.space.Stat(ctx, "o1", pOld)
		if err != nil || gotB.FileID != fileB.FileID {
			t.Fatalf("fileB disturbed after move by fileA ID: %+v, err=%v", gotB, err)
		}

		// Deleting by fileA's FileID deletes fileA at moved-a-again.txt and keeps fileB intact.
		delRec := f.do("o1", http.MethodDelete, "/cloud-space/entries/"+string(fileA.FileID), nil, "")
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("delete by FileID = %d %s", delRec.Code, delRec.Body.String())
		}
		if _, err := f.space.Stat(ctx, "o1", pMoved2); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("fileA still exists after delete: %v", err)
		}
		gotB, err = f.space.Stat(ctx, "o1", pOld)
		if err != nil || gotB.FileID != fileB.FileID {
			t.Fatalf("fileB disturbed after delete by fileA ID: %+v, err=%v", gotB, err)
		}

		// Re-issuing DELETE or move with deleted fileA's FileID returns 404 and leaves fileB untouched.
		delAgain := f.do("o1", http.MethodDelete, "/cloud-space/entries/"+string(fileA.FileID), nil, "")
		if delAgain.Code != http.StatusNotFound {
			t.Fatalf("stale FileID delete = %d %s, want 404", delAgain.Code, delAgain.Body.String())
		}
		mvAgain := f.do("o1", http.MethodPost, "/cloud-space/entries/"+string(fileA.FileID)+"/move",
			strings.NewReader(`{"dest_path":"other.txt"}`), "application/json")
		if mvAgain.Code != http.StatusNotFound {
			t.Fatalf("stale FileID move = %d %s, want 404", mvAgain.Code, mvAgain.Body.String())
		}
		gotB, err = f.space.Stat(ctx, "o1", pOld)
		if err != nil || gotB.FileID != fileB.FileID {
			t.Fatalf("fileB disturbed after stale FileID ops: %+v, err=%v", gotB, err)
		}
	})
}
