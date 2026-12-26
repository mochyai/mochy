package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

func TestAttemptRequestCarriesKeyOnlyInAuth(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	r := e.sender.sent[0]
	if r.Auth.Value.Reveal() != "sk-a" || r.Auth.Header != "Authorization" || r.Auth.Prefix != "Bearer " {
		t.Fatalf("auth = %+v", r.Auth)
	}
	for k, v := range r.Header {
		if strings.Contains(strings.Join(v, ","), "sk-a") || strings.Contains(strings.Join(v, ","), egress.PlaceholderKey) {
			t.Fatalf("header %s carries a key: %v", k, v)
		}
	}
	if r.Header.Get("X-Loc") != "server" || r.URL != "https://a.example/chat" {
		t.Fatalf("request = %s %v", r.URL, r.Header)
	}
	want := egress.Attempt{Branch: "b1", Run: "run-1", CatalogModelID: "m1", ChannelID: "a", Format: "openai"}
	if r.Attempt != want {
		t.Fatalf("attempt = %+v", r.Attempt)
	}
	cfg := e.chats.configs[0]
	if cfg.Upstream != "up-a" || cfg.BaseURL != "https://a.example" || cfg.Origin != "a/up-a" || cfg.Thinking != "" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestAttemptCredentialFailureSwitches(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.creds.fail["a"] = ErrCredentialUndecryptable
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	if _, err := agentRun(t, b, false, &n); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{"b"}) || n != 1 {
		t.Fatalf("sent %v with %d switches; a has no usable key", got, n)
	}
	if !slices.Equal(e.usage.events, []string{"begin:b", "finish:b:ok"}) {
		t.Fatalf("usage = %v: no row for the unresolved candidate", e.usage.events)
	}
}

// A channel whose client cannot be built (its own config is at fault) is
// given up at once and the next channel serves, as the old system's
// model_create_failed did (old TestSeriesErrorClasses "client not built").
func TestAttemptClientBuildFailureSwitches(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.chats.newFail = map[domain.ChannelID]error{"a": errors.New("bad config")}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	if _, err := agentRun(t, b, false, &n); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{"b"}) || n != 1 {
		t.Fatalf("sent %v with %d switches; a's client cannot be built", got, n)
	}
}

func TestAttemptToolsReachFailover(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.sender.script = map[string][]reply{"a": {{status: 503}}}
	b, _ := e.router.Bind(context.Background(), e.spec)
	m, err := b.Model.WithTools([]*schema.ToolInfo{{Name: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	b.Model = m
	if _, err := b.Model.Generate(context.Background(), nil); err == nil {
		t.Fatal("first candidate should fail")
	}
	fm, _, err := b.Failover.GetFailoverModel(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fm.Generate(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if e.chats.tools != 2 {
		t.Fatalf("tool bindings = %d, want both attempts", e.chats.tools)
	}
	if _, _, err := b.Failover.GetFailoverModel(context.Background(), nil); err == nil {
		t.Fatal("GetFailoverModel past the last candidate succeeded")
	}
}

func blobMessages() []*schema.Message {
	ext := "https://elsewhere/x.png"
	stored := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
		MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}
	msg.SetInputBlobKey(&stored, "img1")
	return []*schema.Message{
		{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: "look"},
			stored,
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{URL: &ext}}},
		}},
		schema.UserMessage("plain"),
	}
}

func TestMediaInlineOrSigned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		public    bool
		format    domain.Format
		inline    bool
		wantB64   bool
		wantReads int
		wantSigns int
	}{
		{"public and url format", true, domain.FormatOpenAI, false, false, 0, 1},
		{"not public", false, domain.FormatOpenAI, false, true, 1, 0},
		{"format without urls", true, domain.FormatDeepSeek, false, true, 1, 0},
		{"channel inline_images", true, domain.FormatOpenAI, true, true, 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			img := &fakeImages{}
			cl := &call{r: &Router{images: img, publicURL: c.public}, spec: CallSpec{Owner: owner}}
			in := blobMessages()
			out, linked, err := cl.prepare(context.Background(), domain.Candidate{Format: c.format, InlineImages: c.inline}, in)
			if err != nil {
				t.Fatal(err)
			}
			if k, ok := msg.InputBlobKey(in[0].UserInputMultiContent[1]); !ok || k != "img1" || in[0].UserInputMultiContent[1].Image.URL != nil {
				t.Fatal("input mutated")
			}
			if out[1] != in[1] {
				t.Fatal("message without blobs was copied")
			}
			if _, leaked := msg.InputBlobKey(out[0].UserInputMultiContent[1]); leaked {
				t.Fatalf("internal blob key leaked to upstream part: %+v", out[0].UserInputMultiContent[1].Extra)
			}
			p := out[0].UserInputMultiContent[1].Image
			if c.wantB64 != (p.Base64Data != nil && p.URL == nil) || (!c.wantB64 && !strings.HasPrefix(*p.URL, "https://files.example/img1")) {
				t.Fatalf("part = %+v", p.MessagePartCommon)
			}
			if *out[0].UserInputMultiContent[2].Image.URL != "https://elsewhere/x.png" {
				t.Fatal("foreign URL changed")
			}
			if linked == c.wantB64 {
				t.Fatalf("linked = %v", linked)
			}
			if img.reads != c.wantReads || img.signs != c.wantSigns {
				t.Fatalf("reads=%d signs=%d", img.reads, img.signs)
			}
		})
	}
	// Another owner's image is not read: prepare fails with *ImageUndeliverable
	// and never leaks the internal blob key.
	cl := &call{r: &Router{images: &fakeImages{}}, spec: CallSpec{Owner: "mallory"}}
	_, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, blobMessages())
	var imgErr *ImageUndeliverable
	if !errors.As(err, &imgErr) || imgErr.Index != 1 {
		t.Fatalf("another owner's image = %v, want *ImageUndeliverable(Index=1)", err)
	}
	if strings.Contains(err.Error(), "img1") {
		t.Fatalf("error leaked blob key: %q", err.Error())
	}
}

// TestRenamedUpstreamFollowsCatalogFamily (main 5cd95f1): the client is
// told the family of the catalog model's id, whatever upstream id the
// channel sends, and whether its levels are the user's. Routing moves a
// level off the family's ladder to the nearest one there (main #13) and
// keeps an unset level unset.
func TestAttemptConfigCarriesCatalogFamily(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key  string
		want kernel.ThinkingLevel
		sent kernel.ThinkingLevel
	}{
		{"claude-opus-5-5", "", ""},
		{"minimax-m3", kernel.ThinkingAuto, kernel.ThinkingAuto},
		{"claude-opus-5-5", kernel.ThinkingOff, kernel.ThinkingLow},
		{"claude-opus-5-5", kernel.ThinkingXhigh, kernel.ThinkingXhigh},
		{"glm-5.2", kernel.ThinkingMedium, kernel.ThinkingHigh},
		{"glm-5.2", kernel.ThinkingOff, kernel.ThinkingLow},
		{"deepseek-v4", kernel.ThinkingXhigh, kernel.ThinkingMax},
	} {
		e := newBindEnv(t, "a")
		m := domain.RestoreCatalogModel(e.routes.model)
		if err := m.SetClientKey(c.key); err != nil {
			t.Fatal(err)
		}
		e.routes.model = m.Snapshot()
		e.spec.Thinking = c.want
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatalf("%s %q: %v", c.key, c.want, err)
		}
		if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		fam, _ := domain.EmbeddedModelBundle().FamilyOf(c.key)
		cfg := e.chats.configs[0]
		if cfg.Upstream != "up-a" || cfg.Family.Name != fam.Name || cfg.CustomThinking || cfg.Thinking != c.sent {
			t.Errorf("%s %q: config = %+v, want thinking %q", c.key, c.want, cfg, c.sent)
		}
	}
}

// Ports TestChatCarriesUserLadder: a model the user gave a ladder sends the
// chosen word as a custom level; one without follows its family.
func TestAttemptConfigCarriesUserLadder(t *testing.T) {
	t.Parallel()
	ladder := []kernel.ThinkingLevel{kernel.ThinkingOff, "fast", "deep"}
	for _, c := range []struct {
		name   string
		levels []kernel.ThinkingLevel
		want   kernel.ThinkingLevel
		sent   kernel.ThinkingLevel
		custom bool
	}{
		{"user ladder", ladder, "deep", "deep", true},
		{"family ladder", nil, kernel.ThinkingHigh, kernel.ThinkingHigh, false},
		{"user ladder auto", ladder, kernel.ThinkingAuto, kernel.ThinkingAuto, true},
		{"family auto", nil, kernel.ThinkingAuto, kernel.ThinkingAuto, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a")
			m := domain.RestoreCatalogModel(e.routes.model)
			if err := m.SetClientKey("claude-opus-5-5"); err != nil {
				t.Fatal(err)
			}
			caps := m.Capabilities()
			caps.Thinking = domain.ThinkingSupport{Levels: c.levels}
			if err := m.SetCapabilities(caps); err != nil {
				t.Fatal(err)
			}
			e.routes.model = m.Snapshot()
			e.spec.Thinking = c.want
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
				t.Fatal(err)
			}
			if cfg := e.chats.configs[0]; cfg.Thinking != c.sent || cfg.CustomThinking != c.custom {
				t.Fatalf("config thinking %q custom %v, want %q %v", cfg.Thinking, cfg.CustomThinking, c.sent, c.custom)
			}
		})
	}
}

// The request the router hands the sender carries the channel's base URL,
// redacted (egress.RedactURL, TestRedactURL), for each format: a recording
// keeps it as provider_config base_url. A channel cannot hold userinfo or
// a query in it (ParseBaseURL), so here it arrives as stored.
func TestRecordedProviderConfigRedactsBaseURL(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic,
		domain.FormatGoogle, domain.FormatNewAPI} {
		t.Run(string(f), func(t *testing.T) {
			e := newBindEnvAt(t, "https://api.example.test/v1", f, "a")
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
				t.Fatal(err)
			}
			if got := e.sender.sent[0].BaseURL; got != "https://api.example.test/v1" {
				t.Fatalf("base URL %q", got)
			}
		})
	}
}
