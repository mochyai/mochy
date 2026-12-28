package responses

import (
	"encoding/json"
	"strings"
	"testing"
)

// A reasoning item without an id goes back without the field, its
// encrypted state, summary list and place kept.
func TestReasoningItemWithoutID(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(reasoningItem(responsesItem{Type: itemReasoning, Encrypted: "E", Summary: []string{"s"}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"id"`) || !strings.Contains(string(b), `"encrypted_content":"E"`) ||
		!strings.Contains(string(b), `"summary":[{"text":"s","type":"summary_text"}]`) {
		t.Fatalf("replayed %s", b)
	}
	b, _ = json.Marshal(reasoningItem(responsesItem{Type: itemReasoning, ID: "rs_1"}))
	if !strings.Contains(string(b), `"id":"rs_1"`) || !strings.Contains(string(b), `"summary":[]`) {
		t.Fatalf("replayed %s", b)
	}
}

// A message item without its id or status goes back as an assistant
// message that keeps its phase.
func TestMessageItemFallsBackToAssistantMessage(t *testing.T) {
	t.Parallel()
	b, _ := json.Marshal(messageItem(responsesItem{Type: itemMessage, Phase: "commentary", Content: []responsesContent{{contentText, "a"}, {contentText, "b"}}}))
	if strings.Contains(string(b), `"id"`) || !strings.Contains(string(b), `"phase":"commentary"`) || !strings.Contains(string(b), `"content":"ab"`) {
		t.Fatalf("replayed %s", b)
	}
}
