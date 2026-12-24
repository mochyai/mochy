package protocol_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// fixed answers every Send with one response.
type fixed struct{ resp egress.Response }

func (f fixed) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}
func (f fixed) Send(context.Context, egress.Target, egress.Request) (*egress.Response, error) {
	r := f.resp
	return &r, nil
}

// A redirect fails without following its target. In particular, streaming
// SDKs must not mistake its empty body for a successfully completed stream.
func TestRedirectNotFollowed(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatDeepSeek, domain.FormatOllama,
		domain.FormatNewAPI, domain.FormatOpenRouter, domain.FormatAnthropic, domain.FormatGoogle, domain.FormatOpenAIResponses} {
		t.Run(string(f), func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				s := fixed{egress.Response{Status: 302, Header: http.Header{"Location": {"https://elsewhere.example/v1/chat/completions"}},
					Body: func(func([]byte, error) bool) {}}}
				slot, _ := protocol.Models{}.Slot(f, egress.LocationServer)
				obs := new(egress.Observation)
				rt := egress.RoundTripper(s, egress.Target{}, egress.RequestTemplate{Slot: slot,
					Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: kernel.NewSecret(realKey)}}, obs)
				c, err := (protocol.Models{}).New(t.Context(), f, app.ModelConfig{BaseURL: "https://api.example/v1", Upstream: "model"}, rt)
				if err != nil {
					t.Fatal(err)
				}
				if stream {
					sr, e := c.Stream(t.Context(), history())
					err = e
					if err == nil {
						_, err = concat(sr)
					}
				} else {
					_, err = c.Generate(t.Context(), history())
				}
				if err == nil || errors.Is(err, egress.ErrBindingUsed) || obs.Status != 302 || obs.Err() != nil {
					t.Fatalf("stream=%v err=%v obs=%+v", stream, err, obs)
				}
			}
		})
	}
}
