package protocol_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// The Chat rows send the request's tools on the wire: the bound ones, or
// the call's own in their place.
func TestChatRequestTools(t *testing.T) {
	t.Parallel()
	bound := []*llm.ToolInfo{{Name: "read", Desc: "r"}}
	own := []*llm.ToolInfo{{Name: "write", Desc: "w"}}
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatOpenRouter} {
		for _, c := range []struct {
			name     string
			opts     []llm.ModelOption
			wantName string
			wantDesc string
		}{
			{"bound", nil, "read", "r"},
			{"the call's", []llm.ModelOption{withTools(own)}, "write", "w"},
		} {
			up := newNative(t, chatJSON(chatOK))
			client, err := up.attempt(f, app.ModelConfig{Upstream: "m"}).client.WithTools(bound)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Generate(t.Context(), hi(), c.opts...); err != nil {
				t.Fatal(err)
			}
			reqs := up.requests()
			if len(reqs) != 1 {
				t.Fatalf("%s %s requests=%d", f, c.name, len(reqs))
			}
			tools, _ := reqs[0].Body["tools"].([]any)
			if len(tools) != 1 {
				t.Fatalf("%s %s body[tools]=%v", f, c.name, reqs[0].Body["tools"])
			}
			fn, _ := tools[0].(map[string]any)["function"].(map[string]any)
			if fn["name"] != c.wantName || fn["description"] != c.wantDesc {
				t.Fatalf("%s %s function=%v, want name=%q desc=%q", f, c.name, fn, c.wantName, c.wantDesc)
			}
		}
	}
}
