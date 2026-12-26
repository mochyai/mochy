package app

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/blob/localfs"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type noopReclaimWork struct{}

func (noopReclaimWork) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestMediaRevocationDeletedALiveSiblingBAcrossWarmCache proves that when file A
// and live sibling file B share the same physical blob key and BOTH c.media.data
// (per-call cache) and filesapp.Keys.fitCache are warm from Round 1:
//   - Force-deleting A causes Round 2 on the SAME call to project A as
//     "[attachment deleted by user: image]" WITHOUT hitting the warm cache!
//   - Sibling B continues to deliver image bytes cleanly!
func TestMediaRevocationDeletedALiveSiblingBAcrossWarmCache(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC))
		fcfg, err := filesapp.DeploymentConfig(10<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaimWork{}}
		keys := filesapp.NewKeys(db, fbind, lfs, false, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, lfs, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)

		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: owner}, Filename: "shared.png", MediaType: "image/png", Data: tinyPNG(t),
		}, "model-shared-1")
		if err != nil {
			t.Fatal(err)
		}
		pA, _ := filesdomain.ParsePath("Uploads/A/shared.png")
		pB, _ := filesdomain.ParsePath("Saved/B/shared.png")
		vA, err := space.CopyAttachment(ctx, owner, meta.Key, pA, nil)
		if err != nil {
			t.Fatal(err)
		}
		vB, err := space.CopyEntry(ctx, owner, pA, pB, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return fbind.Bind(ctx, tx).InsertReferences([]filesdomain.FileReference{
				{Owner: owner, RefKind: filesdomain.RefKindConvNode, RefID: "b1:n1:0", ObjectID: meta.ID, FileID: vA.FileID, BranchID: "b1", NodeID: "n1", CreatedAt: clk.Now()},
				{Owner: owner, RefKind: filesdomain.RefKindConvNode, RefID: "b1:n1:1", ObjectID: meta.ID, FileID: vB.FileID, BranchID: "b1", NodeID: "n1", CreatedAt: clk.Now()},
			})
		}); err != nil {
			t.Fatal(err)
		}

		toolsOn := true
		c := &call{
			r: &Router{images: keys, publicURL: false},
			spec: CallSpec{
				Owner:              owner,
				AttachmentPullHint: "use Copy to inspect",
			},
			caps: domain.Capabilities{
				Modalities: domain.Modalities{
					In:  []domain.Modality{domain.ModalityText, domain.ModalityImage},
					Out: []domain.Modality{domain.ModalityText},
				},
				SupportsTools: &toolsOn,
			},
		}
		cand := domain.Candidate{Channel: "ch1", Format: domain.FormatOpenAI, InlineImages: true}

		partA := schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
		}
		msg.SetInputBlobKey(&partA, meta.Key)
		msg.SetInputFileID(&partA, string(vA.FileID))

		partB := schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
		}
		msg.SetInputBlobKey(&partB, meta.Key)
		msg.SetInputFileID(&partB, string(vB.FileID))

		input := []*schema.Message{{
			Role:                  schema.User,
			UserInputMultiContent: []schema.MessageInputPart{partA, partB},
		}}

		// Round 1: warms both c.media.data AND keys.fitCache for meta.Key!
		out1, _, err := c.prepareMedia(ctx, cand, input)
		if err != nil {
			t.Fatalf("round 1 prepareMedia: %v", err)
		}
		imgCount1 := 0
		for _, p := range out1[0].UserInputMultiContent {
			if p.Image != nil && p.Image.Base64Data != nil && *p.Image.Base64Data != "" {
				imgCount1++
			}
		}
		if imgCount1 != 2 {
			t.Fatalf("round 1 inline images = %d, want 2", imgCount1)
		}

		// Force-delete A while sibling B stays live!
		imp, err := space.DeleteImpact(ctx, owner, pA, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryWithImpact(ctx, owner, pA, "", true, imp.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}

		// Round 2 on SAME call (c.media.data is WARM for meta.Key!):
		// A MUST become deleted tombstone; B MUST still deliver inline pixels!
		out2, _, err := c.prepareMedia(ctx, cand, input)
		if err != nil {
			t.Fatalf("round 2 prepareMedia: %v", err)
		}
		var sawDeleted bool
		var liveImgs int
		for _, p := range out2[0].UserInputMultiContent {
			if p.Type == schema.ChatMessagePartTypeText && strings.Contains(p.Text, "[attachment deleted by user:") {
				sawDeleted = true
			}
			if p.Image != nil && p.Image.Base64Data != nil && *p.Image.Base64Data != "" {
				liveImgs++
			}
		}
		if !sawDeleted || liveImgs != 1 {
			t.Fatalf("round 2 after A deleted: sawDeleted=%v liveImgs=%d parts=%+v", sawDeleted, liveImgs, out2[0].UserInputMultiContent)
		}

		// Bonus: Agent-mode file part degradation when channel lacks FileData.
		filePart := schema.MessageInputPart{
			Type: schema.ChatMessagePartTypeFileURL,
			File: &schema.MessageInputFile{
				MessagePartCommon: schema.MessagePartCommon{MIMEType: "application/vnd.ms-excel"},
				Name:              "budget.xlsx",
			},
		}
		msg.SetInputBlobKey(&filePart, meta.Key)
		msg.SetInputFileID(&filePart, string(vB.FileID))
		msg.SetInputFileSize(&filePart, 4096)
		fileOut, _, err := c.prepareMedia(ctx, domain.Candidate{Channel: "ch2", Format: domain.FormatOpenAI}, []*schema.Message{{
			Role:                  schema.User,
			UserInputMultiContent: []schema.MessageInputPart{filePart},
		}})
		if err != nil {
			t.Fatalf("agent-mode file degradation failed: %v", err)
		}
		gotText := fileOut[0].Content
		if gotText == "" && len(fileOut[0].UserInputMultiContent) > 0 {
			gotText = fileOut[0].UserInputMultiContent[0].Text
		}
		if !strings.Contains(gotText, "[Attached file: budget.xlsx") || !strings.Contains(gotText, "use Copy to inspect") {
			t.Fatalf("degraded file note = %q, want Attached file + pull hint", gotText)
		}
	})
}

// TestToolShapeAttachmentCheckFailClosed verifies that toolShape never serves
// a stored (or warm-cached) tool image when checkAttachmentLive fails, whether
// due to deletion (ErrObjectDeleted) or any other lookup/context error.
func TestToolShapeAttachmentCheckFailClosed(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC))
		fcfg, err := filesapp.DeploymentConfig(10<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaimWork{}}
		keys := filesapp.NewKeys(db, fbind, lfs, false, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, lfs, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)

		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: owner}, Filename: "tool.png", MediaType: "image/png", Data: tinyPNG(t),
		}, "tool-img-1")
		if err != nil {
			t.Fatal(err)
		}
		pA, _ := filesdomain.ParsePath("Uploads/Tool/tool.png")
		vA, err := space.CopyAttachment(ctx, owner, meta.Key, pA, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return fbind.Bind(ctx, tx).InsertReferences([]filesdomain.FileReference{
				{Owner: owner, RefKind: filesdomain.RefKindConvNode, RefID: "b1:t1:0", ObjectID: meta.ID, FileID: vA.FileID, BranchID: "b1", NodeID: "t1", CreatedAt: clk.Now()},
			})
		}); err != nil {
			t.Fatal(err)
		}

		c := &call{
			r:    &Router{images: keys, publicURL: false},
			spec: CallSpec{Owner: owner},
			caps: domain.Capabilities{
				Modalities: domain.Modalities{
					In:  []domain.Modality{domain.ModalityText, domain.ModalityImage},
					Out: []domain.Modality{domain.ModalityText},
				},
			},
		}

		imgPart := schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
		}
		msg.SetInputBlobKey(&imgPart, meta.Key)
		msg.SetInputFileID(&imgPart, string(vA.FileID))
		toolMsg := &schema.Message{
			Role:                  schema.Tool,
			Content:               "screenshot taken",
			UserInputMultiContent: []schema.MessageInputPart{imgPart},
		}

		// Round 1: warms both c.media.data and keys.fitCache with the live image.
		outLive := c.toolShape(ctx, toolMsg, filesdomain.MaxInlineFitBytes)
		if len(outLive.UserInputMultiContent) != 2 || outLive.UserInputMultiContent[1].Image == nil {
			t.Fatalf("live toolShape = %+v, want text + 1 image", outLive.UserInputMultiContent)
		}

		// Round 2: non-deleted checkAttachmentLive error (cancelled context) must
		// fail closed and omit the image instead of leaking warm-cached bytes.
		cancelledCtx, cancel := context.WithCancel(ctx)
		cancel()
		outErr := c.toolShape(cancelledCtx, toolMsg, filesdomain.MaxInlineFitBytes)
		if len(outErr.UserInputMultiContent) != 1 || outErr.UserInputMultiContent[0].Image != nil {
			t.Fatalf("checkAttachmentLive error leaked image: %+v", outErr.UserInputMultiContent)
		}
		if !strings.Contains(outErr.UserInputMultiContent[0].Text, "[image omitted:") {
			t.Fatalf("checkAttachmentLive error text = %q, want omission note", outErr.UserInputMultiContent[0].Text)
		}

		// Round 3: ErrObjectDeleted emits deleted tombstone and omits warm-cached bytes.
		imp, err := space.DeleteImpact(ctx, owner, pA, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryWithImpact(ctx, owner, pA, "", true, imp.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}
		outDel := c.toolShape(ctx, toolMsg, filesdomain.MaxInlineFitBytes)
		if len(outDel.UserInputMultiContent) != 1 || outDel.UserInputMultiContent[0].Image != nil {
			t.Fatalf("deleted attachment leaked image: %+v", outDel.UserInputMultiContent)
		}
		if !strings.Contains(outDel.UserInputMultiContent[0].Text, "[attachment deleted by user: image]") {
			t.Fatalf("deleted attachment text = %q, want deleted note", outDel.UserInputMultiContent[0].Text)
		}
	})
}

func TestMediaRefsFailClosedWithoutKeysService(t *testing.T) {
	t.Parallel()
	for name, img := range map[string]Images{
		"nil":  nil,
		"fake": &fakeImages{},
	} {
		t.Run(name, func(t *testing.T) {
			c := &call{
				r:    &Router{images: img, publicURL: true},
				spec: CallSpec{Owner: owner},
			}
			// Scoped attachment (fileID != "") must fail closed when no live ref checker is wired.
			if err := c.checkAttachmentLive(t.Context(), "f_scoped1234", "u/o1/o/obj1"); err == nil {
				t.Fatal("checkAttachmentLive silently passed for scoped fileID")
			}
			u := &userMedia{c: c}
			if _, handled, err := u.linkScoped(t.Context(), "u/o1/o/obj1", "f_scoped1234", true); !handled || err == nil {
				t.Fatalf("linkScoped = handled=%v err=%v; want handled=true and non-nil error", handled, err)
			}
			// Legacy unscoped test double (fileID == "") still works for existing unit tests.
			if err := c.checkAttachmentLive(t.Context(), "", "u/o1/legacy.png"); err != nil {
				t.Fatalf("checkAttachmentLive(unscoped) = %v, want nil", err)
			}
		})
	}
}

var _ = kernel.OwnerID("")
