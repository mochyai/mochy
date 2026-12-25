package wire

import (
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The native regenerate route is mounted: the owner reruns their branch's last
// user message on a new branch of the same tree, which the model answers
// once more without a second user message.
func TestRegenerateRoute(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("first"), fakeoai.Text("second"))
		p := newWireProc(t, db)
		p.start()
		p.configure(up)

		var a struct {
			Run    string `json:"run"`
			Tree   string `json:"tree"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":     "run-a",
			"message": map[string]any{"content": "hello"},
			"agent":   map[string]any{"preset_id": p.agent},
		}, http.StatusAccepted, &a)
		if end := readNativeTerminalType(t, p, a.Branch, a.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("initial run ended with %s, want RUN_FINISHED", end)
		}

		var out struct {
			Run    string `json:"run"`
			Tree   string `json:"tree"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/branches/"+a.Branch+"/regenerate", map[string]any{"key": "g1"}, http.StatusAccepted, &out)
		if out.Tree != a.Tree || out.Branch == "" || out.Branch == a.Branch {
			t.Fatalf("regenerate = %+v, want a new branch of tree %s", out, a.Tree)
		}
		if end := readNativeTerminalType(t, p, out.Branch, out.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("regenerated run ended with %s, want RUN_FINISHED", end)
		}
		var msgs struct {
			Messages []struct {
				Node struct {
					Role  string `json:"role"`
					Parts []struct {
						Type string `json:"t"`
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"node"`
			} `json:"messages"`
		}
		p.call(http.MethodGet, "/api/branches/"+out.Branch+"/messages", nil, http.StatusOK, &msgs)
		var got []string
		for _, m := range msgs.Messages {
			var text string
			for _, pt := range m.Node.Parts {
				if pt.Type == "text" {
					text += pt.Text
				}
			}
			got = append(got, m.Node.Role+":"+text)
		}
		if len(got) != 2 || got[0] != "user:hello" || got[1] != "assistant:second" {
			t.Fatalf("regenerated branch history = %v, want user:hello, assistant:second", got)
		}
	})
}
