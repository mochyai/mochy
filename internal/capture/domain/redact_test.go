package domain_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/capture/domain"
)

func TestRedactEventsStripsSecretsAndHeadersPreservesCountersAndBinary(t *testing.T) {
	rawMeta := json.RawMessage(`{
		"url": "https://api.example.com/v1/chat?token=query-secret&Signature=sig123",
		"headers": {
			"Authorization": ["Bearer super-secret-bearer-token-123456"],
			"X-Api-Key": "sk-ant-1234567890abcdef1234567890",
			"Cookie": "session=abc123",
			"Content-Type": ["application/json"]
		},
		"api_key": "plain-api-key-val",
		"token_count": 42,
		"prompt_tokens": 128
	}`)
	events := []domain.Event{
		{
			ID:   "e1",
			Body: []byte(`{"msg":"Authorization: Bearer top-secret-token-value-999999 and sk-proj-abcdefghijklmnopqrstuvwxyz"}`),
			Meta: rawMeta,
		},
		{
			ID:   "e2",
			Body: []byte{0, 1, 2},
		},
	}

	got := domain.RedactEvents(events)
	body := string(got[0].Body)
	for _, leaked := range []string{"top-secret-token-value-999999", "sk-proj-abcdefghijklmnopqrstuvwxyz"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("secret %q leaked into redacted body: %s", leaked, body)
		}
	}
	if !strings.Contains(body, "[REDACTED_SECRET]") {
		t.Fatalf("expected [REDACTED_SECRET] in body: %s", body)
	}

	metaStr := string(got[0].Meta)
	for _, leaked := range []string{"query-secret", "sig123", "super-secret-bearer-token-123456", "sk-ant-1234567890abcdef1234567890", "session=abc123", "plain-api-key-val"} {
		if strings.Contains(metaStr, leaked) {
			t.Fatalf("secret %q leaked into redacted meta: %s", leaked, metaStr)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal(got[0].Meta, &parsed); err != nil {
		t.Fatalf("redacted meta invalid json: %v", err)
	}
	if parsed["token_count"].(float64) != 42 || parsed["prompt_tokens"].(float64) != 128 {
		t.Fatalf("numeric token counters disturbed: %+v", parsed)
	}
	headers := parsed["headers"].(map[string]any)
	if ct := headers["Content-Type"].([]any)[0].(string); ct != "application/json" {
		t.Fatalf("safe header Content-Type disturbed: %q", ct)
	}
	if !bytes.Equal(got[1].Body, []byte{0, 1, 2}) {
		t.Fatalf("non-secret binary body modified: %v", got[1].Body)
	}
}
