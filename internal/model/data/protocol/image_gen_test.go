package protocol_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

var (
	samplePNGBytes  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	sampleWEBPBytes = []byte{'R', 'I', 'F', 'F', 0x10, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
)

func TestGoogleImageConfigSentOnlyWhenOutputsImageAndParamsSet(t *testing.T) {
	t.Parallel()
	t.Run("multimodal image with params", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiOK))
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{
			In:  []domain.Modality{domain.ModalityText, domain.ModalityImage},
			Out: []domain.Modality{domain.ModalityText, domain.ModalityImage},
		}}
		cfg.ImageParams = domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi()); err != nil {
			t.Fatal(err)
		}
		req := n.requests()[0]
		if !strings.HasSuffix(req.Path, ":generateContent") {
			t.Fatalf("path = %s, want :generateContent", req.Path)
		}
		check(t, req.Body, []field{
			{[]string{"generationConfig", "imageConfig", "aspectRatio"}, "16:9"},
			{[]string{"generationConfig", "imageConfig", "imageSize"}, "2K"},
			{[]string{"generationConfig", "responseModalities"}, nil},
		})
	})

	t.Run("custom model id with Out=[text,image] forces non-streaming", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiOK))
		cfg := geminiCfg("custom-image-model", "", false)
		cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi()); err != nil {
			t.Fatal(err)
		}
		req := n.requests()[0]
		if !strings.HasSuffix(req.Path, ":generateContent") {
			t.Fatalf("path = %s, want :generateContent", req.Path)
		}
		if at(req.Body, "generationConfig", "imageConfig") != nil {
			t.Fatalf("unexpected imageConfig when params zero: %s", req.Raw)
		}
	})

	t.Run("text-only model never sends imageConfig", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiOK))
		cfg := geminiCfg("gemini-3.8-flash", "", false)
		cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText}}}
		cfg.ImageParams = domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi()); err != nil {
			t.Fatal(err)
		}
		if at(n.requests()[0].Body, "generationConfig", "imageConfig") != nil {
			t.Fatalf("text model sent imageConfig: %s", n.requests()[0].Raw)
		}
	})
}

func TestGoogleHTTP200ImageSafetyAndRecitationFiltered(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"image_safety", `{"candidates":[{"finishReason":"IMAGE_SAFETY"}]}`},
		{"image_recitation", `{"candidates":[{"finishReason":"IMAGE_RECITATION"}]}`},
		{"prompt_block", `{"promptFeedback":{"blockReason":"SAFETY"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := newNative(t, geminiJSON(tc.body))
			cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
			cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}}
			_, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
			var pe *app.ProtocolError
			if !errors.As(err, &pe) || pe.Class != domain.FailContentFiltered {
				t.Fatalf("err = %v, want ProtocolError(FailContentFiltered)", err)
			}
		})
	}

	// Plain-text Gemini models MUST NOT be reclassified by checkGeminiImageBlocked (Redline 11).
	t.Run("text-only model keeps legacy SAFETY handling without ProtocolError", func(t *testing.T) {
		n := newNative(t, geminiJSON(`{"candidates":[{"finishReason":"SAFETY"}]}`))
		cfg := geminiCfg("gemini-3.8-flash", "", false)
		cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText}}}
		_, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
		var pe *app.ProtocolError
		if errors.As(err, &pe) {
			t.Fatalf("plain-text Gemini model unexpectedly classified as ProtocolError: %+v", pe)
		}
	})
}

func TestGoogleThoughtImageFilterEnforces24MiBLimit(t *testing.T) {
	t.Parallel()
	t.Run("200 application/json over 24 MiB", func(t *testing.T) {
		oversized := `{"candidates":[{"content":{"role":"model","parts":[{"text":"` + strings.Repeat("a", (24<<20)+1024) + `"}]}}]}`
		n := newNative(t, geminiJSON(oversized))
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		_, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "24 MiB") {
			t.Fatalf("err = %v, want 24 MiB ProtocolError", err)
		}
	})

	t.Run("non-200 or non-JSON response also bounded to 24 MiB", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			chunk := bytes.Repeat([]byte("X"), 1<<20)
			for range 25 {
				_, _ = w.Write(chunk)
			}
		}))
		defer srv.Close()
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		cfg.BaseURL = srv.URL
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatGoogle, cfg)
		_, err := a.client.Generate(t.Context(), hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "24 MiB") {
			t.Fatalf("non-200 >24 MiB err = %v, want 24 MiB ProtocolError", err)
		}
	})
}

func TestOpenRouterMultimodalModalitiesAndExtractImagesFix(t *testing.T) {
	t.Parallel()
	b64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
	reply := `{"id":"gen-1","object":"chat.completion","model":"google/gemini-nano-banana-2.1",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"Painted it.",` +
		`"images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64 + `"}}]},` +
		`"finish_reason":"stop"}]}`

	n := newNative(t, wireReply{Type: "application/json", Body: reply})
	cfg := app.ModelConfig{
		Upstream:    "google/gemini-nano-banana-2.1",
		Caps:        domain.Capabilities{Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}},
		ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"},
	}
	got, err := call(t, n.attempt(domain.FormatOpenRouter, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	req := n.requests()[0]
	check(t, req.Body, []field{
		{[]string{"modalities"}, []any{"image", "text"}},
		{[]string{"image_config", "aspect_ratio"}, "16:9"},
		{[]string{"image_config", "image_size"}, "2K"},
	})
	if got.Content != "Painted it." {
		t.Fatalf("Content = %q, want %q", got.Content, "Painted it.")
	}
	if len(got.AssistantGenMultiContent) != 1 {
		t.Fatalf("parts = %+v, want single deduplicated image part", got.AssistantGenMultiContent)
	}
	p := got.AssistantGenMultiContent[0]
	if p.Type != schema.ChatMessagePartTypeImageURL || p.Image == nil || p.Image.Base64Data == nil || *p.Image.Base64Data != b64 || p.Image.MIMEType != "image/png" {
		t.Fatalf("image part = %+v", p)
	}
}

func TestOpenRouterStreamOutputsImageNonStreamingAndDownloadsURL(t *testing.T) {
	t.Parallel()
	reply := `{"id":"1","object":"chat.completion","model":"google/gemini-nano-banana-2.1",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"Here is the cat.",` +
		`"images":[{"type":"image_url","image_url":{"url":"https://cdn.example.com/cat.webp"}}]},` +
		`"finish_reason":"stop"}]}`
	n := newNative(t, wireReply{Type: "application/json", Body: reply})
	fetched := ""
	cfg := app.ModelConfig{
		Upstream: "google/gemini-nano-banana-2.1",
		Caps:     domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}},
		FetchImage: func(_ context.Context, rawURL string) ([]byte, string, error) {
			fetched = rawURL
			return sampleWEBPBytes, "image/webp", nil
		},
	}
	got, err := call(t, n.attempt(domain.FormatOpenRouter, cfg), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	if n.requests()[0].Body["stream"] == true {
		t.Fatalf("OutputsImage on OpenRouter must use non-streaming Generate, got body: %s", n.requests()[0].Raw)
	}
	if fetched != "https://cdn.example.com/cat.webp" {
		t.Fatalf("fetched = %q", fetched)
	}
	if got.Content != "Here is the cat." {
		t.Fatalf("Content = %q, want full non-duplicated text", got.Content)
	}
	if len(got.AssistantGenMultiContent) != 1 || got.AssistantGenMultiContent[0].Type != schema.ChatMessagePartTypeImageURL {
		t.Fatalf("parts = %+v", got.AssistantGenMultiContent)
	}
	img := got.AssistantGenMultiContent[0].Image
	if img.URL != nil || img.Base64Data == nil || img.MIMEType != "image/webp" {
		t.Fatalf("downloaded image = %+v", img)
	}
}

func TestOpenRouterPureImageEndpointContract(t *testing.T) {
	t.Parallel()
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/or.webp","revised_prompt":"a cozy cabin"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30,"generated_images":1}}`))
	}))
	defer srv.Close()

	up := &upstream{hc: srv.Client()}
	refB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
	cfg := app.ModelConfig{
		BaseURL:     srv.URL + "/api/v1",
		Upstream:    "openai/gpt-image-2.6-sunburst",
		Caps:        domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{}),
		ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K", Quality: "high", Background: "transparent", N: 2},
		FetchImage: func(_ context.Context, rawURL string) ([]byte, string, error) {
			if rawURL != "https://cdn.example.com/or.webp" {
				t.Fatalf("unexpected url %q", rawURL)
			}
			return sampleWEBPBytes, "image/webp", nil
		},
	}
	a := newRawAttempt(t, up, domain.FormatOpenRouter, cfg)
	in := []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: "cabin in snow"},
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &refB64, MIMEType: "image/png"},
			}},
		},
	}}
	got, err := a.client.Generate(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/images" {
		t.Fatalf("path = %q, want /api/v1/images", gotPath)
	}
	if gotBody["aspect_ratio"] != "16:9" || gotBody["resolution"] != "2K" ||
		gotBody["quality"] != "high" || gotBody["background"] != "transparent" || gotBody["n"] != float64(2) {
		t.Fatalf("body = %v", gotBody)
	}
	if _, hasRespFmt := gotBody["response_format"]; hasRespFmt {
		t.Fatalf("must not send response_format: %v", gotBody)
	}
	refs, _ := gotBody["input_references"].([]any)
	if len(refs) != 1 || !strings.HasPrefix(refs[0].(string), "data:image/png;base64,") {
		t.Fatalf("input_references = %v", refs)
	}
	meta := app.ImageReplyOf(got)
	if meta.GeneratedImages != 1 || meta.RevisedPrompt != "a cozy cabin" {
		t.Fatalf("meta = %+v", meta)
	}
	// Reply metadata survives wire encoding with zero dropped extras.
	back := committed(t, got)
	if app.ImageReplyOf(back).RevisedPrompt != "a cozy cabin" {
		t.Fatalf("round-tripped meta lost: %+v", back.Extra)
	}
}

func TestPureImageGenerationsJSONContract(t *testing.T) {
	t.Parallel()
	webpB64 := base64.StdEncoding.EncodeToString(sampleWEBPBytes)
	for _, tc := range []struct {
		name             string
		format           domain.Format
		modelKey         string
		params           domain.ImageParams
		wantSize         any
		wantOutputFormat any
		wantN            any
		wantBG           any
	}{
		{
			name:             "non-transparent prefers webp and resolves size",
			format:           domain.FormatOpenAI,
			modelKey:         "gpt-image-2.6-sunburst",
			params:           domain.ImageParams{AspectRatio: "16:9", Resolution: "2K", Quality: "high", N: 2},
			wantSize:         "2560x1440",
			wantOutputFormat: "webp",
			wantN:            float64(2),
		},
		{
			name:             "transparent omits webp default",
			format:           domain.FormatNewAPI,
			modelKey:         "gpt-image-2.6-sunburst",
			params:           domain.ImageParams{AspectRatio: "1:1", Resolution: "1K", Background: "transparent"},
			wantSize:         "1024x1024",
			wantOutputFormat: nil,
			wantBG:           "transparent",
		},
		{
			name:             "fixed preset size omits output_format and n when max_n=1",
			format:           domain.FormatOpenAI,
			modelKey:         "glm-image",
			params:           domain.ImageParams{AspectRatio: "16:9", N: 1},
			wantSize:         "1728x960",
			wantOutputFormat: nil,
			wantN:            nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &gotBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + webpB64 + `","revised_prompt":"refined"}],"usage":{"input_tokens":12,"output_tokens":100,"total_tokens":112,"generated_images":1}}`))
			}))
			defer srv.Close()

			eff := domain.EmbeddedModelBundle().EffectiveCapabilities(tc.modelKey, domain.Capabilities{
				Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			})
			cfg := app.ModelConfig{
				BaseURL:     srv.URL + "/v1",
				Upstream:    tc.modelKey,
				Caps:        eff,
				ImageParams: tc.params,
			}
			a := newRawAttempt(t, &upstream{hc: srv.Client()}, tc.format, cfg)
			got, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("a mountain")})
			if err != nil {
				t.Fatal(err)
			}
			if gotPath != "/v1/images/generations" {
				t.Fatalf("path = %q", gotPath)
			}
			check(t, gotBody, []field{
				{[]string{"size"}, tc.wantSize},
				{[]string{"aspect_ratio"}, nil},
				{[]string{"response_format"}, nil},
				{[]string{"output_format"}, tc.wantOutputFormat},
				{[]string{"n"}, tc.wantN},
				{[]string{"background"}, tc.wantBG},
			})
			if len(got.AssistantGenMultiContent) != 1 || got.AssistantGenMultiContent[0].Image.MIMEType != "image/webp" {
				t.Fatalf("parts = %+v", got.AssistantGenMultiContent)
			}
			if meta := app.ImageReplyOf(got); meta.GeneratedImages != 1 || meta.RevisedPrompt != "refined" {
				t.Fatalf("meta = %+v", meta)
			}
			if got.ResponseMeta == nil || got.ResponseMeta.Usage == nil || got.ResponseMeta.Usage.TotalTokens != 112 {
				t.Fatalf("usage = %+v", got.ResponseMeta)
			}
		})
	}
}

func TestPureImageEditsMultipartContract(t *testing.T) {
	t.Parallel()
	pngB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
	webpB64 := base64.StdEncoding.EncodeToString(sampleWEBPBytes)

	var (
		gotPath  string
		gotCT    string
		gotForm  map[string][]string
		gotFiles map[string][]string // fieldName -> []partContentType
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		_, params, err := mime.ParseMediaType(gotCT)
		if err != nil {
			t.Errorf("ParseMediaType: %v", err)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		gotForm = map[string][]string{}
		gotFiles = map[string][]string{}
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				return
			}
			b, _ := io.ReadAll(p)
			if p.FileName() != "" {
				gotFiles[p.FormName()] = append(gotFiles[p.FormName()], p.Header.Get("Content-Type"))
			} else {
				gotForm[p.FormName()] = append(gotForm[p.FormName()], string(b))
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + webpB64 + `"}]}`))
	}))
	defer srv.Close()

	eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
		Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
	})
	cfg := app.ModelConfig{
		BaseURL:     srv.URL + "/v1",
		Upstream:    "gpt-image-2.6-sunburst",
		Caps:        eff,
		ImageParams: domain.ImageParams{AspectRatio: "3:2", Resolution: "1K", Quality: "medium"},
	}
	a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, cfg)
	in := []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: "merge these"},
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &pngB64, MIMEType: "image/png"},
			}},
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &webpB64, MIMEType: "image/webp"},
			}},
		},
	}}
	if _, err := a.client.Generate(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/images/edits" || !strings.HasPrefix(gotCT, "multipart/form-data;") {
		t.Fatalf("path=%q ct=%q", gotPath, gotCT)
	}
	if gotForm["size"][0] != "1536x1024" || gotForm["output_format"][0] != "webp" || len(gotForm["response_format"]) != 0 {
		t.Fatalf("form = %v", gotForm)
	}
	if got := gotFiles["image[]"]; len(got) != 2 || got[0] != "image/png" || got[1] != "image/webp" {
		t.Fatalf("file parts = %v, want image[] with [image/png, image/webp]", gotFiles)
	}
}

func TestPureImageRejectsEndpointFullAndTextOnlyRefs(t *testing.T) {
	t.Parallel()
	eff := domain.EmbeddedModelBundle().EffectiveCapabilities("glm-image", domain.Capabilities{
		Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
	})
	// EndpointFull is refused on pure-image models.
	cfgFull := app.ModelConfig{
		BaseURL:  "https://api.example.com/v1",
		Endpoint: "https://api.example.com/v1/chat/completions",
		Upstream: "glm-image",
		Caps:     eff,
	}
	if _, err := (protocol.Models{}).New(t.Context(), domain.FormatOpenAI, cfgFull, http.DefaultTransport.(*http.Transport).Clone()); err == nil {
		t.Fatal("expected EndpointFull rejection for pure-image model")
	}

	// Text-only pure-image model rejects reference images pre-flight.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("upstream must not be called when reference images are rejected")
	}))
	defer srv.Close()
	a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
		BaseURL:  srv.URL + "/v1",
		Upstream: "glm-image",
		Caps:     eff,
	})
	pngB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
	_, err := a.client.Generate(t.Context(), []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: "edit"},
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &pngB64, MIMEType: "image/png"},
			}},
		},
	}})
	var pe *app.ProtocolError
	if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest {
		t.Fatalf("err = %v, want ProtocolError(FailBadRequest)", err)
	}
}

func TestPureImageHTTP200BaseRespAndEmptyDataClassified(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		body      string
		wantClass domain.FailureClass
	}{
		{"safety base_resp", `{"base_resp":{"status_code":1,"status_msg":"input sensitive"},"data":[]}`, domain.FailContentFiltered},
		{"rate limit base_resp", `{"base_resp":{"status_code":2,"status_msg":"rate_limit_exceeded"}}`, domain.FailRateLimited},
		{"generic unknown base_resp", `{"base_resp":{"status_code":99,"status_msg":"invalid internal policy state"}}`, domain.FailUnavailable},
		{"empty data", `{"created":1,"data":[]}`, domain.FailContentFiltered},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			cfg := app.ModelConfig{
				BaseURL:  srv.URL + "/v1",
				Upstream: "img-model",
				Caps:     domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}}},
			}
			a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, cfg)
			_, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cat")})
			var pe *app.ProtocolError
			if !errors.As(err, &pe) || pe.Class != tc.wantClass {
				t.Fatalf("err = %v, want ProtocolError(%s)", err, tc.wantClass)
			}
		})
	}
}

func TestPureImageTemporaryURLDownloadRetryAndStreamSimulation(t *testing.T) {
	t.Parallel()
	upstreamCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/temp.png"}]}`))
	}))
	defer srv.Close()

	downloads := 0
	cfg := app.ModelConfig{
		BaseURL:  srv.URL + "/v1",
		Upstream: "img-model",
		Caps:     domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}}},
		FetchImage: func(_ context.Context, rawURL string) ([]byte, string, error) {
			downloads++
			if downloads == 1 {
				return nil, "", &egress.PublicDownloadStatusError{Status: 503}
			}
			return samplePNGBytes, "image/png", nil
		},
	}
	a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, cfg)
	sr, err := a.client.Stream(t.Context(), []*schema.Message{schema.UserMessage("sun")})
	if err != nil {
		t.Fatal(err)
	}
	var frames []*schema.Message
	for {
		f, err := sr.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, f)
	}
	if upstreamCalls != 1 || downloads != 2 {
		t.Fatalf("upstreamCalls=%d downloads=%d, want 1 and 2", upstreamCalls, downloads)
	}
	if frames[0].Extra[msg.UntimedStreamKey] != true {
		t.Fatalf("first frame missing untimed mark: %v", frames[0].Extra)
	}
	got, err := schema.ConcatMessages(frames)
	if err != nil {
		t.Fatal(err)
	}
	if app.ImageReplyOf(got).GeneratedImages != 1 || len(got.AssistantGenMultiContent) != 1 {
		t.Fatalf("streamed reply = %+v", got)
	}
	// Verify FetchImage does NOT retry SSRF blocked errors.
	blockedCalls := 0
	cfgBlocked := cfg
	cfgBlocked.FetchImage = func(_ context.Context, _ string) ([]byte, string, error) {
		blockedCalls++
		return nil, "", &egress.Error{Kind: egress.KindBlocked, Reason: egress.ReasonPrivateNetwork}
	}
	a2 := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, cfgBlocked)
	if _, err := a2.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("sun")}); err == nil {
		t.Fatal("expected blocked download error")
	}
	if blockedCalls != 1 {
		t.Fatalf("blockedCalls = %d, want 1 (must not retry blocked SSRF)", blockedCalls)
	}
}

func TestAssistantImagesCrossOriginAndOtherFormatHoisting(t *testing.T) {
	t.Parallel()
	b64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
	assistantWithImg := func(origin string, sigs [][]byte, calls []schema.ToolCall) *schema.Message {
		extra := map[string]any{}
		if origin != "" {
			extra[msg.OriginKey] = origin
		}
		if sigs != nil {
			extra["gemini_part_signatures"] = sigs
		}
		if len(extra) == 0 {
			extra = nil
		}
		return &schema.Message{
			Role: schema.Assistant,
			AssistantGenMultiContent: []schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "Here is the sketch."},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"},
				}},
			},
			ToolCalls: calls,
			Extra:     extra,
		}
	}

	t.Run("cross-origin google hoists assistant image into next user turn", func(t *testing.T) {
		n := newNative(t, geminiJSON(geminiOK))
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		cfg.Origin = "ch-2/gemini-nano-banana-2.1"
		in := []*schema.Message{
			schema.UserMessage("draw a cat"),
			assistantWithImg("ch-1/gemini-nano-banana-2.1", [][]byte{[]byte("a"), []byte("b")}, nil),
			schema.UserMessage("make it blue"),
		}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, in); err != nil {
			t.Fatal(err)
		}
		contents, _ := n.requests()[0].Body["contents"].([]any)
		if len(contents) != 3 {
			t.Fatalf("contents len = %d, want 3 (no extra user turn): %s", len(contents), n.requests()[0].Raw)
		}
		// Model turn has only text (no unsigned inlineData).
		modelParts := contents[1].(map[string]any)["parts"].([]any)
		if len(modelParts) != 1 || modelParts[0].(map[string]any)["text"] != "Here is the sketch." {
			t.Fatalf("model turn = %v", modelParts)
		}
		// Next user turn carries the hoisted image + original user text.
		userParts := contents[2].(map[string]any)["parts"].([]any)
		hasInline := false
		for _, p := range userParts {
			if p.(map[string]any)["inlineData"] != nil {
				hasInline = true
			}
		}
		if !hasInline {
			t.Fatalf("next user turn missing hoisted image: %v", userParts)
		}
	})

	t.Run("openai hoists assistant image while keeping tool_calls <-> tool adjacency", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`))
		}))
		defer srv.Close()

		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-6.2-astra",
		})
		in := []*schema.Message{
			schema.UserMessage("draw and check"),
			assistantWithImg("ch-1/other", nil, []schema.ToolCall{{
				ID: "call_1", Type: "function", Function: schema.FunctionCall{Name: "check", Arguments: "{}"},
			}}),
			{Role: schema.Tool, ToolCallID: "call_1", ToolName: "check", Content: "ok"},
			schema.UserMessage("looks good"),
		}
		if _, err := a.client.Generate(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		msgs := body["messages"].([]any)
		if len(msgs) != 4 {
			t.Fatalf("messages len = %d, want 4: %v", len(msgs), msgs)
		}
		roles := []string{
			msgs[0].(map[string]any)["role"].(string),
			msgs[1].(map[string]any)["role"].(string),
			msgs[2].(map[string]any)["role"].(string),
			msgs[3].(map[string]any)["role"].(string),
		}
		wantRoles := []string{"user", "assistant", "tool", "user"}
		for i := range wantRoles {
			if roles[i] != wantRoles[i] {
				t.Fatalf("roles = %v, want %v (tool adjacency broken)", roles, wantRoles)
			}
		}
		// Final user message must contain the hoisted image part.
		userContent, _ := msgs[3].(map[string]any)["content"].([]any)
		hasImg := false
		for _, p := range userContent {
			if p.(map[string]any)["type"] == "image_url" {
				hasImg = true
			}
		}
		if !hasImg {
			t.Fatalf("final user message missing hoisted image: %v", msgs[3])
		}
	})

	t.Run("continue tail never fabricates trailing user message", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"continued"},"finish_reason":"stop"}]}`))
		}))
		defer srv.Close()

		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-6.2-astra",
		})
		in := []*schema.Message{
			schema.UserMessage("draw a cat"),
			assistantWithImg("ch-1/other", nil, nil),
		}
		if _, err := a.client.Generate(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		msgs := body["messages"].([]any)
		if len(msgs) != 2 || msgs[1].(map[string]any)["role"] != "assistant" {
			t.Fatalf("tail fabricated a trailing user message: %v", msgs)
		}
	})
}

func TestPureImageEnforcesResponseAndReferenceBounds(t *testing.T) {
	t.Parallel()
	t.Run("rejects JSON envelope over 24 MiB", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"`))
			chunk := bytes.Repeat([]byte("A"), 1<<20)
			for range 25 {
				_, _ = w.Write(chunk)
			}
			_, _ = w.Write([]byte(`"}]}`))
		}))
		defer srv.Close()

		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     eff,
		})
		_, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("giant")})
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "24 MiB") {
			t.Fatalf("err = %v, want 24 MiB ProtocolError", err)
		}
	})

	t.Run("rejects decoded b64_json image over 16 MiB", func(t *testing.T) {
		oversized := append(append([]byte{}, samplePNGBytes...), bytes.Repeat([]byte{0x01}, (16<<20)+16)...)
		b64 := base64.StdEncoding.EncodeToString(oversized)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + b64 + `"}]}`))
		}))
		defer srv.Close()

		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     eff,
		})
		_, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("giant image")})
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "16 MiB") {
			t.Fatalf("err = %v, want 16 MiB ProtocolError", err)
		}
	})

	t.Run("rejects excess reference count and oversized reference bytes pre-flight", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("upstream must not be called when reference limits are exceeded")
		}))
		defer srv.Close()

		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("qwen-image-3.0-pro", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "qwen-image-3.0-pro",
			Caps:     eff,
		})
		smallB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
		// 4 refs exceeds MaxInputImages=3.
		parts := []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "merge"}}
		for range 4 {
			parts = append(parts, schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &smallB64, MIMEType: "image/png"},
				},
			})
		}
		_, err := a.client.Generate(t.Context(), []*schema.Message{{Role: schema.User, UserInputMultiContent: parts}})
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest {
			t.Fatalf("excess refs err = %v, want FailBadRequest", err)
		}

		// 11 MiB ref exceeds MaxInputImageBytes=10 MiB.
		bigB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x02}, 11<<20))
		_, err = a.client.Generate(t.Context(), []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "edit"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &bigB64, MIMEType: "image/png"},
				}},
			},
		}})
		if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest {
			t.Fatalf("oversized ref err = %v, want FailBadRequest", err)
		}

		// Empty reference image part must fail pre-flight (never silently drop into T2I).
		_, err = a.client.Generate(t.Context(), []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "edit"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{}},
			},
		}})
		if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest {
			t.Fatalf("empty ref err = %v, want FailBadRequest", err)
		}

		// Non-image bytes disguised as image/png data URI must be rejected by strict magic-byte sniffing.
		fakeDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("<html>not an image</html>"))
		_, err = a.client.Generate(t.Context(), []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "edit"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{URL: &fakeDataURI, MIMEType: "image/png"},
				}},
			},
		}})
		if !errors.As(err, &pe) || pe.Class != domain.FailBadRequest {
			t.Fatalf("non-image data URI ref err = %v, want FailBadRequest", err)
		}
	})

	t.Run("single reference edit uses singular image field", func(t *testing.T) {
		pngB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
		webpB64 := base64.StdEncoding.EncodeToString(sampleWEBPBytes)
		var fieldNames []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil {
				t.Errorf("ParseMediaType: %v", err)
				return
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					return
				}
				if p.FileName() != "" {
					fieldNames = append(fieldNames, p.FormName())
				}
				_, _ = io.Copy(io.Discard, p)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + webpB64 + `"}]}`))
		}))
		defer srv.Close()

		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     eff,
		})
		_, err := a.client.Generate(t.Context(), []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "edit one"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &pngB64, MIMEType: "image/png"},
				}},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if len(fieldNames) != 1 || fieldNames[0] != "image" {
			t.Fatalf("single ref fieldNames = %v, want [image]", fieldNames)
		}
	})

	t.Run("batch count cap, cumulative 32 MiB cap, strict upstream MIME, and nil FetchImage", func(t *testing.T) {
		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		// 1) Excess items in response rejected BEFORE calling FetchImage.
		downloads := 0
		srvExcess := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/1.png"},{"url":"https://cdn.example.com/2.png"}]}`))
		}))
		defer srvExcess.Close()
		aExcess := newRawAttempt(t, &upstream{hc: srvExcess.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:     srvExcess.URL + "/v1",
			Upstream:    "gpt-image-2.6-sunburst",
			Caps:        eff,
			ImageParams: domain.ImageParams{N: 1},
			FetchImage: func(_ context.Context, _ string) ([]byte, string, error) {
				downloads++
				return samplePNGBytes, "image/png", nil
			},
		})
		if _, err := aExcess.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cat")}); err == nil || downloads != 0 {
			t.Fatalf("excess batch: err=%v downloads=%d, want error with 0 downloads", err, downloads)
		}

		// 2) Cumulative decoded bytes across 3 downloaded images > 32 MiB fails cleanly.
		srvBigBatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/1.png"},{"url":"https://cdn.example.com/2.png"},{"url":"https://cdn.example.com/3.png"}]}`))
		}))
		defer srvBigBatch.Close()
		chunk12M := append(append([]byte{}, samplePNGBytes...), bytes.Repeat([]byte{0x03}, 12<<20)...)
		aBig := newRawAttempt(t, &upstream{hc: srvBigBatch.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:     srvBigBatch.URL + "/v1",
			Upstream:    "gpt-image-2.6-sunburst",
			Caps:        eff,
			ImageParams: domain.ImageParams{N: 3},
			FetchImage: func(_ context.Context, _ string) ([]byte, string, error) {
				return chunk12M, "image/png", nil
			},
		})
		_, err := aBig.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cat")})
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "32 MiB") {
			t.Fatalf("cumulative batch err = %v, want 32 MiB ProtocolError", err)
		}

		// 3) Upstream b64_json containing non-image bytes rejected strictly.
		badB64 := base64.StdEncoding.EncodeToString([]byte("<html>error page</html>"))
		srvBadMIME := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + badB64 + `"}]}`))
		}))
		defer srvBadMIME.Close()
		aBad := newRawAttempt(t, &upstream{hc: srvBadMIME.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srvBadMIME.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     eff,
		})
		if _, err := aBad.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cat")}); !errors.As(err, &pe) || pe.Class != domain.FailUnavailable {
			t.Fatalf("non-image b64 err = %v, want FailUnavailable ProtocolError", err)
		}

		// 4) Nil FetchImage (machine location) refuses URL-only response cleanly.
		srvURL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/1.png"}]}`))
		}))
		defer srvURL.Close()
		aNilFetch := newRawAttempt(t, &upstream{hc: srvURL.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srvURL.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     eff,
		})
		if _, err := aNilFetch.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cat")}); !errors.As(err, &pe) || pe.Class != domain.FailUnavailable {
			t.Fatalf("nil FetchImage err = %v, want FailUnavailable ProtocolError", err)
		}
	})

	t.Run("channel Params defaults cannot overwrite user fields and prompt stays verbatim", func(t *testing.T) {
		webpB64 := base64.StdEncoding.EncodeToString(sampleWEBPBytes)
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + webpB64 + `"}],"usage":{"generated_images":4}}`))
		}))
		defer srv.Close()

		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:  srv.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Params: domain.DialectParams{
				"model":           "hijacked-model",
				"prompt":          "hijacked-prompt",
				"n":               "99",
				"aspect_ratio":    "1:1",
				"response_format": "url",
				"style":           "vivid",
			},
			Caps:        eff,
			ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K", N: 2},
		})
		verbatim := "  keep leading and trailing spaces\n"
		got, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage(verbatim)})
		if err != nil {
			t.Fatal(err)
		}
		if gotBody["model"] != "gpt-image-2.6-sunburst" || gotBody["prompt"] != verbatim ||
			gotBody["n"] != float64(2) || gotBody["size"] != "2560x1440" ||
			gotBody["style"] != "vivid" {
			t.Fatalf("body precedence wrong: %v", gotBody)
		}
		if _, hasAR := gotBody["aspect_ratio"]; hasAR {
			t.Fatalf("aspect_ratio leaked alongside user size: %v", gotBody)
		}
		if _, hasRF := gotBody["response_format"]; hasRF {
			t.Fatalf("response_format leaked: %v", gotBody)
		}
		// Delivered count (1) must NOT be overwritten by upstream usage.generated_images (4).
		if meta := app.ImageReplyOf(got); meta.GeneratedImages != 1 {
			t.Fatalf("GeneratedImages = %d, want actual delivered count 1", meta.GeneratedImages)
		}
	})
}

func TestProtocolContractFixtures(t *testing.T) {
	t.Parallel()
	loadFixture := func(name string) map[string]json.RawMessage {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", "image_gen", name))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("parse fixture %s: %v", name, err)
		}
		if len(doc["doc_url"]) == 0 || len(doc["doc_date"]) == 0 {
			t.Fatalf("fixture %s missing doc_url/doc_date metadata", name)
		}
		return doc
	}

	t.Run("P1 google generateContent fixture", func(t *testing.T) {
		fx := loadFixture("p1_google_generate_content.json")
		eff := domain.EmbeddedModelBundle().EffectiveCapabilities("gemini-nano-banana-2.1", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		n := newNative(t, geminiJSON(string(fx["ok_response"])))
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		cfg.Caps = eff
		cfg.ImageParams = domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"}
		got, err := call(t, n.attempt(domain.FormatGoogle, cfg), true, hi())
		if err != nil {
			t.Fatal(err)
		}
		// Thought draft image was stripped; only text + final signed image remain.
		imgCount := 0
		for _, p := range got.AssistantGenMultiContent {
			if p.Image != nil {
				imgCount++
			}
		}
		if imgCount != 1 {
			t.Fatalf("P1 fixture imgCount = %d, want 1 (draft filtered)", imgCount)
		}

		nBlock := newNative(t, geminiJSON(string(fx["image_safety_response"])))
		_, err = call(t, nBlock.attempt(domain.FormatGoogle, cfg), false, hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || pe.Class != domain.FailContentFiltered {
			t.Fatalf("P1 safety fixture err = %v, want FailContentFiltered", err)
		}
	})

	t.Run("P2 openrouter multimodal and pure-image fixtures", func(t *testing.T) {
		fx := loadFixture("p2_openrouter_image.json")
		mmEff := domain.EmbeddedModelBundle().EffectiveCapabilities("gemini-nano-banana-2.1", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		n := newNative(t, wireReply{Type: "application/json", Body: string(fx["multimodal_response"])})
		got, err := call(t, n.attempt(domain.FormatOpenRouter, app.ModelConfig{
			Upstream:    "google/gemini-nano-banana-2.1",
			Caps:        mmEff,
			ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"},
		}), false, hi())
		if err != nil {
			t.Fatal(err)
		}
		if got.Content != "Painted the requested sunset." || len(got.AssistantGenMultiContent) != 1 || got.AssistantGenMultiContent[0].Type != schema.ChatMessagePartTypeImageURL {
			t.Fatalf("P2 multimodal fixture got = %+v", got)
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(fx["pure_image_response"])
		}))
		defer srv.Close()
		pureEff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatOpenRouter, app.ModelConfig{
			BaseURL:     srv.URL + "/api/v1",
			Upstream:    "openai/gpt-image-2.6-sunburst",
			Caps:        pureEff,
			ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K", Quality: "high", Background: "opaque", N: 2},
			FetchImage: func(_ context.Context, _ string) ([]byte, string, error) {
				return sampleWEBPBytes, "image/webp", nil
			},
		})
		pureGot, err := a.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("cabin")})
		if err != nil {
			t.Fatal(err)
		}
		// Fixture usage says generated_images: 2 but only 1 item delivered; meta must report 1.
		if meta := app.ImageReplyOf(pureGot); meta.GeneratedImages != 1 || meta.RevisedPrompt != "a cozy timber cabin in winter snow" {
			t.Fatalf("P2 pure fixture meta = %+v", meta)
		}
	})

	t.Run("P3 openai generations and edits multipart fixtures", func(t *testing.T) {
		fxGen := loadFixture("p3_openai_generations.json")
		fxEdit := loadFixture("p3_openai_edits_multipart.json")
		pureEff := domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})

		srvGen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(fxGen["ok_response"])
		}))
		defer srvGen.Close()
		aGen := newRawAttempt(t, &upstream{hc: srvGen.Client()}, domain.FormatOpenAI, app.ModelConfig{
			BaseURL:     srvGen.URL + "/v1",
			Upstream:    "gpt-image-2.6-sunburst",
			Caps:        pureEff,
			ImageParams: domain.ImageParams{AspectRatio: "16:9", Resolution: "2K"},
		})
		gotGen, err := aGen.client.Generate(t.Context(), []*schema.Message{schema.UserMessage("mountain")})
		if err != nil {
			t.Fatal(err)
		}
		if app.ImageReplyOf(gotGen).RevisedPrompt != "a snow-dusted mountain peak at dawn" {
			t.Fatalf("P3 gen fixture meta = %+v", app.ImageReplyOf(gotGen))
		}

		srvEdit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/images/edits") || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
				t.Errorf("unexpected edit request: %s %s", r.URL.Path, r.Header.Get("Content-Type"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(fxEdit["ok_response"])
		}))
		defer srvEdit.Close()
		pngB64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
		aEdit := newRawAttempt(t, &upstream{hc: srvEdit.Client()}, domain.FormatNewAPI, app.ModelConfig{
			BaseURL:  srvEdit.URL + "/v1",
			Upstream: "gpt-image-2.6-sunburst",
			Caps:     pureEff,
		})
		gotEdit, err := aEdit.client.Generate(t.Context(), []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "combine"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &pngB64, MIMEType: "image/png"},
				}},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if app.ImageReplyOf(gotEdit).RevisedPrompt != "merged collage with clean edges" {
			t.Fatalf("P3 edit fixture meta = %+v", app.ImageReplyOf(gotEdit))
		}
	})
}

func TestImageGenerationErrorPreservesUsageError(t *testing.T) {
	t.Parallel()

	t.Run("pure_image empty data preserves usage", func(t *testing.T) {
		n := newNative(t, wireReply{
			Type: "application/json",
			Body: `{"data":[],"usage":{"input_tokens":12,"output_tokens":34,"total_tokens":46}}`,
		})
		cfg := app.ModelConfig{
			Upstream: "gpt-image-2.6",
			Caps: domain.Capabilities{
				Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}},
			},
		}
		_, err := call(t, n.attempt(domain.FormatOpenAI, cfg), false, hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || pe.Class != domain.FailContentFiltered {
			t.Fatalf("err = %v, want ProtocolError(FailContentFiltered)", err)
		}
		var ue *app.UsageError
		if !errors.As(err, &ue) {
			t.Fatalf("err = %v, want wrapped *app.UsageError", err)
		}
		if ue.Usage.PromptTokens != 12 || ue.Usage.CompletionTokens != 34 || ue.Usage.TotalTokens != 46 {
			t.Fatalf("UsageError.Usage = %+v, want {12, 34, 46}", ue.Usage)
		}
	})

	t.Run("chat_image verification error preserves usage", func(t *testing.T) {
		b64 := base64.StdEncoding.EncodeToString(samplePNGBytes)
		reply := `{"id":"gen-err","object":"chat.completion","model":"google/gemini-nano-banana-2.1",` +
			`"choices":[{"index":0,"message":{"role":"assistant","content":"two images",` +
			`"images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64 + `"}},` +
			`{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64 + `"}}]},` +
			`"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`
		n := newNative(t, wireReply{Type: "application/json", Body: reply})
		cfg := app.ModelConfig{
			Upstream: "google/gemini-nano-banana-2.1",
			Caps: domain.Capabilities{
				Modalities: domain.Modalities{
					In:  []domain.Modality{domain.ModalityText},
					Out: []domain.Modality{domain.ModalityText, domain.ModalityImage},
				},
			},
		}
		_, err := call(t, n.attempt(domain.FormatOpenRouter, cfg), false, hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) {
			t.Fatalf("err = %v, want ProtocolError", err)
		}
		var ue *app.UsageError
		if !errors.As(err, &ue) {
			t.Fatalf("err = %v, want wrapped *app.UsageError", err)
		}
		if ue.Usage.PromptTokens != 10 || ue.Usage.CompletionTokens != 20 || ue.Usage.TotalTokens != 30 {
			t.Fatalf("UsageError.Usage = %+v, want {10, 20, 30}", ue.Usage)
		}
	})

	t.Run("gemini_image content filter preserves usageMetadata", func(t *testing.T) {
		body := `{"candidates":[{"finishReason":"IMAGE_SAFETY"}],"usageMetadata":{"promptTokenCount":15,"candidatesTokenCount":5,"totalTokenCount":20}}`
		n := newNative(t, geminiJSON(body))
		cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
		cfg.Caps = domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText, domain.ModalityImage}}}
		_, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
		var pe *app.ProtocolError
		if !errors.As(err, &pe) || pe.Class != domain.FailContentFiltered {
			t.Fatalf("err = %v, want ProtocolError(FailContentFiltered)", err)
		}
		var ue *app.UsageError
		if !errors.As(err, &ue) {
			t.Fatalf("err = %v, want wrapped *app.UsageError", err)
		}
		if ue.Usage.PromptTokens != 15 || ue.Usage.CompletionTokens != 5 || ue.Usage.TotalTokens != 20 {
			t.Fatalf("UsageError.Usage = %+v, want {15, 5, 20}", ue.Usage)
		}
	})
}
