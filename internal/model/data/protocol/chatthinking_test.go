package protocol

import (
	"encoding/json"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

// Every family of domain's table has its Chat Completions encoding, and
// nothing else does.
func TestChatFamiliesCoverDomainTable(t *testing.T) {
	t.Parallel()
	var payload struct {
		ThinkingFamilies []struct {
			Name string `json:"name"`
		} `json:"thinking_families"`
	}
	if err := json.Unmarshal([]byte(domain.EmbeddedModelsJSON), &payload); err != nil {
		t.Fatalf("parse embedded models.json: %v", err)
	}
	names := make(map[string]struct{})
	for _, f := range payload.ThinkingFamilies {
		names[f.Name] = struct{}{}
		if _, ok := chatFamilies[f.Name]; !ok {
			t.Errorf("family %s has no chat encoding", f.Name)
		}
	}
	if len(chatFamilies) != len(names) {
		t.Errorf("%d chat encodings for %d families", len(chatFamilies), len(names))
	}
}
