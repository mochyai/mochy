package app_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
)

func TestReadSessionPagesImportedTurns(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		imp := convapp.NewImport(convapp.Deps{Tx: d.DB, Bind: d.Conversation.Bind, Clock: d.Clock, Activity: d.Activity}, d.DB.Process(), 0)
		input := convapp.ImportItem{Key: "external-history"}
		for i, text := range []string{"first question", "first answer", "second question"} {
			role := wire.RoleUser
			if i == 1 {
				role = wire.RoleAssistant
			}
			entry, err := wire.Encode(wire.Node{ID: kernel.NodeID(text), Role: role, Parts: wire.Parts{wire.Text{Text: text}}})
			if err != nil {
				t.Fatal(err)
			}
			input.Raw = append(input.Raw, entry)
		}
		rows, err := imp.Do(ctx, p1, "import", 1, func(context.Context, int) (convapp.ImportItem, error) { return input, nil })
		if err != nil || len(rows) != 1 || rows[0].Err != nil {
			t.Fatalf("import: %+v, %v", rows, err)
		}
		reads := sessionReads(d)
		options := runapp.ReadSessionOptions{Session: rows[0].Branch}
		for i, want := range [][]string{{"second question"}, {"first question", "first answer"}} {
			page, err := reads.Read(ctx, owner, options)
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(page["turns"])
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range append(want, `"status":"unknown"`) {
				if !strings.Contains(string(body), text) {
					t.Fatalf("expected %q in %s", text, body)
				}
			}
			next := page["page"].(map[string]any)["nextCursor"].(*string)
			if (next != nil) != (i == 0) {
				t.Fatalf("unexpected cursor on page %d: %v", i, next)
			}
			if next != nil {
				options.Cursor = *next
			}
		}
	})
}
