package wire

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The memory routes exist only where memory is on, as the old router
// mounted them.
func TestCompatMemoryRoutesOnlyWhenOn(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		p := newCompatProc(t, db)
		for _, rt := range []struct{ method, path string }{{http.MethodGet, "/api/v1/memories/readiness"}, {http.MethodDelete, "/api/v1/memories"}} {
			if code, isFallback := fallback(t, p, rt.method, rt.path, ""); !isFallback {
				t.Fatalf("%s %s = %d with memory off, want the fallback 404", rt.method, rt.path, code)
			}
		}
	})
}

// Readiness is the caller's: not ready before any consolidation, the
// threshold defaults to 20 and is bounded to 1-4096; a reset of nothing
// succeeds.
func TestCompatMemoryReadinessAndReset(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		p := newCompatProcWith(t, db, memoryOn())
		var got struct {
			Ready          bool `json:"ready"`
			MaxThreadCount int  `json:"max_thread_count"`
			ValidSummary   bool `json:"valid_summary"`
		}
		p.call(http.MethodGet, "/api/v1/memories/readiness", nil, http.StatusOK, &got)
		if got.Ready || got.MaxThreadCount != 0 || got.ValidSummary {
			t.Fatalf("readiness %+v", got)
		}
		for _, q := range []string{"0", "4097", "x"} {
			p.call(http.MethodGet, "/api/v1/memories/readiness?min_consolidated_threads="+q, nil, http.StatusBadRequest, nil)
		}
		p.call(http.MethodGet, "/api/v1/memories/readiness?min_consolidated_threads=1", nil, http.StatusOK, &got)
		p.call(http.MethodDelete, "/api/v1/memories", nil, http.StatusNoContent, nil)
	})
}

// The old client's default conversation is a chat: with memory on and a
// summary on disk, its request carries no memory at all, while an agent
// conversation beside it reads the summary.
func TestCompatDefaultChatReadsNoMemory(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		memDir := filepath.Join(t.TempDir(), "memories")
		if err := os.MkdirAll(filepath.Join(memDir, memorydomain.GlobalDir), 0o700); err != nil {
			t.Fatal(err)
		}
		summaryPath := filepath.Join(memDir, memorydomain.GlobalSummaryRelPath)
		if err := os.WriteFile(summaryPath, []byte("Prefer spaces.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := memorydomain.DefaultConfig()
		cfg.Enabled = true
		up := fakeoai.New(t, fakeoai.Text("chat reply"), fakeoai.Text("agent reply"))
		p := newCompatProcPlan(t, db, Options{Memory: cfg, DisableCloudSpace: true}, localMemoryPlan(t, memDir))
		p.start()
		p.configure(up)
		p.call(http.MethodPut, "/api/v1/preferences", map[string]any{"memory_enabled": true}, http.StatusOK, nil)
		// Both legacy modes still schedule extraction even though only the
		// agent reads memory. The native tests follow that work to completion.
		send := func(turn map[string]any) {
			t.Helper()
			r := p.send(turn)
			var due int
			err := db.Read(t.Context(), func(_ context.Context, h store.Snapshot) error {
				return query.Of(h).QueryRow(`SELECT count(*) FROM memory_cursors WHERE branch_id = ? AND due_at IS NOT NULL AND NOT closed`, r.session).Scan(&due)
			})
			if err != nil || due != 1 {
				t.Fatalf("legacy session %q has %d scheduled cursors, want one: %v", r.session, due, err)
			}
		}
		send(p.chat("run-chat-1", "", "Which indentation do I prefer?"))

		body := string(up.ChatRequests()[0].Body)
		for _, leak := range []string{"Prefer spaces.", "cannot open memory files", "Memory root", memorydomain.AvailableSectionsHeading} {
			if strings.Contains(body, leak) {
				t.Fatalf("default chat request carries memory (%q): %.2000s", leak, body)
			}
		}

		p.call(http.MethodPost, "/api/agents", map[string]any{"id": "no-files", "spec": map[string]any{"name": "no-files",
			"instructions": "test", "model": p.model.ID, "mode": "agent", "tool_groups": []string{}, "skills": []string{}}},
			http.StatusCreated, nil)
		turn := p.chat("run-agent-1", "", "Which indentation do I prefer?")
		turn["forwardedProps"] = map[string]any{"agent": "no-files", "mode": "agent"}
		send(turn)
		body = string(up.ChatRequests()[1].Body)
		if !strings.Contains(body, "Prefer spaces.") || !strings.Contains(body, "cannot open memory files") {
			t.Fatalf("agent request lacks the read-only summary: %.2000s", body)
		}
		if strings.Contains(body, "cloud_pull") || strings.Contains(body, "space:/") {
			t.Fatalf("local memory epoch leaked cloud guidance: %.2000s", body)
		}
		p.call(http.MethodDelete, "/api/v1/memories", nil, http.StatusNoContent, nil)
		if _, err := os.Stat(summaryPath); !os.IsNotExist(err) {
			t.Fatalf("summary still present after legacy reset: %v", err)
		}
	})
}
