package wire

import (
	"net/http"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The list's read-after-write invariant: the change a writer commits is in the
// list the moment its request returns. A pin then an immediate reload shows
// the pin; a delete returning 204 then an immediate reload no longer lists
// the branch.
func TestActivityReadAfterWrite(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("hi"))
		p := newWireProc(t, db)
		p.start()
		p.configure(up)

		var adm struct {
			Run    string `json:"run"`
			Tree   string `json:"tree"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":     "run-a",
			"message": map[string]any{"content": "hello"},
			"agent":   map[string]any{"preset_id": p.agent},
		}, http.StatusAccepted, &adm)
		if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("run ended with %s, want RUN_FINISHED", end)
		}

		findEntry := func() (actapp.ItemJSON, bool) {
			t.Helper()
			var list actapp.TreesJSON
			p.call(http.MethodGet, "/api/activity/list", nil, http.StatusOK, &list)
			tree, ok := list.Trees[kernel.TreeID(adm.Tree)]
			if !ok {
				return actapp.ItemJSON{}, false
			}
			for _, b := range tree.Branches {
				if b.Branch == kernel.BranchID(adm.Branch) {
					return b, true
				}
			}
			return actapp.ItemJSON{}, false
		}

		p.call(http.MethodPatch, "/api/branches/"+adm.Branch, map[string]any{"pinned": true}, http.StatusNoContent, nil)
		if e, ok := findEntry(); !ok || !e.Pinned {
			t.Fatalf("right after the pin: entry %+v (found %v), want pinned", e, ok)
		}

		p.call(http.MethodDelete, "/api/branches/"+adm.Branch, nil, http.StatusNoContent, nil)
		if e, ok := findEntry(); ok {
			t.Fatalf("right after the delete: still listed %+v", e)
		}
	})
}
