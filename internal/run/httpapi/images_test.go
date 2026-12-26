package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// flakyBlobs is a blob store whose writes fail while failPut is set, as a
// store that is briefly unavailable; puts counts the writes tried.
type flakyBlobs struct {
	blob.Store
	failPut atomic.Bool
	puts    atomic.Int64
}

func (b *flakyBlobs) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	b.puts.Add(1)
	if b.failPut.Load() {
		return blob.Info{}, errors.New("blob store unavailable")
	}
	return b.Store.Put(ctx, key, r, o)
}

// testPNGBytes returns a valid 1x1 PNG whose single pixel has color (r, g, b).
func testPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: r, G: g, B: b, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// seedBlobPNG puts a valid 1x1 PNG directly into blobs under each key so
// admission's streaming ProbeImage succeeds for unrecorded test keys.
func seedBlobPNG(t *testing.T, blobs blob.Store, keys ...string) {
	t.Helper()
	raw := testPNGBytes(t, 10, 20, 30)
	opts := blob.PutOpts{ContentType: "image/png", Size: int64(len(raw)), SHA256: blob.SHA256(sha256.Sum256(raw))}
	for _, key := range keys {
		if _, err := blobs.Put(t.Context(), key, bytes.NewReader(raw), opts); err != nil {
			t.Fatalf("seed blob %s: %v", key, err)
		}
	}
}

// A retried image message is the same request whether or not either
// attempt could store its image: the retry replays what the first attempt
// admitted. Another image under the same key is still another request.
func TestImageRetryIsSameRequestWhetherOrNotStored(t *testing.T) {
	t.Parallel()
	imgA := base64.StdEncoding.EncodeToString(testPNGBytes(t, 1, 2, 3))
	imgB := base64.StdEncoding.EncodeToString(testPNGBytes(t, 4, 5, 6))
	body := func(key, extra, data string) string {
		return fmt.Sprintf(`{"key":%q,%s"message":{"parts":[{"t":"text","text":"look"},`+
			`{"t":"image","data":%q,"mime":"image/png"}]}}`, key, extra, data)
	}
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		for i, c := range []struct {
			name, path, extra string
			firstStored       bool
		}{
			{"send, first attempt not stored", "/branches/b1/messages", "", false},
			// b1 now runs the message above.
			{"send queued behind a run, first attempt not stored", "/branches/b1/messages", "", false},
			{"send, retry not stored", "/branches/b2/messages", "", true},
			{"new tree, first attempt not stored", "/trees", "", false},
			{"fork, first attempt not stored", "/trees/t1/fork", `"from":"n1",`, false},
			// b2 runs the message sent to it above.
			{"send now, first attempt not stored", "/branches/b2/send-now", "", false},
		} {
			key := fmt.Sprintf("img-%d", i)
			s.blobs.failPut.Store(!c.firstStored)
			first := s.do(t, "POST", c.path, "o1", body(key, c.extra, imgA))
			s.blobs.failPut.Store(c.firstStored)
			retry := s.do(t, "POST", c.path, "o1", body(key, c.extra, imgA))
			s.blobs.failPut.Store(false)
			if first.Code != http.StatusAccepted {
				t.Fatalf("%s: first = %d %v", c.name, first.Code, first.Body)
			}
			if retry.Code != http.StatusAccepted || retry.Body["run"] != first.Body["run"] ||
				retry.Body["branch"] != first.Body["branch"] || retry.Body["item"] != first.Body["item"] {
				t.Fatalf("%s: retry = %d %v, want a replay of %v", c.name, retry.Code, retry.Body, first.Body)
			}
			if other := s.do(t, "POST", c.path, "o1", body(key, c.extra, imgB)); other.Code != http.StatusConflict ||
				other.Body["error"] != "idempotency_conflict" {
				t.Fatalf("%s: other image under the key = %d %v, want 409 idempotency_conflict", c.name, other.Code, other.Body)
			}
		}
	})
}

// Inline-image requests replay for admitted runs and queued receipts
// whether a row carries only request_hash (the request with its image
// stored by key, as a release without sent hashes wrote it) or also the
// pre-store hash in sent_request_hash for flaky image-store retries.
func TestImageRetryAcrossReleaseBoundaries(t *testing.T) {
	t.Parallel()
	pngA := testPNGBytes(t, 11, 22, 33)
	pngB := testPNGBytes(t, 44, 55, 66)
	b64A := base64.StdEncoding.EncodeToString(pngA)
	b64B := base64.StdEncoding.EncodeToString(pngB)
	body := func(key, data string) string {
		return fmt.Sprintf(`{"key":%q,"message":{"parts":[{"t":"text","text":"look"},`+
			`{"t":"image","data":%q,"mime":"image/png"}]}}`, key, data)
	}
	// The previous release took the web client's text and image as
	// user_input_multi_content beside an empty content: the message the
	// parts above make.
	look := schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: "look"}
	storedMsg := func(key string) *msg.Message {
		part := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"},
		}}
		msg.SetInputBlobKey(&part, key)
		return &msg.Message{Role: "user", UserInputMultiContent: []schema.MessageInputPart{look, part}}
	}
	inlineMsg := func(data string) *msg.Message {
		return &msg.Message{Role: "user", UserInputMultiContent: []schema.MessageInputPart{look,
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"},
			}},
		}}
	}

	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := newRichServer(t, db, true)
		p := kernel.Principal{Owner: "o1"}
		admission := app.NewAdmission(s.w.runs, s.w.Stores.Conversation, s.cfg, s.w.Stores, s.files, imgModels{accept: true})

		// 1. Admit a run on b1 and queue a receipt behind it with inline image A.
		runFirst := s.do(t, "POST", "/branches/b1/messages", "o1", body("run-k", b64A))
		if runFirst.Code != http.StatusAccepted || runFirst.Body["queued"] == true {
			t.Fatalf("admit run = %d %v", runFirst.Code, runFirst.Body)
		}
		queueFirst := s.do(t, "POST", "/branches/b1/messages", "o1", body("queue-k", b64A))
		if queueFirst.Code != http.StatusAccepted || queueFirst.Body["queued"] != true {
			t.Fatalf("queue receipt = %d %v", queueFirst.Code, queueFirst.Body)
		}
		sendNowFirst := s.do(t, "POST", "/branches/b1/send-now", "o1", body("sendnow-k", b64A))
		if sendNowFirst.Code != http.StatusAccepted || sendNowFirst.Body["queued"] != true {
			t.Fatalf("send-now receipt = %d %v", sendNowFirst.Code, sendNowFirst.Body)
		}

		// 2. Persisted rows carry the stored-key request_hash alongside a
		// non-empty sent_request_hash; a single-hash replay (Sent == nil)
		// matches while a different image conflicts.
		keyA, err := s.files.PutImage(ctx, "o1", "image/png", bytes.NewReader(pngA))
		if err != nil {
			t.Fatal(err)
		}
		keyB, err := s.files.PutImage(ctx, "o1", "image/png", bytes.NewReader(pngB))
		if err != nil {
			t.Fatal(err)
		}
		rec, err := s.w.runs.ByAdmitKey(ctx, "o1", "run-k")
		if err != nil || rec == nil || len(rec.RequestHash) == 0 || len(rec.SentHash) == 0 || bytes.Equal(rec.RequestHash, rec.SentHash) {
			t.Fatalf("stored run hashes = (%x, %x), err=%v", rec.RequestHash, rec.SentHash, err)
		}
		rollbackRun, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "run-k", Message: storedMsg(keyA)})
		if err != nil || !rollbackRun.Replayed || string(rollbackRun.Run) != runFirst.Body["run"] {
			t.Fatalf("rollback run replay = %+v, %v", rollbackRun, err)
		}
		if _, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "run-k", Message: storedMsg(keyB)}); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("rollback run different image err = %v, want ErrIdempotencyConflict", err)
		}
		rollbackQueue, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "queue-k", Message: storedMsg(keyA)})
		if err != nil || !rollbackQueue.Queued || !rollbackQueue.Replayed || rollbackQueue.Item != queueFirst.Body["item"] {
			t.Fatalf("rollback queue replay = %+v, %v", rollbackQueue, err)
		}
		if _, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "queue-k", Message: storedMsg(keyB)}); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("rollback queue different image err = %v, want ErrIdempotencyConflict", err)
		}
		// True succeed -> fail retry (image stays inline on retry): SentHash matches.
		flakyRun, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "run-k", Message: inlineMsg(b64A), Sent: inlineMsg(b64A)})
		if err != nil || !flakyRun.Replayed || string(flakyRun.Run) != runFirst.Body["run"] {
			t.Fatalf("succeed->fail run retry = %+v, %v", flakyRun, err)
		}
		flakyQueue, err := admission.Send(ctx, p, app.SendInput{Branch: "b1", Key: "queue-k", Message: inlineMsg(b64A), Sent: inlineMsg(b64A)})
		if err != nil || !flakyQueue.Queued || !flakyQueue.Replayed || flakyQueue.Item != queueFirst.Body["item"] {
			t.Fatalf("succeed->fail queue retry = %+v, %v", flakyQueue, err)
		}

		// 3. Clear sent_request_hash to simulate rows that carry only the
		// stored-key request_hash, then replay via HTTP.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if _, err := query.Of(tx).Exec(`UPDATE execution_runs SET sent_request_hash = ?`, []byte{}); err != nil {
				return err
			}
			_, err := query.Of(tx).Exec(`UPDATE inbox_items SET sent_request_hash = ?`, []byte{})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name, path, key string
			first           reply
		}{
			{"upgrade run replay", "/branches/b1/messages", "run-k", runFirst},
			{"upgrade queue replay", "/branches/b1/messages", "queue-k", queueFirst},
			{"upgrade send-now replay", "/branches/b1/send-now", "sendnow-k", sendNowFirst},
		} {
			retry := s.do(t, "POST", tc.path, "o1", body(tc.key, b64A))
			if retry.Code != http.StatusAccepted || retry.Body["run"] != tc.first.Body["run"] ||
				retry.Body["branch"] != tc.first.Body["branch"] || retry.Body["item"] != tc.first.Body["item"] {
				t.Fatalf("%s: retry = %d %v, want replay of %v", tc.name, retry.Code, retry.Body, tc.first.Body)
			}
			if other := s.do(t, "POST", tc.path, "o1", body(tc.key, b64B)); other.Code != http.StatusConflict ||
				other.Body["error"] != "idempotency_conflict" {
				t.Fatalf("%s: different image = %d %v, want 409 idempotency_conflict", tc.name, other.Code, other.Body)
			}
		}
	})
}

func TestCorruptInlineImageRejectedBeforeWritingBlob(t *testing.T) {
	t.Parallel()
	validB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t, 9, 8, 7))
	corruptB64 := base64.StdEncoding.EncodeToString([]byte("definitely-not-a-valid-png"))
	body := fmt.Sprintf(`{"key":"corrupt-img","message":{"parts":[{"t":"image","data":%q,"mime":"image/png"},{"t":"image","data":%q,"mime":"image/png"}]}}`,
		validB64, corruptB64)
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		before := s.blobs.puts.Load()
		resp := s.do(t, "POST", "/branches/b1/messages", "o1", body)
		if resp.Code != http.StatusBadRequest || resp.Body["error"] != "image_corrupt" {
			t.Fatalf("corrupt inline image = %d %v, want 400 image_corrupt", resp.Code, resp.Body)
		}
		if after := s.blobs.puts.Load(); after != before {
			t.Fatalf("blob store received %d writes for rejected corrupt message, want 0", after-before)
		}
	})
}
