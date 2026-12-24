package protocol_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// messagesEnd is the offset just past the last byte of the last element of
// the "messages" array in body (before its closing bracket).
func messagesEnd(t *testing.T, body []byte) int {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		t.Fatal(err)
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			t.Fatal(err)
		}
		if k != "messages" {
			var skip json.RawMessage
			if err := d.Decode(&skip); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := d.Token(); err != nil { // [
			t.Fatal(err)
		}
		for d.More() {
			var skip json.RawMessage
			if err := d.Decode(&skip); err != nil {
				t.Fatal(err)
			}
		}
		return int(d.InputOffset())
	}
	t.Fatal("no messages field")
	return 0
}

// Appending history changes only the bytes after the old messages: the
// prefix a prompt cache keys on stays identical.
func TestAppendOnlyChangesTail(t *testing.T) {
	t.Parallel()
	base := history()
	longer := append(append(history(), &schema.Message{Role: schema.Assistant, Content: "Sunny."}),
		schema.UserMessage("And Rome?"))
	for _, stream := range []bool{false, true} {
		a := requestBody(t, app.ModelConfig{}, stream, nil, base)
		b := requestBody(t, app.ModelConfig{}, stream, nil, longer)
		n := messagesEnd(t, a)
		if !bytes.Equal(a[:n], b[:n]) {
			t.Fatalf("stream=%v: shared prefix differs\n%s\n%s", stream, a[:n], b[:n])
		}
		if m := messagesEnd(t, b); !bytes.Equal(a[n:], b[m:]) {
			t.Fatalf("stream=%v: fields after messages differ: %s vs %s", stream, a[n:], b[m:])
		}
	}
}

// On a user's ladder of a model of no family every level goes as
// reasoning_effort, off as none (code:model#48), beside the channel params.
func TestThinkingAndParams(t *testing.T) {
	t.Parallel()
	tests := []struct {
		level kernel.ThinkingLevel
		want  string // reasoning_effort, "" for absent
	}{
		{"", ""},
		{kernel.ThinkingOff, "none"},
		{kernel.ThinkingLow, "low"},
		{kernel.ThinkingMedium, "medium"},
		{kernel.ThinkingHigh, "high"},
		{kernel.ThinkingXhigh, "xhigh"},
		{kernel.ThinkingMax, "max"},
	}
	for _, tt := range tests {
		body := requestBody(t, app.ModelConfig{Thinking: tt.level, CustomThinking: true,
			Params: domain.DialectParams{"service_tier": "flex"}}, false, nil, history())
		var got struct {
			Effort      *string `json:"reasoning_effort"`
			ServiceTier string  `json:"service_tier"`
			Model       string  `json:"model"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		effort := ""
		if got.Effort != nil {
			effort = *got.Effort
		}
		if effort != tt.want || (tt.want == "" && got.Effort != nil) || got.ServiceTier != "flex" || got.Model != "gpt-test" {
			t.Errorf("%q: body %s", tt.level, body)
		}
	}
}

func TestNewRejects(t *testing.T) {
	t.Parallel()
	m := protocol.Models{}
	srv := fakeoai.New(t)
	if _, err := m.New(context.Background(), "x", app.ModelConfig{BaseURL: srv.URL()}, srv.Client().Transport); !errors.Is(err, domain.ErrUnsupportedFormat) {
		t.Errorf("unregistered format: New err = %v", err)
	}
	for _, f := range domain.SupportedFormats() {
		if _, err := m.New(context.Background(), f, app.ModelConfig{BaseURL: srv.URL(), Upstream: "m"}, srv.Client().Transport); err != nil {
			t.Errorf("%s: a format a channel may list has no client: %v", f, err)
		}
	}
	if len(srv.Requests()) != 0 {
		t.Fatal("building a client sent a request")
	}
}
