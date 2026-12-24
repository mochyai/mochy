package protocol_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

var errStop = errors.New("stop before sending")

// urlSeen records the request URL and sends nothing.
type urlSeen struct{ url string }

func (u *urlSeen) RoundTrip(r *http.Request) (*http.Response, error) {
	u.url = r.URL.String()
	return nil, errStop
}

// An empty base URL sends chat to the official API.
func TestNewEmptyBaseUsesSDKDefault(t *testing.T) {
	t.Parallel()
	rt := &urlSeen{}
	c, err := protocol.Models{}.New(context.Background(), domain.FormatOpenAI,
		app.ModelConfig{Upstream: "gpt-test"}, rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); !errors.Is(err, errStop) {
		t.Fatalf("Generate err = %v, want the transport's error", err)
	}
	if want := "https://api.openai.com/v1/chat/completions"; rt.url != want {
		t.Fatalf("request URL = %q, want %q", rt.url, want)
	}
}
