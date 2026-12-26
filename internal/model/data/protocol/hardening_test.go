package protocol

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestGeminiEffortOffNoneStopAndMaxOutput(t *testing.T) {
	t.Parallel()
	for _, eff := range []string{"off", "OFF", "none", "NONE"} {
		var captured map[string]any
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &captured)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)),
			}, nil
		})
		m, err := (Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{
			BaseURL:   "https://gen.example",
			Upstream:  "gemini-3.8-flash",
			Effort:    eff,
			MaxOutput: 2048,
		}, rt)
		if err != nil {
			t.Fatalf("Effort=%q: %v", eff, err)
		}
		if _, err := m.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")},
			einomodel.WithMaxTokens(999), einomodel.WithStop([]string{"END", "STOP"})); err != nil {
			t.Fatalf("Effort=%q Generate: %v", eff, err)
		}
		gc, _ := captured["generationConfig"].(map[string]any)
		tc, _ := gc["thinkingConfig"].(map[string]any)
		if tc["thinkingLevel"] != nil {
			t.Fatalf("Effort=%q sent thinkingLevel=%v (causes 400); want thinkingBudget=0", eff, tc["thinkingLevel"])
		}
		if tc["thinkingBudget"] != float64(0) {
			t.Fatalf("Effort=%q thinkingBudget = %v, want 0", eff, tc["thinkingBudget"])
		}
		if gc["maxOutputTokens"] != float64(2048) {
			t.Fatalf("maxOutputTokens = %v, want 2048 (cfg.MaxOutput)", gc["maxOutputTokens"])
		}
		stops, _ := gc["stopSequences"].([]any)
		if len(stops) != 2 || stops[0] != "END" || stops[1] != "STOP" {
			t.Fatalf("stopSequences = %v, want [END STOP]", gc["stopSequences"])
		}
	}
}

// Gemini SSE streams are no longer capped at 24 MiB total body size while each
// individual SSE event remains capped at 64 MiB.
func TestGeminiStreamAllowsOver24MiBTotalBody(t *testing.T) {
	t.Parallel()
	const chunks = 26
	payload := strings.Repeat("a", 1<<20) // 1 MiB per SSE event -> 26 MiB total
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for i := range chunks {
			finish := ""
			if i == chunks-1 {
				finish = `,"finishReason":"STOP"`
			}
			_, _ = fmt.Fprintf(pw, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":%q}]}%s}]}\n\n", payload, finish)
		}
	}()
	rt := rtFunc(func(*http.Request) (*http.Response, error) {
		return sseResp(pr), nil
	})
	m, err := (Models{}).New(t.Context(), domain.FormatGoogle, app.ModelConfig{
		BaseURL:  "https://gen.example",
		Upstream: "gemini-3.8-flash",
	}, rt)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := m.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	total := 0
	for {
		c, err := sr.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("stream failed after %d bytes: %v", total, err)
		}
		if c != nil {
			total += len(c.Content)
		}
	}
	if total != chunks*len(payload) {
		t.Fatalf("received %d bytes, want %d", total, chunks*len(payload))
	}
}

func TestResponsesGenerateErrorShapes(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`,
		`{"error":"gateway overload"}`,
	} {
		rt := rtFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})
		m, err := (Models{}).New(t.Context(), domain.FormatOpenAIResponses, app.ModelConfig{
			BaseURL: "https://api.example/v1", Upstream: "gpt-test",
		}, rt)
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if err == nil || !strings.Contains(err.Error(), "response failed") {
			t.Fatalf("Generate(%s) err = %v, want response failed", body, err)
		}
	}
}
