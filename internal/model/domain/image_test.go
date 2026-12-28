package domain

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestCapabilitiesModalityPredicatesAndTools(t *testing.T) {
	// Empty Out defaults to text-only with tools enabled.
	empty := Capabilities{Limits: Limits{ContextWindow: 1000, MaxOutput: 100}}
	if !empty.OutputsText() || empty.OutputsImage() || empty.IsPureImage() || !empty.AcceptsImage() || !empty.ToolsSupported() {
		t.Fatalf("empty caps predicates wrong: %+v", empty)
	}

	// Text-only input rejects image input.
	textOnly := Capabilities{
		Modalities: Modalities{In: []Modality{ModalityText}, Out: []Modality{ModalityText}},
		Limits:     Limits{ContextWindow: 1000, MaxOutput: 100},
	}
	if textOnly.AcceptsImage() || !textOnly.ToolsSupported() {
		t.Fatalf("textOnly caps wrong: %+v", textOnly)
	}

	// Pure image disables tools by default.
	pure := Capabilities{
		Modalities: Modalities{In: []Modality{ModalityText, ModalityImage}, Out: []Modality{ModalityImage}},
		Limits:     Limits{ContextWindow: 65536, MaxOutput: 8192},
	}
	if pure.OutputsText() || !pure.OutputsImage() || !pure.IsPureImage() || !pure.AcceptsImage() || pure.ToolsSupported() {
		t.Fatalf("pure image caps wrong: %+v", pure)
	}

	// Multimodal image with explicit SupportsTools=false decouples tools from OutputsText.
	noTools := false
	multi := Capabilities{
		Modalities:    Modalities{In: []Modality{ModalityText, ModalityImage}, Out: []Modality{ModalityText, ModalityImage}},
		SupportsTools: &noTools,
		Limits:        Limits{ContextWindow: 65536, MaxOutput: 8192},
	}
	if !multi.OutputsText() || !multi.OutputsImage() || multi.IsPureImage() || multi.ToolsSupported() {
		t.Fatalf("multimodal no-tools caps wrong: %+v", multi)
	}
}

func TestOfficialImageRegistryReadTimeOverlay(t *testing.T) {
	legacyTextCaps := Capabilities{
		Modalities: Modalities{Out: []Modality{ModalityText}},
		Limits:     Limits{ContextWindow: 65536, MaxOutput: 8192},
	}

	// Legacy multimodal image rows stored with Out=["text"] gain image output,
	// official capabilities, and SupportsTools=false at read time.
	for _, key := range []string{"gemini-nano-banana-3", "gemini-nano-banana-2.1", "gemini-3-pro-image", "google/gemini-nano-banana-3", "google/gemini-nano-banana-2.1"} {
		eff := EmbeddedModelBundle().EffectiveCapabilities(key, legacyTextCaps)
		if !eff.OutputsText() || !eff.OutputsImage() || eff.IsPureImage() {
			t.Errorf("%s: modalities = %+v, want [text,image]", key, eff.Modalities)
		}
		if eff.ToolsSupported() {
			t.Errorf("%s: want SupportsTools=false", key)
		}
		img := eff.Image
		if img == nil || img.MaxN != 1 || img.MaxInputImages != 14 {
			t.Errorf("%s: image caps = %+v", key, img)
		}
		// Multimodal text+image still keeps official thinking ladder.
		if got := EmbeddedModelBundle().OfficialThinkingFor(key, legacyTextCaps); len(got) == 0 {
			t.Errorf("%s: want official thinking ladder for text+image model", key)
		}
	}

	// All 7 pure-image built-in models suppress thinking ladders despite family regex matches.
	pureKeys := []struct {
		key          string
		acceptsImage bool
		maxN         int
		maxIn        int
	}{
		{"gpt-image-2.6-sunburst", true, 4, 16},
		{"gpt-image-2.6-flare", true, 4, 16},
		{"minimax-h3-image", true, 4, 16},
		{"minimax-h3-image-highspeed", true, 4, 16},
		{"glm-image", false, 1, 0},
		{"doubao-seedream-5-5", true, 1, 10},
		{"qwen-image-3.0-pro", true, 4, 3},
	}
	for _, tc := range pureKeys {
		eff := EmbeddedModelBundle().EffectiveCapabilities(tc.key, legacyTextCaps)
		if !eff.IsPureImage() || eff.OutputsText() || !eff.OutputsImage() {
			t.Errorf("%s: want pure image, got %+v", tc.key, eff.Modalities)
		}
		if eff.AcceptsImage() != tc.acceptsImage {
			t.Errorf("%s: AcceptsImage=%v, want %v", tc.key, eff.AcceptsImage(), tc.acceptsImage)
		}
		if eff.ToolsSupported() {
			t.Errorf("%s: pure image must not support tools", tc.key)
		}
		if eff.Image == nil || eff.Image.MaxN != tc.maxN || eff.Image.MaxInputImages != tc.maxIn {
			t.Errorf("%s: image caps = %+v", tc.key, eff.Image)
		}
		if got := EmbeddedModelBundle().OfficialThinkingFor(tc.key, eff); len(got) != 0 {
			t.Errorf("%s: OfficialThinkingFor = %v, want nil", tc.key, got)
		}
		if got := EmbeddedModelBundle().EffectiveThinkingFor(tc.key, eff); len(got.Levels) != 0 || got.Default != "" {
			t.Errorf("%s: EffectiveThinkingFor = %+v, want empty", tc.key, got)
		}
		m, err := NewCatalogModel("m", alice, tc.key, eff)
		if err != nil {
			t.Fatalf("%s: NewCatalogModel: %v", tc.key, err)
		}
		if err := m.SetClientKey(tc.key); err != nil {
			t.Fatalf("%s: SetClientKey: %v", tc.key, err)
		}
		if got := m.Thinking(EmbeddedModelBundle()); len(got.Levels) != 0 || got.Default != "" {
			t.Errorf("%s: CatalogModel.Thinking = %+v, want empty", tc.key, got)
		}
	}
}

func TestValidateImageParams(t *testing.T) {
	caps := EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", Capabilities{}).Image
	if err := ValidateImageParams(ImageParams{}, nil); err != nil {
		t.Fatalf("zero params on non-image model: %v", err)
	}
	if err := ValidateImageParams(ImageParams{AspectRatio: "16:9"}, nil); !errors.Is(err, ErrInvalidImageParams) {
		t.Fatalf("non-zero params on non-image model: %v", err)
	}
	valid := ImageParams{AspectRatio: "16:9", Resolution: "2K", Quality: "xhigh", Background: "transparent", N: 4}
	if err := ValidateImageParams(valid, caps); err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}
	for _, bad := range []ImageParams{
		{AspectRatio: "1:8"},
		{Resolution: "8K"},
		{Quality: "ultra"},
		{Background: "checker"},
		{N: -1},
		{N: 5},
	} {
		if err := ValidateImageParams(bad, caps); !errors.Is(err, ErrInvalidImageParams) {
			t.Errorf("bad params %+v: err = %v, want ErrInvalidImageParams", bad, err)
		}
	}
	// Model with max_n=1 accepts n=1 and rejects n=2.
	single := EmbeddedModelBundle().EffectiveCapabilities("glm-image", Capabilities{}).Image
	if err := ValidateImageParams(ImageParams{AspectRatio: "16:9", N: 1}, single); err != nil {
		t.Fatalf("n=1 on single-output model: %v", err)
	}
	if err := ValidateImageParams(ImageParams{N: 2}, single); !errors.Is(err, ErrInvalidImageParams) {
		t.Fatalf("n=2 on single-output model: %v", err)
	}
}

func TestResolveWireSize(t *testing.T) {
	cases := []struct {
		key  string
		p    ImageParams
		want string
	}{
		{"gpt-image-2.6-sunburst", ImageParams{}, ""},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "3:4"}, "960x1280"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "3:4", Resolution: "1K"}, "960x1280"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "16:9", Resolution: "2K"}, "2560x1440"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "16:9", Resolution: "4K"}, "3840x2160"},
		{"gpt-image-2.6-sunburst", ImageParams{Resolution: "2K"}, "2048x2048"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "1:1", Resolution: "4K"}, "2880x2880"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "3:2", Resolution: "4K"}, "3520x2352"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "2:3", Resolution: "4K"}, "2352x3520"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "4:3", Resolution: "4K"}, "3312x2496"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "3:4", Resolution: "4K"}, "2496x3312"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "4:5", Resolution: "4K"}, "2576x3216"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "5:4", Resolution: "4K"}, "3216x2576"},
		{"gpt-image-2.6-sunburst", ImageParams{AspectRatio: "21:9", Resolution: "4K"}, "3840x1600"},
		{"gpt-image-2.6-flare", ImageParams{AspectRatio: "1:1", Resolution: "4K"}, "2880x2880"},
		{"gpt-image-2.6-flare", ImageParams{AspectRatio: "3:4", Resolution: "4K"}, "2496x3312"},
		{"glm-image", ImageParams{AspectRatio: "16:9"}, "1728x960"},
		{"glm-image", ImageParams{AspectRatio: "1:1"}, "1280x1280"},
		{"qwen-image-3.0-pro", ImageParams{AspectRatio: "16:9", Resolution: "2K"}, "2048x1152"},
		{"qwen-image-3.0-pro", ImageParams{AspectRatio: "3:2", Resolution: "2K"}, "2048x1360"},
		{"doubao-seedream-5-5", ImageParams{Resolution: "2K"}, "2K"},
		{"doubao-seedream-5-5", ImageParams{AspectRatio: "21:9", Resolution: "1K"}, "1536x640"},
	}
	for _, tc := range cases {
		caps := EmbeddedModelBundle().EffectiveCapabilities(tc.key, Capabilities{}).Image
		if got := ResolveWireSize(tc.p, caps); got != tc.want {
			t.Errorf("%s %+v: ResolveWireSize = %q, want %q", tc.key, tc.p, got, tc.want)
		}
	}

	// Verify every ratio x resolution tier for gpt-image-2.6 models stays within
	// the official pixel budget [655360, 8294400], max edge 3840, and step 16.
	// Note: baseSizes' 1K minimum is 983,040 px (21:9), so MinPixels is guarded
	// separately via clampSize below for custom/non-preset ratios.
	for _, key := range []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare"} {
		caps := EmbeddedModelBundle().EffectiveCapabilities(key, Capabilities{}).Image
		if caps.SizeSpec == nil || caps.SizeSpec.MinPixels != 655360 || caps.SizeSpec.MaxPixels != 8294400 {
			t.Fatalf("%s SizeSpec = %+v, want MinPixels=655360 MaxPixels=8294400", key, caps.SizeSpec)
		}
		for _, ar := range caps.AspectRatios {
			for _, res := range caps.Resolutions {
				got := ResolveWireSize(ImageParams{AspectRatio: ar, Resolution: res}, caps)
				w, h, ok := parseDim(got)
				if !ok || w%16 != 0 || h%16 != 0 || max(w, h) > 3840 || w*h < 655360 || w*h > 8294400 {
					t.Errorf("%s (%s, %s) -> %q violates official bounds", key, ar, res, got)
				}
			}
		}
		// Directly exercise clampSize's MinPixels lower-bound scaling.
		w, h := clampSize(512, 512, caps.SizeSpec)
		if w%16 != 0 || h%16 != 0 || w*h < 655360 {
			t.Errorf("%s clampSize(512,512) = %dx%d (%d px), want >= 655360 px aligned to 16", key, w, h, w*h)
		}
	}
}

func parseDim(s string) (int, int, bool) {
	a, b, ok := strings.Cut(s, "x")
	if !ok {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(a)
	h, err2 := strconv.Atoi(b)
	return w, h, err1 == nil && err2 == nil && w > 0 && h > 0
}

func TestFormatSelectionByOutputModality(t *testing.T) {
	// Multi-format channel listing openai before google.
	multiCh, err := NewChannel("relay", alice, "Relay", "https://relay.example/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := multiCh.SetFormats([]Format{FormatOpenAI, FormatOpenAIResponses, FormatAnthropic, FormatGoogle}); err != nil {
		t.Fatal(err)
	}
	oaiCh, err := NewChannel("oai", alice, "OAI", "https://oai.example/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	newapiCh, err := NewChannel("napi", alice, "NewAPI", "https://newapi.example/v1", FormatNewAPI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	anthCh, err := NewChannel("anth", alice, "Anth", "https://anth.example", FormatAnthropic, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	orCh, err := NewChannel("or", alice, "OR", "https://openrouter.ai/api/v1", FormatOpenRouter, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	chans := map[ChannelID]*Channel{"relay": multiCh, "oai": oaiCh, "napi": newapiCh, "anth": anthCh, "or": orCh}
	ready := map[Location]Readiness{server: {Ready: true}}

	// Multimodal image model prioritizes google on multi-format channel, picks openrouter on OR,
	// AND falls back to servable openai/newapi on single-format legacy bindings (zero regression).
	mm, err := NewCatalogModel("m-mm", alice, "MM", Capabilities{
		Modalities: Modalities{Out: []Modality{ModalityText}}, // legacy stored row
		Limits:     Limits{ContextWindow: 65536, MaxOutput: 8192},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mm.SetClientKey("gemini-nano-banana-2.1"); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []ChannelID{"relay", "oai", "napi", "or"} {
		if err := mm.Bind(ModelBinding{Channel: ch, Upstream: "gemini-nano-banana-2.1"}, alice); err != nil {
			t.Fatal(err)
		}
	}
	r, err := resolveCandidates(mm, chans, ready, "alice", kernel.ThinkingHigh)
	if err != nil {
		t.Fatalf("resolveCandidates(mm): %v", err)
	}
	if len(r.Candidates) != 4 ||
		r.Candidates[0].Format != FormatGoogle ||
		r.Candidates[1].Format != FormatOpenAI ||
		r.Candidates[2].Format != FormatNewAPI ||
		r.Candidates[3].Format != FormatOpenRouter {
		t.Fatalf("mm candidates = %+v, want [google, openai, newapi, openrouter]", r.Candidates)
	}

	// Pure image model picks openai on multi-format channel, openrouter on OR, strictly skips anthropic-only, and sends no thinking.
	pure, err := NewCatalogModel("m-pure", alice, "Pure", EmbeddedModelBundle().EffectiveCapabilities("minimax-h3-image", Capabilities{
		Limits: Limits{ContextWindow: 65536, MaxOutput: 8192},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := pure.SetClientKey("minimax-h3-image"); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []ChannelID{"relay", "anth", "or"} {
		if err := pure.Bind(ModelBinding{Channel: ch, Upstream: "MiniMax-H3-Image"}, alice); err != nil {
			t.Fatal(err)
		}
	}
	rp, err := resolveCandidates(pure, chans, ready, "alice", kernel.ThinkingHigh)
	if err != nil {
		t.Fatalf("resolveCandidates(pure): %v", err)
	}
	if len(rp.Candidates) != 2 || rp.Candidates[0].Format != FormatOpenAI || rp.Candidates[1].Format != FormatOpenRouter {
		t.Fatalf("pure candidates = %+v, want [openai, openrouter]", rp.Candidates)
	}
	if !slices.Contains(rp.Skipped, Skipped{Channel: "anth", Reason: SkipFormat}) {
		t.Fatalf("pure skipped = %+v, want anth SkipFormat", rp.Skipped)
	}
	if rp.Thinking != "" || rp.Candidates[0].Thinking != "" || rp.Candidates[0].Family.Name != "" {
		t.Fatalf("pure image carried thinking/family: %+v", rp.Candidates[0])
	}
	// PureImageInlineRef trait identifies multipart formats without hardcoding format names in app.
	if !TraitsOf(FormatOpenAI).PureImageInlineRef || !TraitsOf(FormatNewAPI).PureImageInlineRef || TraitsOf(FormatOpenRouter).PureImageInlineRef {
		t.Fatalf("PureImageInlineRef traits wrong: openai=%v newapi=%v openrouter=%v",
			TraitsOf(FormatOpenAI).PureImageInlineRef, TraitsOf(FormatNewAPI).PureImageInlineRef, TraitsOf(FormatOpenRouter).PureImageInlineRef)
	}
}

func TestDecideNonIdempotentZeroDoubleBill(t *testing.T) {
	ch := Chain{Calls: 1, Budget: MaxRetries, Next: true}
	// BadRequest, ContentFiltered, and any post-Sent failure (including manual Skipped) end immediately.
	for _, f := range []Failure{
		{Class: FailBadRequest, NonIdempotent: true, Sent: true},
		{Class: FailBadRequest, NonIdempotent: true, Sent: false},
		{Class: FailContentFiltered, NonIdempotent: true, Sent: true},
		// Post-Sent ambiguous errors (EOF, 502/504, timeout, mid-flight disconnect, manual skip) must End immediately.
		{Class: FailInterrupted, NonIdempotent: true, Sent: true},
		{Class: FailInterrupted, NonIdempotent: true, Sent: true, Skipped: true},
		{Class: FailRateLimited, NonIdempotent: true, Sent: true, Skipped: true},
		{Class: FailUnavailable, NonIdempotent: true, Sent: true},
		{Class: FailUnavailable, HardTimeout: true, NonIdempotent: true, Sent: true},
		{Class: FailUnavailable, Path: ReasonRetriesExhausted, NonIdempotent: true, Sent: true},
	} {
		if d := Decide(f, ch); d.Verdict != End || d.Blame {
			t.Errorf("non-idempotent %+v: Decide = %+v, want End without blame", f, d)
		}
	}

	// Non-idempotent 502/504 with quota/rate-limit body classifies by status first (FailUnavailable -> End).
	for _, status := range []int{500, 502, 504} {
		for _, body := range []string{`{"error":{"type":"rate_limit_error"}}`, `{"error":{"message":"insufficient_quota"}}`} {
			if got := ClassifyHTTPFor(status, "", []byte(body), false, true); got != FailUnavailable {
				t.Errorf("ClassifyHTTPFor(%d, %s, nonIdempotent=true) = %s, want unavailable", status, body, got)
			}
			// Idempotent text calls retain legacy body-first classification.
			if got := ClassifyHTTPFor(status, "", []byte(body), false, false); got == FailUnavailable {
				t.Errorf("ClassifyHTTPFor(%d, %s, nonIdempotent=false) lost body rule", status, body)
			}
		}
	}

	// Pre-send failures (including manual switch during backoff before sending) and explicitly unbilled 4xx refusals retry/switch normally.
	for _, f := range []Failure{
		{Class: FailAuth, NonIdempotent: true, Sent: true},
		{Class: FailQuota, NonIdempotent: true, Sent: true},
		{Class: FailRateLimited, NonIdempotent: true, Sent: true},
		{Class: FailInterrupted, NonIdempotent: true, Sent: false},
		{Class: FailUnavailable, Path: ReasonMachineUnavailable, NonIdempotent: true, Sent: false},
	} {
		if d := Decide(f, ch); d.Verdict != Retry {
			t.Errorf("unbilled/pre-send %+v: Decide = %+v, want Retry", f, d)
		}
	}
	if d := Decide(Failure{Class: FailUnavailable, Skipped: true, NonIdempotent: true, Sent: false}, ch); d.Verdict != Switch {
		t.Errorf("pre-send manual switch during backoff: Decide = %+v, want Switch", d)
	}
	if d := Decide(Failure{Class: FailUnavailable, Setup: ReasonDecryptFailed, NonIdempotent: true, Sent: false}, ch); d.Verdict != Switch {
		t.Errorf("pre-send setup failure: Decide = %+v, want Switch", d)
	}
}
