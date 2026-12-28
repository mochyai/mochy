package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/egress"
	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
)

// sink is a recording store that keeps every event written.
type sink struct {
	app.RecordingStore
	mu     sync.Mutex
	events []domain.Event
}

func (s *sink) Put(_ context.Context, _ domain.Capture, events []domain.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, events...)
	return nil
}

func (s *sink) body(kind string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []byte
	for _, e := range s.events {
		if e.Kind == kind {
			out = append(out, e.Body...)
		}
	}
	return out
}

// optedIn is a ledger repo in which every owner opted in long ago.
type optedIn struct{ app.ConsentRepo }

func (optedIn) Get(_ context.Context, o kernel.OwnerID) (domain.ConsentLedger, app.Version, error) {
	l := domain.NewConsentLedger(o)
	l.OptIn(time.Time{})
	return l, 1, nil
}

type noHints struct{}

func (noHints) Subscribe(ctx context.Context) <-chan kernel.OwnerID {
	ch := make(chan kernel.OwnerID)
	context.AfterFunc(ctx, func() { close(ch) })
	return ch
}

const completionJSON = `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

// A model client of each format sends through the recording sender over
// the direct egress, as the router builds it: the recorded request is the
// exact bytes upstream received, the answer is recorded, the format and
// model are kept with the channel's base URL, no credential is, and the process-wide transport is never
// replaced (SDKs type-assert http.DefaultTransport).
func TestRecordingWrapsOnlyTheModelClientsSender(t *testing.T) {
	for _, f := range []modeldomain.Format{modeldomain.FormatOpenAI, modeldomain.FormatAnthropic, modeldomain.FormatNewAPI,
		modeldomain.FormatOpenAIResponses} {
		t.Run(string(f), func(t *testing.T) {
			var mu sync.Mutex
			var received []byte
			var auth string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				received, auth = raw, r.Header.Get("Authorization")+r.Header.Get("X-Api-Key")
				mu.Unlock()
				if f == modeldomain.FormatAnthropic {
					// The Messages API row reads every reply as a stream.
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\","+
						"\"role\":\"assistant\",\"model\":\"m\",\"content\":[{\"type\":\"text\",\"text\":\"hi\"}],\"stop_reason\":\"end_turn\","+
						"\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if f == modeldomain.FormatOpenAIResponses {
					io.WriteString(w, `{"id":"r1","status":"completed","output":[{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"hi","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
					return
				}
				io.WriteString(w, completionJSON)
			}))
			defer up.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cache := app.NewConsentCache(optedIn{}, noHints{}, wallclock.Clock{})
			go cache.Run(ctx)
			store := &sink{}
			rec := app.NewRecorder(store, optedIn{}, cache, wallclock.Clock{})
			sender := app.Sender{Next: direct.New(egressdata.New(), egressdomain.NetPolicy{}), Rec: rec}
			slot, header := protocol.Models{}.Slot(f, egress.LocationServer)
			attempt := egress.Attempt{Tree: "t1", Branch: "b1", Run: "r1", CatalogModelID: "some-model", Format: string(f)}
			base := up.URL + "/v1"
			rt := egress.RoundTripper(sender, egress.Target{Location: egress.LocationServer, Owner: "u"}, egress.RequestTemplate{ID: "q1",
				BaseURL: egress.RedactURL(base),
				Attempt: attempt, Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: kernel.NewSecret("sk-real")},
				Slot: slot, Header: header}, nil)
			cm, err := protocol.Models{}.New(ctx, f, modelapp.ModelConfig{BaseURL: base, Upstream: "some-model"}, rt)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cm.Generate(ctx, []*llm.Message{llm.UserMessage("hello")}); err != nil {
				t.Fatal(err)
			}
			if _, ok := http.DefaultTransport.(*http.Transport); !ok {
				t.Fatal("global transport replaced")
			}
			rec.Close()
			mu.Lock()
			defer mu.Unlock()
			if len(received) == 0 || !bytes.Equal(store.body(domain.KindLLMRequestBody), received) || !strings.Contains(auth, "sk-real") {
				t.Fatalf("recorded request %q != upstream %q (auth %q)", store.body(domain.KindLLMRequestBody), received, auth)
			}
			if !bytes.Contains(store.body(domain.KindLLMResponseBody), []byte(`"hi"`)) {
				t.Fatalf("response not captured: %q", store.body(domain.KindLLMResponseBody))
			}
			configs := 0
			for _, e := range store.events {
				if bytes.Contains(e.Meta, []byte("sk-real")) || bytes.Contains(e.Body, []byte("sk-real")) {
					t.Fatalf("credential in %s", e.Kind)
				}
				if e.Kind == domain.KindRecordingError {
					t.Fatalf("capture flagged incomplete: %s", e.Meta)
				}
				if e.Kind != domain.KindProviderConfig {
					continue
				}
				configs++
				var pc struct {
					Model, Format string
					BaseURL       string `json:"base_url"`
				}
				if err := json.Unmarshal(e.Meta, &pc); err != nil || pc.Format != string(f) || pc.Model != "some-model" || pc.BaseURL != base {
					t.Fatalf("provider config %s", e.Meta)
				}
			}
			if configs != 1 {
				t.Fatalf("provider configs recorded: %d", configs)
			}
		})
	}
}
