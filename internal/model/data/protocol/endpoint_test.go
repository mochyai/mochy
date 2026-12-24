package protocol_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Old TestEndpointAddressPerProtocol, for the Chat Completions formats the server
// links: the request reaches base URL plus the SDK's path, or the full
// endpoint as written with {model} filled, and the sender (egress) sees
// the rewritten URL.
func TestEndpointAddressPerFormat(t *testing.T) {
	t.Parallel()
	const unused = "https://channel.invalid/v1" // replaced by a full endpoint
	for _, tt := range []struct {
		name           string
		format         domain.Format
		model          string
		base, endpoint string // "{srv}" is the fake upstream
		stream         bool
		want           string
	}{
		{"chat base", domain.FormatOpenAI, "m", "{srv}/relay/v1", "", false, "/relay/v1/chat/completions"},
		{"chat full", domain.FormatOpenAI, "m", unused, "{srv}/deployments/{model}/chat/completions?api-version=2", false,
			"/deployments/m/chat/completions?api-version=2"},
		{"chat full escaped model", domain.FormatOpenAI, "vendor/m x", unused, "{srv}/d/{model}/chat/completions", false,
			"/d/vendor/m%20x/chat/completions"},
		{"chat full stream", domain.FormatOpenAI, "m", unused, "{srv}/x/chat/completions", true, "/x/chat/completions"},
		{"newapi full", domain.FormatNewAPI, "m", unused, "{srv}/x/chat/completions", false, "/x/chat/completions"},
		{"deepseek full", domain.FormatDeepSeek, "m", unused, "{srv}/ds/chat/completions", false, "/ds/chat/completions"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := fakeoai.New(t, fakeoai.Text("ok"))
			root := strings.TrimSuffix(srv.URL(), "/v1")
			fill := func(s string) string { return strings.ReplaceAll(s, "{srv}", root) }
			up := newUpstream(srv)
			a := newFormatAttempt(t, srv, up, tt.format, app.ModelConfig{BaseURL: fill(tt.base),
				Endpoint: fill(tt.endpoint), Upstream: tt.model})
			msgs := []*schema.Message{schema.UserMessage("hi")}
			var err error
			if tt.stream {
				var sr *schema.StreamReader[*schema.Message]
				if sr, err = a.client.Stream(context.Background(), msgs); err == nil {
					_, err = concat(sr)
				}
			} else {
				_, err = a.client.Generate(context.Background(), msgs)
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(up.sent) != 1 || up.sent[0].URL != root+tt.want {
				t.Fatalf("sent %v, want %s", up.sent, root+tt.want)
			}
		})
	}
}
