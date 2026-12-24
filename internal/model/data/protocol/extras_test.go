package protocol_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The old history kept the response id the openai client returns.
func TestRegisterExtrasKeepsRequestID(t *testing.T) {
	t.Parallel()
	r := wire.NewRegistry()
	if err := protocol.RegisterExtras(r); err != nil {
		t.Fatal(err)
	}
	srv := fakeoai.New(t, fakeoai.Reply{Content: []string{"ok"}})
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Origin: "ch-1/gpt-test"})
	m, err := a.client.Generate(context.Background(), history())
	if err != nil {
		t.Fatal(err)
	}
	x, err := r.Encode("ch-1/gpt-test", m.Extra)
	if err != nil {
		t.Fatal(err)
	}
	back, err := r.Decode(x)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := back["openai-request-id"].(string)
	if !ok || id == "" {
		t.Fatalf("decoded extras = %v, want a non-empty openai-request-id", back)
	}
}

func TestRegisterExtrasRejectsNonString(t *testing.T) {
	t.Parallel()
	r := wire.NewRegistry()
	if err := protocol.RegisterExtras(r); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Encode("o", map[string]any{"openai-request-id": 7}); err == nil {
		t.Fatal("a non-string request id was encoded")
	}
	if err := protocol.RegisterExtras(r); !errors.Is(err, wire.ErrDuplicateExtra) {
		t.Fatalf("second RegisterExtras = %v, want ErrDuplicateExtra", err)
	}
}

// An OpenRouter reply's Extras survive history: stored and read back, the
// response id is a string again and the reasoning details go out on the
// next request with their items and fields as the upstream sent them, in
// order. Details the old history stored, objects of the old client's
// fields, go out as they were stored.
func TestOpenRouterExtrasThroughHistory(t *testing.T) {
	t.Parallel()
	r := wire.NewRegistry()
	if err := protocol.RegisterExtras(r); err != nil {
		t.Fatal(err)
	}
	details := `[{"type":"reasoning.text","text":"t","signature":"s","format":"f","index":0,"future":{"b":1,"a":2}},` +
		`{"type":"reasoning.encrypted","data":"e","id":"x","index":1}]`
	up := newNative(t, chatJSON(`{"id":"gen-1","choices":[{"index":0,"message":{"role":"assistant","content":"a",`+
		`"reasoning_details":`+details+`},"finish_reason":"stop"}]}`), chatJSON(chatOK))
	cfg := app.ModelConfig{Upstream: "m", Origin: "c/o"}
	reply, err := call(t, up.attempt(domain.FormatOpenRouter, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	stored := func(extra map[string]any) map[string]any {
		t.Helper()
		x, err := r.Encode("c/o", extra)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		var back wire.Extras
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		values, err := r.Decode(back)
		if err != nil {
			t.Fatal(err)
		}
		values["mochy.origin"] = back.Origin
		return values
	}
	oldDetails := `[{"type":"reasoning.text","text":"t","signature":"s","format":"f","index":0}]`
	for _, c := range []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{"this reply", reply.Extra, details},
		{"old history", map[string]any{"openrouter_reasoning_details": json.RawMessage(oldDetails)}, oldDetails},
	} {
		back := stored(c.extra)
		if c.name == "this reply" {
			if id, ok := back["openai-request-id"].(string); !ok || id != "gen-1" {
				t.Fatalf("request id %#v", back["openai-request-id"])
			}
		}
		n := len(up.requests())
		prior := &schema.Message{Role: schema.Assistant, Content: "a", Extra: back}
		next := []*schema.Message{schema.UserMessage("q"), prior, schema.UserMessage("next")}
		if _, err := call(t, up.attempt(domain.FormatOpenRouter, cfg), false, next); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Messages []map[string]json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(up.requests()[n].Raw, &body); err != nil {
			t.Fatal(err)
		}
		if got := string(body.Messages[1]["reasoning_details"]); got != c.want {
			t.Errorf("%s: details sent %s, want %s", c.name, got, c.want)
		}
	}
}
