package protocol_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// deliveredFormats are images an upstream may deliver; mime is what the
// server names each, "" for a format it refuses.
var deliveredFormats = []struct {
	name string
	body []byte
	mime string
}{
	{"png", samplePNGBytes, "image/png"},
	{"jpeg", []byte("\xFF\xD8\xFF\xE0\x00\x10JFIF\x00"), "image/jpeg"},
	{"gif", []byte("GIF89a\x01\x00\x01\x00\x80\x00"), "image/gif"},
	{"webp", sampleWEBPBytes, "image/webp"},
	{"avif", []byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00mif1"), ""},
	{"bmp", []byte("BM\x46\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00"), ""},
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// publicDownload is FetchImage as a server wires it, the public image
// download, from a CDN that serves body at every URL.
func publicDownload(body []byte, downloads *int) func(context.Context, string) ([]byte, string, error) {
	cdn := &upstream{hc: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}}
	return func(ctx context.Context, rawURL string) ([]byte, string, error) {
		*downloads++
		return egress.DownloadPublicImage(ctx, cdn, rawURL)
	}
}

// checkDelivered: an accepted image is the reply's one image, its bytes
// unchanged and named mime; a refused one fails the call, inline as an
// unavailable upstream, by URL as the download's invalid type without a
// second download.
func checkDelivered(t *testing.T, got *schema.Message, err error, body []byte, mime string, byURL bool, downloads int) {
	t.Helper()
	if mime == "" {
		var pe *app.ProtocolError
		switch {
		case byURL && (!errors.Is(err, egress.ErrPublicImageInvalidType) || downloads != 1):
			t.Fatalf("err = %v after %d downloads, want ErrPublicImageInvalidType after 1", err, downloads)
		case !byURL && (!errors.As(err, &pe) || pe.Class != domain.FailUnavailable):
			t.Fatalf("err = %v, want FailUnavailable ProtocolError", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var imgs []*schema.MessageOutputImage
	for _, p := range got.AssistantGenMultiContent {
		if p.Image != nil {
			imgs = append(imgs, p.Image)
		}
	}
	if len(imgs) != 1 || imgs[0].Base64Data == nil || imgs[0].MIMEType != mime {
		t.Fatalf("images = %+v, want one inline %s", imgs, mime)
	}
	if raw, err := base64.StdEncoding.DecodeString(*imgs[0].Base64Data); err != nil || !bytes.Equal(raw, body) {
		t.Fatalf("image bytes = (%x, %v), want %x", raw, err, body)
	}
}

// deliveries are the two ways an upstream hands an image back.
var deliveries = []struct {
	via   string
	byURL bool
}{{"inline", false}, {"url", true}}

func TestPureImageReplyAcceptsOnlyServerImageFormats(t *testing.T) {
	t.Parallel()
	for _, f := range deliveredFormats {
		for _, d := range deliveries {
			t.Run(f.name+"/"+d.via, func(t *testing.T) {
				item := `{"b64_json":"` + base64.StdEncoding.EncodeToString(f.body) + `"}`
				if d.byURL {
					item = `{"url":"https://cdn.example.com/gen/` + f.name + `"}`
				}
				n := newNative(t, wireReply{Type: "application/json", Body: `{"data":[` + item + `]}`})
				downloads := 0
				got, err := call(t, n.attempt(domain.FormatOpenAI, app.ModelConfig{
					Upstream:   "img-model",
					Caps:       domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}}},
					FetchImage: publicDownload(f.body, &downloads),
				}), false, hi())
				checkDelivered(t, got, err, f.body, f.mime, d.byURL, downloads)
			})
		}
	}
}

func TestOpenRouterReplyAcceptsOnlyServerImageFormats(t *testing.T) {
	t.Parallel()
	for _, f := range deliveredFormats {
		for _, d := range deliveries {
			t.Run(f.name+"/"+d.via, func(t *testing.T) {
				// The data URI's label is the upstream's claim; the bytes name the format.
				u := "data:image/png;base64," + base64.StdEncoding.EncodeToString(f.body)
				if d.byURL {
					u = "https://cdn.example.com/gen/" + f.name
				}
				n := newNative(t, wireReply{Type: "application/json", Body: `{"id":"gen-1","object":"chat.completion","model":"img",` +
					`"choices":[{"index":0,"message":{"role":"assistant","content":"Done.",` +
					`"images":[{"type":"image_url","image_url":{"url":"` + u + `"}}]},"finish_reason":"stop"}]}`})
				downloads := 0
				got, err := call(t, n.attempt(domain.FormatOpenRouter, app.ModelConfig{
					Upstream:   "img",
					Caps:       domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}},
					FetchImage: publicDownload(f.body, &downloads),
				}), false, hi())
				checkDelivered(t, got, err, f.body, f.mime, d.byURL, downloads)
			})
		}
	}
}

// A Gemini reply carries its images inline, whether an image model's whole
// reply or a chat model's stream.
func TestGeminiReplyAcceptsOnlyServerImageFormats(t *testing.T) {
	t.Parallel()
	for _, f := range deliveredFormats {
		for _, d := range []struct {
			method, model string
			reply         func(string) wireReply
		}{
			{"generateContent", "gemini-nano-banana-2.1", geminiJSON},
			{"streamGenerateContent", "gemini-3.8-flash", func(c string) wireReply { return geminiSSE(c) }},
		} {
			t.Run(f.name+"/"+d.method, func(t *testing.T) {
				// The declared type is the upstream's claim, non-canonical for
				// JPEG and wrong for the rest; the bytes name the format.
				n := newNative(t, d.reply(`{"candidates":[{"content":{"role":"model","parts":[{"inlineData":`+
					`{"mimeType":"image/jpg","data":"`+base64.StdEncoding.EncodeToString(f.body)+`"}}]},"finishReason":"STOP"}]}`))
				got, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg(d.model, "", false)), true, hi())
				if p := n.requests()[0].Path; !strings.Contains(p, ":"+d.method) {
					t.Fatalf("reached %s, want %s", p, d.method)
				}
				checkDelivered(t, got, err, f.body, f.mime, false, 0)
			})
		}
	}
}

func TestPureImageReferenceAcceptsOnlyServerImageFormats(t *testing.T) {
	t.Parallel()
	for _, f := range deliveredFormats {
		t.Run(f.name, func(t *testing.T) {
			n := newNative(t, wireReply{Type: "application/json",
				Body: `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(samplePNGBytes) + `"}]}`})
			ref := base64.StdEncoding.EncodeToString(f.body)
			in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "edit"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &ref, MIMEType: "image/png"}}},
			}}}
			_, err := call(t, n.attempt(domain.FormatOpenRouter, app.ModelConfig{
				Upstream: "img",
				Caps: domain.Capabilities{Modalities: domain.Modalities{
					In:  []domain.Modality{domain.ModalityText, domain.ModalityImage},
					Out: []domain.Modality{domain.ModalityImage},
				}},
			}), false, in)
			if f.mime == "" {
				var pe *app.ProtocolError
				if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest || len(n.requests()) != 0 {
					t.Fatalf("err = %v after %d requests, want FailBadRequest before any request", err, len(n.requests()))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			refs, _ := n.requests()[0].Body["input_references"].([]any)
			if len(refs) != 1 || refs[0] != "data:"+f.mime+";base64,"+ref {
				t.Fatalf("input_references = %v, want the reference as %s", refs, f.mime)
			}
		})
	}
}
