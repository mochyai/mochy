package protocol

import (
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

// Every family of domain's table has its Chat Completions encoding, and
// nothing else does.
func TestChatFamiliesCoverDomainTable(t *testing.T) {
	t.Parallel()
	fams := domain.Families()
	names := make(map[string]struct{})
	for _, f := range fams {
		names[f.Name] = struct{}{}
		if _, ok := chatFamilies[f.Name]; !ok {
			t.Errorf("family %s has no chat encoding", f.Name)
		}
	}
	if len(chatFamilies) != len(names) {
		t.Errorf("%d chat encodings for %d families", len(chatFamilies), len(names))
	}
}
