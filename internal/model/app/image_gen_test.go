package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

func TestCatalogBuiltinImageModelsAndOverlay(t *testing.T) {
	t.Parallel()
	bundle := domain.EmbeddedModelBundle()
	var wantPure, wantMulti int
	for _, m := range bundle.BuiltinModels() {
		eff := bundle.EffectiveCapabilities(m.ID, domain.Capabilities{Limits: domain.Limits{ContextWindow: m.ContextWindow}})
		if !eff.OutputsImage() {
			continue
		}
		if eff.IsPureImage() {
			wantPure++
		} else {
			wantMulti++
		}
	}
	presets := control.DefaultCatalog(nil)
	var sawPure, sawMulti int
	for _, m := range presets {
		if !m.Caps.OutputsImage() {
			continue
		}
		if m.Caps.Limits.ContextWindow != m.ContextWindow {
			t.Errorf("%s: Caps.Limits.ContextWindow = %d, want %d", m.ID, m.Caps.Limits.ContextWindow, m.ContextWindow)
		}
		if m.Caps.ToolsSupported() {
			t.Errorf("%s: want SupportsTools=false for image model, got %+v", m.ID, m.Caps)
		}
		if m.Caps.IsPureImage() {
			sawPure++
		} else {
			sawMulti++
		}
	}
	if sawPure != wantPure || sawMulti != wantMulti || sawPure < 7 || sawMulti < 1 {
		t.Fatalf("built-in image presets = (pure=%d, multimodal=%d), want (%d, %d) with pure>=7 multimodal>=1", sawPure, sawMulti, wantPure, wantMulti)
	}

	// Legacy stored multimodal image row (Out=["text"]) receives read-time overlay
	// across Get, Capabilities and List with zero migration.
	cat := newFakeCatalog()
	chans := newFakeChannels()
	uc := NewCatalog(cat, chans, nil)
	legacy, err := domain.NewCatalogModel("m-legacy", domain.OwnerScope(owner), "Nano Banana 2.1", domain.Capabilities{
		Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityText}},
		Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.SetClientKey("gemini-nano-banana-2.1"); err != nil {
		t.Fatal(err)
	}
	if err := cat.Save(context.Background(), legacy); err != nil {
		t.Fatal(err)
	}

	caps, err := uc.Capabilities(context.Background(), owner, legacy.ID())
	if err != nil {
		t.Fatal(err)
	}
	if caps.Key != "gemini-nano-banana-2.1" || caps.Name != "Nano Banana 2.1" ||
		!slices.Contains(caps.Out, domain.ModalityImage) || caps.SupportsTools || caps.Image == nil {
		t.Fatalf("Capabilities(legacy) = %+v, want key/name + overlaid image capabilities and SupportsTools=false", caps)
	}

	// A text-in pure-image model keeps its declared input: image input is refused.
	t2i, err := uc.CreateModel(context.Background(), CreateModelInput{
		Scope: domain.OwnerScope(owner),
		Key:   "glm-image",
		Name:  "GLM-Image",
		Caps: domain.Capabilities{
			Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}, Out: []domain.Modality{domain.ModalityImage}},
			Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := uc.Capabilities(context.Background(), owner, t2i.ID)
	if err != nil || !slices.Equal(got.In, []domain.Modality{domain.ModalityText}) {
		t.Fatalf("Capabilities(text-in image model).In = %v (%v), want [text]", got.In, err)
	}
}

func TestRouterBindValidatesImageParamsAndForwardsConfig(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
	e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
		Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
	})

	bad := e.spec
	bad.ImageParams = domain.ImageParams{AspectRatio: "1:8"}
	if _, err := e.router.Bind(context.Background(), bad); !errors.Is(err, domain.ErrInvalidImageParams) {
		t.Fatalf("Bind(bad params) = %v, want ErrInvalidImageParams", err)
	}

	good := e.spec
	good.ImageParams = domain.ImageParams{AspectRatio: "16:9", Resolution: "2K", Quality: "high", N: 2}
	b, err := e.router.Bind(context.Background(), good)
	if err != nil {
		t.Fatalf("Bind(good params): %v", err)
	}
	defer b.Release()
	if _, err := b.Model.Generate(context.Background(), []*llm.Message{llm.UserMessage("draw")}); err != nil {
		t.Fatal(err)
	}
	cfg := e.chats.configs[0]
	if cfg.ImageParams != good.ImageParams || cfg.Caps.Image == nil || cfg.FetchImage == nil {
		t.Fatalf("ModelConfig = %+v", cfg)
	}
}

func TestRouterNonIdempotentZeroAutoRetryAfterSentOrFiltered(t *testing.T) {
	t.Parallel()
	t.Run("post-sent 502 ends immediately with 1 upstream request", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		e.sender.script["a"] = failing(10, 502, `{"error":{"message":"bad gateway"}}`)

		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("cat")},
			InternalRun{Spec: CallSpec{Owner: owner, Model: e.spec.Model, Lease: e.spec.Lease, Purpose: PurposeImageTool}, Direct: true})
		if err == nil {
			t.Fatal("expected failure on post-sent 502")
		}
		if ch := e.sender.channels(); len(ch) != 1 || ch[0] != "a" {
			t.Fatalf("upstream calls = %v, want single call to [a] with zero retry/failover", ch)
		}
	})

	t.Run("content filtered protocol error ends immediately with 1 upstream request", func(t *testing.T) {
		e := newBindEnvAt(t, "", domain.FormatGoogle, "a", "b")
		e.routes.model.ClientKey = "gemini-nano-banana-2.1"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gemini-nano-banana-2.1", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		e.chats.genErr = &ProtocolError{Class: domain.FailContentFiltered, Message: "image generation blocked (IMAGE_SAFETY)"}

		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("cat")},
			InternalRun{Spec: CallSpec{Owner: owner, Model: e.spec.Model, Lease: e.spec.Lease, Purpose: PurposeImageTool}, Direct: true})
		var ce *CallError
		if !errors.As(err, &ce) || ce.Class != domain.FailContentFiltered {
			t.Fatalf("err = %v, want CallError(FailContentFiltered)", err)
		}
		if ch := e.sender.channels(); len(ch) != 1 {
			t.Fatalf("upstream calls = %v, want single call", ch)
		}
	})

	t.Run("unbilled 429 still retries and fails over to channel b", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		e.sender.script["a"] = failing(11, 429, `{"error":{"type":"rate_limit_error"}}`)

		got, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("cat")},
			InternalRun{Spec: CallSpec{Owner: owner, Model: e.spec.Model, Lease: e.spec.Lease, Purpose: PurposeImageTool}, Direct: true})
		if err != nil || len(got) == 0 {
			t.Fatalf("expected failover to b on unbilled 429, got err=%v", err)
		}
		if ch := e.sender.channels(); ch[len(ch)-1] != "b" {
			t.Fatalf("channels = %v, want final call on b", ch)
		}
	})
}

func TestRouterImageResponseTimeoutFloor180s(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          10 * time.Second,
			SlowTTFTAuto:      true,
			FirstFrameTimeout: 30 * time.Second,
		})
		// The reply arrives after 150s: past the 10s SlowTTFT and the 30s
		// first-frame and response limits, within the 180s image floor.
		rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 30 * time.Second}}
		e.router = NewRouter(e.routes, e.states, imageUpstream(e, 150*time.Second, 0), e.chats, e.creds, e.images,
			e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()

		out, err := b.Model.Generate(t.Context(), []*llm.Message{llm.UserMessage("4k render")})
		if err != nil || out == nil {
			t.Fatalf("150s image generation failed prematurely under 30s policy: %v", err)
		}
		if len(e.sender.channels()) != 1 {
			t.Fatalf("expected single request, got %v", e.sender.channels())
		}

		// Stream path also honors the 180s floor and suppresses SlowTTFTAuto.
		sr, err := b.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("4k stream render")})
		if err != nil {
			t.Fatalf("150s image stream failed prematurely under 30s policy: %v", err)
		}
		msg, err := sr.Recv()
		sr.Close()
		if err != nil || msg == nil {
			t.Fatalf("150s image stream recv failed: %v", err)
		}
		if len(e.sender.channels()) != 2 {
			t.Fatalf("expected 2 total requests (1 Generate + 1 Stream), got %v", e.sender.channels())
		}
	})
}

// An image call's limits cover its whole reply, body included: an upstream
// that sends 2xx headers and stalls the body ends at the limit, streamed or
// not. A positive limit grants an image call at least the floor; zero stays
// no limit, also for a reply slower than the floor. When the channel's
// first-frame limit and the per-request one end together, the channel's
// names the failure.
func TestRouterImageLimitsCoverStalledReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		image  bool
		stream bool
		// first is the channel's first-frame limit, response the per-request
		// one.
		first, response time.Duration
		reply           time.Duration // when the reply arrives; zero: the body never does
		want            error
		at              time.Duration
	}{
		{name: "image response limit below the floor grants the floor", image: true,
			response: 60 * time.Second, want: errResponseTimeout, at: imageTimeFloor},
		{name: "image response limit above the floor is kept", image: true,
			response: 240 * time.Second, want: errResponseTimeout, at: 240 * time.Second},
		{name: "image without a first-frame or response limit is not capped", image: true,
			reply: 300 * time.Second, at: 300 * time.Second},
		{name: "image first-frame and response limits floored together end as a first-frame timeout", image: true,
			first: 60 * time.Second, response: 60 * time.Second, want: errFirstFrameTimeout, at: imageTimeFloor},
		{name: "streamed image first-frame limit below the floor grants the floor", image: true, stream: true,
			first: 60 * time.Second, want: errFirstFrameTimeout, at: imageTimeFloor},
		{name: "streamed image response limit below the floor grants the floor", image: true, stream: true,
			response: 60 * time.Second, want: errResponseTimeout, at: imageTimeFloor},
		{name: "text response limit is not floored",
			response: 60 * time.Second, want: errResponseTimeout, at: 60 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a")
				if tc.image {
					e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
					e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
						Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
					})
				}
				e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: tc.first})
				rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: tc.response}}
				e.router = NewRouter(e.routes, e.states, imageUpstream(e, tc.reply, 0), &imageChats{}, e.creds, e.images,
					e.usage.log(), true, WithRetryPolicy(rp), noBackoff)
				b, err := e.router.Bind(t.Context(), e.spec)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Release()

				start := time.Now()
				_, err = callModel(t.Context(), b.Model, tc.stream)
				if at := time.Since(start); !errors.Is(err, tc.want) || at != tc.at {
					t.Fatalf("call ended at %v with %v, want %v at %v", at, err, tc.want, tc.at)
				}
			})
		})
	}
}

// Under the default policies a call has no per-request limit, so a
// non-streamed image call is bounded by the channel's default first-frame
// timeout (which is above imageTimeFloor) until its result is in hand, as a
// streamed one is: an upstream that never answers and one that stalls the
// body after 2xx headers both end at that timeout. A non-streamed text call
// keeps no limit.
func TestRouterGenerateUnderDefaultPolicies(t *testing.T) {
	t.Parallel()
	defaultLimit := domain.DefaultRoutingPolicy().FirstFrameTimeout
	for _, tc := range []struct {
		name     string
		image    bool
		upstream func(*bindEnv) egress.Sender
		want     error
		at       time.Duration
	}{
		{name: "image upstream that never answers ends at the default timeout", image: true,
			upstream: func(e *bindEnv) egress.Sender { e.sender.script["a"] = []reply{{hang: true}}; return e.sender },
			want:     errFirstFrameTimeout, at: defaultLimit},
		{name: "image body stalled after 2xx headers ends at the default timeout", image: true,
			upstream: func(e *bindEnv) egress.Sender { return imageUpstream(e, 0, 0) },
			want:     errFirstFrameTimeout, at: defaultLimit},
		{name: "text reply slower than the default timeout is not cut",
			upstream: func(e *bindEnv) egress.Sender { return imageUpstream(e, defaultLimit+time.Minute, 0) },
			at:       defaultLimit + time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a")
				if tc.image {
					e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
					e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
						Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
					})
				}
				e.router = NewRouter(e.routes, e.states, tc.upstream(e), &imageChats{}, e.creds, e.images,
					e.usage.log(), true, noBackoff)
				b, err := e.router.Bind(t.Context(), e.spec)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Release()

				start := time.Now()
				_, err = callModel(t.Context(), b.Model, false)
				if at := time.Since(start); !errors.Is(err, tc.want) || at != tc.at {
					t.Fatalf("call ended at %v with %v, want %v at %v", at, err, tc.want, tc.at)
				}
			})
		})
	}
}

// callModel asks m to draw, through Stream when stream is set, and answers
// the reply's content.
func callModel(ctx context.Context, m llm.ToolCallingChatModel, stream bool) (string, error) {
	in := []*llm.Message{llm.UserMessage("draw")}
	if !stream {
		out, err := m.Generate(ctx, in)
		if err != nil {
			return "", err
		}
		return out.Content, nil
	}
	sr, err := m.Stream(ctx, in)
	if err != nil {
		return "", err
	}
	defer sr.Close()
	var content strings.Builder
	for {
		msg, err := sr.Recv()
		if err == io.EOF {
			return content.String(), nil
		}
		if err != nil {
			return "", err
		}
		content.WriteString(msg.Content)
	}
}

// imageUpstream answers e's channel "a" with a 200 reply after reply (zero:
// 200 headers at once and a body that never comes), and an image URL
// download, which carries no channel, with a PNG after download. A request
// whose context ends first fails.
func imageUpstream(e *bindEnv, reply, download time.Duration) *customSender {
	s := newCustomSender(e.sender)
	s.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
		egress.ObservationFrom(ctx).RecordWrote(time.Now())
		body := func(yield func([]byte, error) bool) { yield([]byte("drawn"), nil) }
		if reply == 0 {
			body = func(yield func([]byte, error) bool) {
				<-ctx.Done()
				yield(nil, context.Cause(ctx))
			}
		} else if err := waitVirtual(ctx, reply); err != nil {
			return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: err}
		}
		return &egress.Response{Status: http.StatusOK, Header: http.Header{}, Body: body}, nil
	}
	s.handlers[""] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
		if err := waitVirtual(ctx, download); err != nil {
			return nil, err
		}
		png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
		body := func(yield func([]byte, error) bool) { yield(png, nil) }
		return &egress.Response{Status: http.StatusOK, Header: http.Header{}, Body: body}, nil
	}
	return s
}

func TestRouterRunInternalEmptyBranchPreservesMainLiveAndRoutes(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	mainBound, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer mainBound.Release()
	beforeLive := e.router.live.get(e.spec.Branch)
	if beforeLive == nil {
		t.Fatal("main branch call not registered in liveCalls")
	}

	toolSpec := e.spec
	toolSpec.Branch = ""
	toolSpec.Purpose = PurposeImageTool
	if _, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("draw")},
		InternalRun{Spec: toolSpec, Direct: true}); err != nil {
		t.Fatal(err)
	}
	if afterLive := e.router.live.get(e.spec.Branch); afterLive != beforeLive {
		t.Fatal("RunInternal with empty Branch clobbered main branch liveCalls entry")
	}
	if e.states.saves != 0 {
		t.Fatalf("RunInternal with empty Branch wrote %d route states, want 0", e.states.saves)
	}
}

func TestMediaResolvesAssistantGenMultiContentAndPureImageInlines(t *testing.T) {
	t.Parallel()
	img := &fakeImages{}
	gen := llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageOutputImage{
		MessagePartCommon: llm.MessagePartCommon{MIMEType: "image/png"},
	}}
	msg.SetOutputBlobKey(&gen, "gen-1.png")
	assistantMsg := &llm.Message{
		Role: llm.Assistant,
		AssistantGenMultiContent: []llm.MessageOutputPart{
			{Type: llm.ChatMessagePartTypeText, Text: "drawn"},
			gen,
		},
	}

	// Google format (ImageURL=false) inlines AssistantGenMultiContent blobs.
	clGoogle := &call{r: &Router{images: img, publicURL: true}, spec: CallSpec{Owner: owner}}
	out, linked, err := clGoogle.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, []*llm.Message{assistantMsg})
	if err != nil {
		t.Fatal(err)
	}
	p := out[0].AssistantGenMultiContent[1].Image
	if linked || p.URL != nil || p.Base64Data == nil || *p.Base64Data != b64("gen-1.png") {
		t.Fatalf("assistant blob = %+v (linked=%v), want inlined", p.MessagePartCommon, linked)
	}
	if _, ok := msg.OutputBlobKey(out[0].AssistantGenMultiContent[1]); ok {
		t.Fatal("prepared assistant image still carries its internal blob key")
	}
	// Original message unchanged.
	if k, ok := msg.OutputBlobKey(assistantMsg.AssistantGenMultiContent[1]); !ok || k != "gen-1.png" ||
		assistantMsg.AssistantGenMultiContent[1].Image.Base64Data != nil {
		t.Fatal("input assistant message mutated")
	}

	// Pure-image OpenAI/NewAPI forces inline bytes even with publicURL=true (for multipart edits).
	img2 := &fakeImages{}
	clPure := &call{
		r:    &Router{images: img2, publicURL: true},
		spec: CallSpec{Owner: owner},
		caps: domain.Capabilities{Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityImage}}},
	}
	outPure, linkedPure, err := clPure.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, blobMessages())
	if err != nil {
		t.Fatal(err)
	}
	up := outPure[0].UserInputMultiContent[1].Image
	if linkedPure || up.URL != nil || up.Base64Data == nil || img2.signs != 0 || img2.reads != 1 {
		t.Fatalf("pure-image multipart ref = %+v linked=%v signs=%d reads=%d, want inline bytes", up.MessagePartCommon, linkedPure, img2.signs, img2.reads)
	}

	// Pure-image reference read failure MUST return an error (never clear URL and silently downgrade to T2I).
	imgErr := &fakeImages{missing: map[string]bool{"img1": true}}
	clStrict := &call{
		r:    &Router{images: imgErr, publicURL: true},
		spec: CallSpec{Owner: owner},
		caps: domain.Capabilities{Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityImage}}},
	}
	if _, _, err := clStrict.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, blobMessages()); err == nil {
		t.Fatal("pure-image prepare swallowed reference image read error instead of failing")
	}
}

func TestRouterNonIdempotent502QuotaBodyAndSwitchAfterSentEndImmediately(t *testing.T) {
	t.Parallel()
	t.Run("post-sent 502 with rate_limit_error body still ends immediately", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		e.sender.script["a"] = failing(10, 502, `{"error":{"type":"rate_limit_error","message":"insufficient_quota"}}`)

		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("cat")},
			InternalRun{Spec: CallSpec{Owner: owner, Model: e.spec.Model, Lease: e.spec.Lease, Purpose: PurposeImageTool}, Direct: true})
		if err == nil {
			t.Fatal("expected failure on post-sent 502 with rate-limit body")
		}
		if ch := e.sender.channels(); len(ch) != 1 || ch[0] != "a" {
			t.Fatalf("upstream calls = %v, want single call to [a]", ch)
		}
	})

	t.Run("manual SwitchNow after Sent on non-idempotent model does not resend", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
			e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
				Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			})
			e.sender.script["a"] = []reply{{hang: true}}
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()

			done := make(chan error, 1)
			go func() {
				_, gerr := b.Model.Generate(t.Context(), []*llm.Message{llm.UserMessage("cat")})
				done <- gerr
			}()
			synctest.Wait()
			// Request has been sent to channel "a"; manual SwitchNow must abort with Verdict: End.
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", "b"); err != nil {
				t.Fatal(err)
			}
			gerr := <-done
			if gerr == nil {
				t.Fatal("expected error after SwitchNow")
			}
			if b.Failover.ShouldFailover(t.Context(), nil, gerr) {
				t.Fatalf("ShouldFailover = true after SwitchNow on sent non-idempotent call; must be false")
			}
			if ch := e.sender.channels(); len(ch) != 1 || ch[0] != "a" {
				t.Fatalf("upstream calls = %v, want single call to [a]", ch)
			}
		})
	})

	t.Run("inner group Stop on unbilled 429 fails over to backup public channel", func(t *testing.T) {
		e := newBindEnv(t, "backup")
		e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
		e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
			Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		})
		list := []SystemListing{{Model: "gpt-image-2.6-sunburst"}}
		inner := domain.RetryPolicy{MaxRetries: 0}
		sys, err := NewSystemChannels([]SystemChannel{{ID: "public-group", Models: list, Retry: &inner, Sources: []SystemChannel{
			{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("k1"), Models: list},
		}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Put group first, user's backup channel second.
		e.routes.order = []domain.ChannelID{domain.ChannelID(sys.Keys()[0]), "backup"}
		for _, key := range firstGroupSourceKeys(sys) {
			e.sender.script[key] = failing(20, 429, `{"error":{"type":"rate_limit_error"}}`)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
			noBackoff, WithSystem(sys))

		got, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("cat")},
			InternalRun{Spec: CallSpec{Owner: owner, Model: e.spec.Model, Lease: e.spec.Lease, Purpose: PurposeImageTool}, Direct: true})
		if err != nil || len(got) == 0 {
			t.Fatalf("expected outer failover to backup channel after inner unbilled 429 Stop, got err=%v", err)
		}
		ch := e.sender.channels()
		if ch[len(ch)-1] != "backup" {
			t.Fatalf("channels = %v, want final call on backup", ch)
		}
	})
}

// A reply read in full is paid for: downloading its image URLs is bounded by
// the download's own timeout and a stop, not by the first-frame limit,
// response limit it outlasts, streamed or not.
func TestRouterImageDownloadAfterReplyOutlastsLimits(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a")
				e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
				e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
					Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
				})
				// Every limit grants the 180s floor; the reply takes 170s of
				// it and downloading its image 30s more.
				e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
				rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 30 * time.Second}}
				e.router = NewRouter(e.routes, e.states, imageUpstream(e, 170*time.Second, 30*time.Second), &imageChats{},
					e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)
				b, err := e.router.Bind(t.Context(), e.spec)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Release()

				start := time.Now()
				got, err := callModel(t.Context(), b.Model, stream)
				if at := time.Since(start); err != nil || got != "image/png" || at != 200*time.Second {
					t.Fatalf("call = (%q, %v) at %v, want the downloaded image at 200s", got, err, at)
				}
			})
		})
	}
}

// imageChats builds clients that work as the image protocols do: Generate
// reads the whole reply, downloads an image URL with FetchImage and answers
// its MIME type; Stream runs Generate and replays its result as a stream.
type imageChats struct{ fakeChats }

func (c *imageChats) New(ctx context.Context, f domain.Format, cfg ModelConfig, rt http.RoundTripper) (llm.ToolCallingChatModel, error) {
	m, err := c.fakeChats.New(ctx, f, cfg, rt)
	if err != nil {
		return nil, err
	}
	return imageClient{ToolCallingChatModel: m, fetch: cfg.FetchImage}, nil
}

type imageClient struct {
	llm.ToolCallingChatModel
	fetch func(context.Context, string) ([]byte, string, error)
}

func (c imageClient) Generate(ctx context.Context, in []*llm.Message, opts ...llm.ModelOption) (*llm.Message, error) {
	out, err := c.ToolCallingChatModel.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	_, mime, err := c.fetch(ctx, "https://img.example/out.png")
	if err != nil {
		return nil, err
	}
	out.Content = mime
	return out, nil
}

func (c imageClient) Stream(ctx context.Context, in []*llm.Message, opts ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	out, err := c.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return llm.StreamReaderFromArray([]*llm.Message{out}), nil
}

func TestRouterMachineLocationDisablesServerFetchImageAndNoToolsOnMultimodal(t *testing.T) {
	t.Parallel()
	e := newBindEnvAt(t, "", domain.FormatOpenAI, "mch")
	e.routes.model.ClientKey = "gemini-nano-banana-2.1"
	e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gemini-nano-banana-2.1", domain.Capabilities{
		Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
	})
	ch := e.routes.chans["mch"]
	ch.Location = domain.Location{Kind: egressdomain.LocationMachine, Machine: "mac-1"}
	e.routes.chans["mch"] = ch

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	withTools, err := b.Model.WithTools([]*llm.ToolInfo{{Name: "Read", Desc: "read"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withTools.Generate(context.Background(), []*llm.Message{llm.UserMessage("draw")}); err != nil {
		t.Fatal(err)
	}
	if e.chats.configs[0].FetchImage != nil {
		t.Fatal("LocationMachine candidate must have nil FetchImage (inline-only)")
	}
	if e.chats.tools != 0 {
		t.Fatalf("multimodal SupportsTools=false model called WithTools %d times, want 0", e.chats.tools)
	}
}
