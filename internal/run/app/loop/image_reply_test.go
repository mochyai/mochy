package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

func imageChunk(text string) *schema.Message {
	data := "AAAA"
	return &schema.Message{Role: schema.Assistant, Content: text, AssistantGenMultiContent: []schema.MessageOutputPart{
		{Type: schema.ChatMessagePartTypeText, Text: text},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}},
	}}
}

// Model row 62, chat row 48 (old TestAGUIStreamEncoder_ImageReplyTextOnce):
// a reply whose chunk has the text both in Content and as a text part
// streams the text once and one CUSTOM image_content {messageId,
// mime_type, url}; the image is stored by key, and the committed node is
// the text then the image.
func TestImageReplyTextOnce(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, c := range []struct {
			name  string
			chunk *schema.Message
		}{
			{"content and part", imageChunk("a red circle")},
			{"part only", func() *schema.Message { m := imageChunk("a red circle"); m.Content = ""; return m }()},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{raw: []*schema.Message{c.chunk}})
				h.mustDrive(app.Ended)
				if got := texts(h); got != "a red circle" {
					t.Fatalf("text = %q", got)
				}
				evs := customs(h, runevent.ImageContentName)
				var v struct {
					MessageID string `json:"messageId"`
					MIMEType  string `json:"mime_type"`
					Key       string `json:"key"`
					URL       string `json:"url"`
				}
				if len(evs) != 1 || json.Unmarshal(evs[0], &v) != nil {
					t.Fatalf("image_content = %s", evs)
				}
				nodes := h.mem.Nodes()
				n := nodes[len(nodes)-1]
				if v.MessageID != string(n.ID) || v.MIMEType != "image/png" || v.URL != "" || !strings.HasPrefix(v.Key, "blob-") {
					t.Fatalf("image_content = %+v, node %s", v, n.ID)
				}
				w, err := msg.ToWire(wire.NewRegistry(), n)
				if err != nil {
					t.Fatalf("node not storable: %v", err)
				}
				if len(w.Parts) != 2 || w.Parts[0] != (wire.Text{Text: "a red circle"}) || w.Parts[1] != (wire.Image{Key: v.Key, Mime: "image/png"}) {
					t.Fatalf("parts = %+v", w.Parts)
				}
			})
		}
	})
}

// Model row 65 and old TestAGUIStreamEncoder_ProviderFallbackCustomEvent:
// a retry the model makes on its channel is shown as CUSTOM run_retry, a
// move to another channel as CUSTOM provider_fallback, both with the old
// fields; their error reads as the run's would.
func TestModelNoticesShown(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "ok"})
		var spec modelapp.CallSpec
		h.ports = func(p *app.Ports) {
			p.Models = binderFunc(func(_ context.Context, s modelapp.CallSpec) (modelapp.Bound, error) {
				spec = s
				return modelapp.Bound{Model: &retryingModel{fakeModel: h.model, spec: &spec}}, nil
			})
		}
		h.mustDrive(app.Ended)
		evs := customs(h, app.RunRetryName)
		wantRetry := `{"reason":"request_failed","attempt":2,"max_retries":10,"switchable":true,"channel":"渠道 A","provider_id":"ka","error":"503 upstream overloaded","delay_ms":1000}`
		wantSlow := `{"reason":"slow_ttft","attempt":0,"switchable":true,"channel":"渠道 A","provider_id":"ka","delay_ms":20000}`
		if len(evs) != 2 || string(evs[0]) != wantRetry || string(evs[1]) != wantSlow {
			t.Fatalf("run_retry = %s", evs)
		}
		evs = customs(h, app.ProviderFallbackName)
		want := `{"from_provider_id":"ka","from_provider_name":"渠道 A","from_model":"up-a","to_provider_id":"kb","to_provider_name":"渠道 B","to_model":"up-b","reason":"retries_exhausted","attempt":1,"error":"503 upstream overloaded"}`
		wantSlowFB := `{"from_provider_id":"ka","from_provider_name":"渠道 A","from_model":"up-a","to_provider_id":"kb","to_provider_name":"渠道 B","to_model":"up-b","reason":"slow_ttft","attempt":1,"error":"model first token was slow"}`
		wantTimeoutFB := `{"from_provider_id":"ka","from_provider_name":"渠道 A","from_model":"up-a","to_provider_id":"kb","to_provider_name":"渠道 B","to_model":"up-b","reason":"first_frame_timeout","attempt":1,"error":"model first token timed out"}`
		if len(evs) != 4 || string(evs[0]) != want || string(evs[2]) != wantSlowFB || string(evs[3]) != wantTimeoutFB {
			t.Fatalf("provider_fallback = %s", evs)
		}
		// A skip carries no error: the one before it went out with its retry.
		if string(evs[1]) != `{"from_provider_id":"kb","from_provider_name":"渠道 B","from_model":"up-b","to_provider_id":"ka","to_provider_name":"渠道 A","to_model":"up-a","reason":"skipped"}` {
			t.Fatalf("skip = %s", evs[1])
		}
		if spec.Admit != "" || spec.Branch != "b1" {
			t.Fatalf("spec %+v", spec)
		}
	})
}

type binderFunc func(context.Context, modelapp.CallSpec) (modelapp.Bound, error)

func (f binderFunc) Bind(ctx context.Context, s modelapp.CallSpec) (modelapp.Bound, error) {
	return f(ctx, s)
}

// retryingModel announces a retry and two channel moves before its first
// answer, as the model does when it retries and switches.
type retryingModel struct {
	*fakeModel
	spec *modelapp.CallSpec
}

func (m *retryingModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	a := domain.ChannelRef{ID: "a", Upstream: "up-a", Key: "ka", Name: "渠道 A"}
	b := domain.ChannelRef{ID: "b", Upstream: "up-b", Key: "kb", Name: "渠道 B"}
	cause := &modelapp.CallError{Class: domain.FailUnavailable, Status: 503, Err: errors.New("503 upstream overloaded")}
	m.spec.Notices.Retried(modelapp.Retry{Reason: modelapp.RetryRequestFailed, Attempt: 2, MaxRetries: 10, Switchable: true,
		Channel: a, Err: cause, Delay: time.Second})
	m.spec.Notices.Retried(modelapp.Retry{Reason: modelapp.RetrySlowTTFT, Switchable: true, Channel: a, Delay: 20 * time.Second})
	m.spec.Notices.Switched(modelapp.Fallback{From: a, To: b, Reason: domain.ReasonRetriesExhausted, Attempt: 1, Err: cause})
	m.spec.Notices.Switched(modelapp.Fallback{From: b, To: a, Reason: domain.ReasonSkipped})
	m.spec.Notices.Switched(modelapp.Fallback{From: a, To: b, Reason: domain.ReasonSlowTTFT, Attempt: 1,
		Err: &modelapp.CallError{Class: domain.FailUnavailable, Err: errors.New("model first token was slow")}})
	m.spec.Notices.Switched(modelapp.Fallback{From: a, To: b, Reason: domain.ReasonFirstFrameTimeout, Attempt: 1,
		Err: &modelapp.CallError{Class: domain.FailUnavailable, Err: errors.New("model first token timed out")}})
	return m.fakeModel.Stream(ctx, in, opts...)
}
