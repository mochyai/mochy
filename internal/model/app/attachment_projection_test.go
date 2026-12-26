package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/blob/blobtest"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Reclaim jobs are never run during this delivery test.
type attachmentJobs struct{}

func (attachmentJobs) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "job", true, nil
}

type wireAttachment struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
	FileURL  string `json:"file_url"`
	FileData string `json:"file_data"`
	Filename string `json:"filename"`
}

// Record the actual request after encoding, including requests that the
// upstream rejects. No projected URL is fetched over the network.
type attachmentUpstream struct {
	mu       sync.Mutex
	requests [][]wireAttachment
	refuse   int
}

func (s *attachmentUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input []struct{ Content []wireAttachment }
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Input) != 1 {
		http.Error(w, "bad request shape", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, req.Input[0].Content)
	refuse := len(s.requests) <= s.refuse
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if refuse {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"Cannot fetch content from the provided URL."}}`)
		return
	}
	io.WriteString(w, `{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
}

func generateAttachments(t *testing.T, bound app.Bound, history []*schema.Message) error {
	t.Helper()
	ctx := t.Context()
	var model einomodel.BaseChatModel = bound.Model
	for range 4 {
		out, err := model.Generate(ctx, history)
		if err == nil {
			if out.Content != "ok" {
				t.Fatal("missing upstream response")
			}
			return nil
		}
		if !bound.Failover.ShouldFailover(ctx, nil, err) {
			return err
		}
		model, _, err = bound.Failover.GetFailoverModel(ctx, nil)
		if err != nil {
			return err
		}
	}
	t.Fatal("retry loop did not converge")
	return nil
}

// Resolve the exact URL from the wire through the local token reader. A
// filename or link alone would not prove the original file is intact.
func checkProjectedBytes(t *testing.T, keys *filesapp.Keys, raw string, want []byte) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Host != "media.example" || u.Path != filesapp.ModelAttachmentPath {
		t.Fatal("expected a projected attachment URL")
	}
	_, _, rc, err := keys.OpenModelAttachment(t.Context(), u.Query().Get("token"), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	digest := sha256.New()
	n, err := io.Copy(digest, rc)
	wantHash := sha256.Sum256(want)
	if err != nil || n != int64(len(want)) || !bytes.Equal(digest.Sum(nil), wantHash[:]) {
		t.Fatalf("projected %d bytes, want the original %d bytes: %v", n, len(want), err)
	}
}

func TestMixedAttachmentProjectionOnWire(t *testing.T) {
	t.Parallel()
	var images [2]bytes.Buffer
	for i := range images {
		if err := png.Encode(&images[i], image.NewRGBA(image.Rect(0, 0, 2+i, 2))); err != nil {
			t.Fatal(err)
		}
	}
	large := make([]byte, (10<<20)+1)
	copy(large, "%PDF-1.7")
	large[len(large)-1] = 42
	for _, tc := range []struct {
		name                  string
		file                  []byte
		inlineImages          bool
		refuse, requests      int
		wantError, largeImage bool
	}{
		{"mixed refusal keeps large file", large, false, 1, 2, false, false},
		{"repeated refusal stops before incomplete request", large, false, 2, 2, true, false},
		{"inline image preference keeps large file", large, true, 0, 1, false, false},
		{"file link refusal retries small file inline", []byte("%PDF-1.7 small"), true, 1, 2, false, false},
		{"mixed refusal keeps oversized image", []byte("%PDF-1.7 small"), false, 1, 2, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			picturesData := [2][]byte{images[0].Bytes(), images[1].Bytes()}
			if tc.largeImage {
				picturesData[0] = make([]byte, (32<<20)+1)
				copy(picturesData[0], images[0].Bytes())
			}
			matrix.One(t, []store.Migrations{modelsql.Migrations(), filesdata.Migrations()}, func(t *testing.T, db store.DB) {
				ctx, owner := t.Context(), newOwner()
				clock := logicalclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
				cfg, err := filesapp.DeploymentConfig(40<<20, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err = cfg.WithModelURLs("https://media.example", kernel.NewSecret(strings.Repeat("x", 32)))
				if err != nil {
					t.Fatal(err)
				}
				keys := filesapp.NewKeys(db, filesapp.Binder{Rows: filesdata.Bind, Work: attachmentJobs{}}, blobtest.NewMem(t), false, clock, cfg)
				var pictures [2]schema.MessageInputPart
				var imageKeys [2]string
				for i := range images {
					imageKeys[i], err = keys.PutImage(ctx, owner, "image/png", bytes.NewReader(picturesData[i]))
					if err != nil {
						t.Fatal(err)
					}
					pictures[i] = schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}
					msg.SetInputBlobKey(&pictures[i], imageKeys[i])
				}
				fileKey, err := keys.Put(ctx, owner, "doc", "application/pdf", bytes.NewReader(tc.file))
				if err != nil {
					t.Fatal(err)
				}
				file := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{Name: "doc.pdf"}}
				msg.SetInputBlobKey(&file, fileKey)
				history := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
					{Type: schema.ChatMessagePartTypeText, Text: "compare"}, pictures[0], file, pictures[1],
				}}}
				up := &attachmentUpstream{refuse: tc.refuse}
				upstream := httptest.NewServer(up)
				defer upstream.Close()
				e := newCompatEnv(t, db, noDefaults())
				e.images = keys
				scope := domain.OwnerScope(owner)
				ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "test", BaseURL: upstream.URL + "/v1",
					Format: domain.FormatOpenAIResponses, InlineImages: tc.inlineImages, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-fixture")}})
				if err != nil {
					t.Fatal(err)
				}
				m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
				if err != nil {
					t.Fatal(err)
				}
				m = bind(t, e, owner, m, ch.ID, "chat")
				router := e.realRouter(t, modelsql.NewRoutes(db), app.UsageLog{Begin: e.usage, Finish: discardFinish{}}, app.NewCredentials(e.sealer, nil, nil, e.sealer))
				bound, err := router.Bind(ctx, app.CallSpec{Owner: owner, Branch: "branch", Run: "run", Root: "run", Model: m.ID,
					Purpose: "chat", Lease: storetest.TakeOver(t, db, kernel.WriterKey("branch"), true)})
				if err != nil {
					t.Fatal(err)
				}
				defer bound.Release()
				err = generateAttachments(t, bound, history)
				if tc.wantError {
					if !errors.Is(err, app.ErrFileUndeliverable) || strings.Contains(err.Error(), fileKey) || strings.Contains(err.Error(), "token=") {
						t.Fatalf("unsafe or missing file error: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				parts := history[0].UserInputMultiContent
				for j, pos := range []int{1, 3} {
					if k, ok := msg.InputBlobKey(parts[pos]); !ok || k != imageKeys[j] || parts[pos].Image.URL != nil || parts[pos].Image.Base64Data != nil {
						t.Fatalf("image %d history changed", j)
					}
				}
				if k, ok := msg.InputBlobKey(parts[2]); !ok || k != fileKey || parts[2].File.URL != nil || parts[2].File.Base64Data != nil {
					t.Fatal("file history changed")
				}
				up.mu.Lock()
				defer up.mu.Unlock()
				if len(up.requests) != tc.requests {
					t.Fatalf("received %d HTTP requests, want %d", len(up.requests), tc.requests)
				}
				for i, ps := range up.requests {
					if len(ps) != 4 || ps[0].Type != "input_text" || ps[0].Text != "compare" || ps[1].Type != "input_image" || ps[3].Type != "input_image" || ps[2].Type != "input_file" || ps[2].Filename != "doc.pdf" {
						t.Fatalf("request %d lost a part or changed order", i)
					}
					for j, pos := range []int{1, 3} {
						if tc.inlineImages || (i > 0 && !tc.largeImage) {
							if ps[pos].ImageURL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(picturesData[j]) {
								t.Fatalf("request %d lacks inline image %d", i, j)
							}
						} else {
							if ps[pos].ImageURL != up.requests[0][pos].ImageURL {
								t.Fatalf("request %d changed image link %d", i, j)
							}
							checkProjectedBytes(t, keys, ps[pos].ImageURL, picturesData[j])
						}
					}
					if (tc.inlineImages || tc.largeImage) && i > 0 {
						if ps[2].FileURL != "" || ps[2].FileData != "data:application/pdf;base64,"+base64.StdEncoding.EncodeToString(tc.file) {
							t.Fatal("retry lost inline file")
						}
					} else {
						if ps[2].FileData != "" || ps[2].FileURL != up.requests[0][2].FileURL {
							t.Fatalf("request %d changed file representation", i)
						}
						checkProjectedBytes(t, keys, ps[2].FileURL, tc.file)
					}
				}
			})
		})
	}
}
