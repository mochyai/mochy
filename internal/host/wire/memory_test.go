package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func memoryOn() Options {
	cfg := memorydomain.DefaultConfig()
	cfg.Enabled = true
	return Options{Memory: cfg}
}

// The capabilities say whether memory is on, so a client never has to read a
// missing route as "off": off, memory is false and its sections are not served;
// on, memory is true and they are.
func TestCapabilitiesMemoryMatchesItsRoutes(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		for _, on := range []bool{false, true} {
			opt, want := Options{}, http.StatusNotFound
			if on {
				opt, want = memoryOn(), http.StatusOK
			}
			p := newWireProcWith(t, db, opt)
			var caps struct {
				Memory *bool `json:"memory"`
			}
			p.call(http.MethodGet, "/api/capabilities", nil, http.StatusOK, &caps)
			if caps.Memory == nil {
				t.Fatalf("memory on=%v: capabilities has no memory field", on)
			}
			if *caps.Memory != on {
				t.Fatalf("memory on=%v: capabilities.memory = %v", on, *caps.Memory)
			}
			p.call(http.MethodGet, "/api/memory/sections", nil, want, nil)
		}
	})
}

// memoryCard is a valid topic card whose body is body, for a librarian write.
func memoryCard(t *testing.T, id, title, body string) string {
	t.Helper()
	raw, err := memorydomain.FormatCard(memorydomain.Card{ID: id, Title: title, Summary: title,
		Origin: memorydomain.OriginBackground, UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// librarianWrite is a librarian reply writing content at path via MemoryWrite,
// then its final reply.
func librarianWrite(t *testing.T, relPath, content, episode string) []fakeoai.Reply {
	t.Helper()
	args, err := json.Marshal(map[string]string{"path": relPath, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	return []fakeoai.Reply{{ToolCalls: []fakeoai.ToolCall{{ID: "call_write", Name: "MemoryWrite", Arguments: string(args)}}},
		fakeoai.Text(episode)}
}

// makeCursorDueNow backdates the source cursor so the fixed-window
// debounce is immediately elapsed in integration tests, then wakes maintenance
// through PUT /api/memory/settings.
func makeCursorDueNow(t *testing.T, p *wireProc, db store.DB, branch string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Minute)
	if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		res, err := query.Of(tx).Exec(`UPDATE memory_cursors SET due_at = ? WHERE branch_id = ? AND due_at IS NOT NULL`, past, branch)
		if err != nil {
			return err
		}
		return query.ExpectOne(res)
	}); err != nil {
		t.Fatal(err)
	}
	p.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true}, http.StatusOK, nil)
}

// converse starts a conversation keyed key on the native route with the
// agent preset, and waits for its run to finish.
func converse(t *testing.T, p *wireProc, key, preset, text string) string {
	t.Helper()
	var adm struct {
		Run    string `json:"run"`
		Branch string `json:"branch"`
	}
	p.call(http.MethodPost, "/api/trees", map[string]any{"key": key, "message": map[string]any{"content": text},
		"agent": map[string]any{"preset_id": preset}}, http.StatusAccepted, &adm)
	if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
		t.Fatalf("run %s ended with %s", adm.Run, end)
	}
	return adm.Branch
}

type memoryProgress struct {
	upTo, episodes, maintTrees, liveMaint int64
}

func readMemoryProgress(db store.DB, branch string) (memoryProgress, error) {
	var m memoryProgress
	err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		q := query.Of(h)
		if err := q.QueryRow(`SELECT branch_up_to_seq FROM memory_cursors WHERE branch_id = ?`, branch).Scan(&m.upTo); err != nil {
			return err
		}
		if err := q.QueryRow(`SELECT count(*) FROM branch_episodes`).Scan(&m.episodes); err != nil {
			return err
		}
		if err := q.QueryRow(`SELECT count(*) FROM activity_trees`).Scan(&m.maintTrees); err != nil {
			return err
		}
		return q.QueryRow(`SELECT count(*) FROM conv_branches WHERE deleted = ?`, false).Scan(&m.liveMaint)
	})
	return m, err
}

// Once a branch's fixed-window debounce elapses, it is extracted by one hidden
// librarian run on the worker: the run gets the minimal pure-pull ReadSession
// coordinates and ONLY the 5 Memory* tools + sessions tools (no file tools, no
// question/EveryRun tools), writes a card via MemoryWrite into memory_cards,
// and advances the cursor without writing retired branch_episodes or
// files_entries. The librarian's tree is listed nowhere and deleted after.
func TestMemoryLibrarianExtractsOnWorker(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		relPath := memorydomain.GlobalCardsPrefix + "indent.md"
		up := fakeoai.New(t, fakeoai.Text("noted"))
		up.Enqueue(librarianWrite(t, relPath, memoryCard(t, "c-indent", "Indentation", "The user indents with tabs."),
			"Saved indentation preference card.")...)
		p := newWireProcWith(t, db, memoryOn())
		p.start()
		p.configure(up)
		p.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true, "model": p.model.ID}, http.StatusOK, nil)
		branch := converse(t, p, "mem", p.agent, "I always indent with tabs.")
		makeCursorDueNow(t, p, db, branch)

		testkit.EventuallyNoError(t, "the librarian run to settle", testkit.Patience, func() error {
			m, err := readMemoryProgress(db, branch)
			if err != nil {
				return err
			}
			if m.upTo < 2 || m.episodes != 0 || m.liveMaint != 1 || m.maintTrees != 1 {
				return fmt.Errorf("progress %+v, want cursor moved, 0 episodes, and only the user's branch left\n%s", m, memoryDiagnostics(db))
			}
			return nil
		})
		reqs := up.ChatRequests()
		if len(reqs) != 3 {
			t.Fatalf("upstream requests = %d, want chat + two librarian rounds", len(reqs))
		}
		lib := string(reqs[1].Body)
		for _, want := range []string{"ReadSession(", "includeContext: true", `"name":"MemoryWrite"`, `"name":"MemoryRead"`, `"name":"ListSessions"`, `"name":"ReadSession"`, "memory librarian"} {
			if !strings.Contains(lib, want) {
				t.Fatalf("librarian request lacks %q: %.2000s", want, lib)
			}
		}
		if strings.Contains(lib, "I always indent with tabs.") {
			t.Fatalf("pure-pull librarian request unexpectedly pushed conversation transcript inline: %.2000s", lib)
		}
		for _, banned := range []string{"AskUserQuestion", `"name":"Write"`, `"name":"Read"`, `"name":"exec_command"`, `"name":"Agent"`, `"name":"SendMessage"`, `"name":"MonitorList"`} {
			if strings.Contains(lib, banned) {
				t.Fatalf("librarian request offers disallowed tool %s: %.2000s", banned, lib)
			}
		}
		var cards, cloudRows int64
		var body string
		if err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
			q := query.Of(h)
			if err := q.QueryRow(`SELECT count(*) FROM memory_cards WHERE rel_path = ?`, relPath).Scan(&cards); err != nil {
				return err
			}
			if err := q.QueryRow(`SELECT body FROM memory_cards WHERE rel_path = ?`, relPath).Scan(&body); err != nil {
				return err
			}
			return q.QueryRow(`SELECT count(*) FROM files_entries`).Scan(&cloudRows)
		}); err != nil {
			t.Fatal(err)
		}
		if cards != 1 || !strings.Contains(body, "The user indents with tabs.") || cloudRows != 0 {
			t.Fatalf("cards=%d body=%q cloudRows=%d, want 1 card in DB and 0 files_entries", cards, body, cloudRows)
		}
	})
}

// A memory model the owner picks by its catalog name runs the librarian,
// not the model the conversation ran on; a model the catalog lacks is
// refused.
func TestMemoryModelChosenByNameRunsTheLibrarian(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		relPath := memorydomain.GlobalCardsPrefix + "tabs.md"
		up := fakeoai.New(t, fakeoai.Text("noted"))
		up.Enqueue(librarianWrite(t, relPath, memoryCard(t, "c-tabs", "Tabs", "The user indents with tabs."),
			"The user stated an indentation preference.")...)
		p := newWireProcWith(t, db, memoryOn())
		p.start()
		p.configure(up)
		var ch, m struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
		}
		p.call(http.MethodPost, "/api/channels", map[string]any{"name": "librarian", "base_url": up.URL(), "format": "openai",
			"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-librarian"}}, http.StatusCreated, &ch)
		p.call(http.MethodPost, "/api/catalog", map[string]any{"name": "Librarian", "capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192}}, http.StatusCreated, &m)
		p.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{"version": m.Version, "channel": ch.ID,
			"upstream": "librarian-model"}, http.StatusOK, nil)
		p.call(http.MethodPut, "/api/memory/settings", map[string]any{"model": "no-such-model"}, http.StatusBadRequest, nil)
		var got struct {
			Model string `json:"model"`
		}
		p.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true, "model": "Librarian"}, http.StatusOK, &got)
		if got.Model != "Librarian" {
			t.Fatalf("saved model = %q, want the name as chosen", got.Model)
		}
		branch := converse(t, p, "name", p.agent, "I always indent with tabs.")
		makeCursorDueNow(t, p, db, branch)
		testkit.EventuallyNoError(t, "the librarian run to settle", testkit.Patience, func() error {
			m, err := readMemoryProgress(db, branch)
			if err != nil {
				return err
			}
			if m.upTo < 2 || m.episodes != 0 {
				return fmt.Errorf("progress %+v, want the cursor moved and 0 episodes\n%s", m, memoryDiagnostics(db))
			}
			return nil
		})
		reqs := up.ChatRequests()
		if len(reqs) != 3 {
			t.Fatalf("upstream requests = %d, want chat + two librarian rounds", len(reqs))
		}
		for i, r := range reqs {
			want := "librarian-model"
			if i == 0 {
				want = "fake-model"
			}
			var req struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(r.Body, &req); err != nil {
				t.Fatal(err)
			}
			if req.Model != want {
				t.Fatalf("upstream request %d model = %q, want %q", i, req.Model, want)
			}
		}
	})
}

// With MemoryDir set and cloud space disabled, existing legacy cards in
// MemoryDir are seeded once into the DB, the librarian writes cards into the
// DB and mirrors them asynchronously to MemoryDir (zero files_entries rows),
// DELETE /api/memory clears the DB and prunes mirrored cards (preserving
// unmanaged legacy files), and authenticated deployments refuse MemoryDir.
func TestMemoryLocalDirSeedMirrorAndAuthGuard(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		memDir := filepath.Join(t.TempDir(), "memories")
		seedCardDir := filepath.Join(memDir, memorydomain.GlobalDir, memorydomain.CardsSubdir)
		if err := os.MkdirAll(seedCardDir, 0o700); err != nil {
			t.Fatal(err)
		}
		seedPath := filepath.Join(seedCardDir, "spaces.md")
		if err := os.WriteFile(seedPath, []byte(memoryCard(t, "c-spaces", "Prefer spaces", "Use two spaces.")), 0o600); err != nil {
			t.Fatal(err)
		}
		relPath := memorydomain.GlobalCardsPrefix + "indent.md"
		mirroredPath := filepath.Join(memDir, filepath.FromSlash(relPath))
		cfg := memorydomain.DefaultConfig()
		cfg.Enabled = true
		cfg.ConsolidationModel = "Fake"
		up := fakeoai.New(t, fakeoai.Text("local reply"))
		up.Enqueue(librarianWrite(t, relPath, memoryCard(t, "c-indent", "Indentation", "The user indents with tabs."),
			"Saved indentation preference card.")...)
		p := newWireProcPlan(t, db, Options{Memory: cfg, DisableCloudSpace: true}, localMemoryPlan(t, memDir))
		p.start()
		p.configure(up)
		p.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true}, http.StatusOK, nil)
		p.call(http.MethodPost, "/api/agents", map[string]any{"id": "no-mem-tools", "spec": map[string]any{"name": "no-mem-tools",
			"instructions": "test", "model": p.model.ID, "mode": "agent", "tool_groups": []string{}, "skills": []string{}}},
			http.StatusCreated, nil)
		branch := converse(t, p, "local-1", "no-mem-tools", "I always indent with tabs.")
		makeCursorDueNow(t, p, db, branch)

		// An agent run without memory tools reads the derived summary of the
		// seeded card and is told it has read-only access to memory summaries.
		body := string(up.ChatRequests()[0].Body)
		if !strings.Contains(body, "Prefer spaces") || !strings.Contains(body, "read-only access to memory summaries") {
			t.Fatalf("local memory epoch lacks seeded summary or read-only note: %.2000s", body)
		}
		if strings.Contains(body, "cloud_pull") || strings.Contains(body, "space:/") {
			t.Fatalf("local memory epoch leaked cloud guidance: %.2000s", body)
		}
		testkit.EventuallyNoError(t, "the librarian's card in DB and mirrored to disk", testkit.Patience, func() error {
			content, err := os.ReadFile(mirroredPath)
			if err != nil {
				return err
			}
			if !strings.Contains(string(content), "The user indents with tabs.") {
				return fmt.Errorf("unexpected mirrored card content: %q", content)
			}
			m, err := readMemoryProgress(db, branch)
			if err != nil {
				return err
			}
			if m.upTo < 2 || m.episodes != 0 {
				return fmt.Errorf("progress %+v, want the cursor moved and 0 episodes", m)
			}
			var cloudRows int64
			if err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
				return query.Of(h).QueryRow(`SELECT count(*) FROM files_entries`).Scan(&cloudRows)
			}); err != nil {
				return err
			}
			if cloudRows != 0 {
				return fmt.Errorf("files_entries = %d, want 0 when MemoryDir is set", cloudRows)
			}
			return nil
		})

		// DELETE /api/memory clears memory_cards atomically and prunes
		// mirror-managed files via KindMirror while preserving pre-existing
		// unmanaged files.
		p.call(http.MethodDelete, "/api/memory", nil, http.StatusNoContent, nil)
		testkit.EventuallyNoError(t, "mirrored card pruned after reset", testkit.Patience, func() error {
			if _, err := os.Stat(mirroredPath); !os.IsNotExist(err) {
				return fmt.Errorf("mirrored card still exists: %v", err)
			}
			return nil
		})
		if _, err := os.Stat(seedPath); err != nil {
			t.Fatalf("pre-existing unmanaged seed file %s was unexpectedly deleted: %v", seedPath, err)
		}

		raw := localMemoryPlan(t, memDir).Cfg
		raw.Identity = hostdomain.IdentityOIDC
		if _, err := hostdomain.Plan(hostdomain.BinaryServer, raw); !errors.Is(err, hostdomain.ErrAxisProviderNotAllowed) || !strings.Contains(err.Error(), "requires single-tenant local identity") {
			t.Fatalf("Plan with authenticated MemoryDir = %v, want local identity error", err)
		}
	})
}

// memoryDiagnostics lists memory's work items, cursors and state, for a
// failure message.
func memoryDiagnostics(db store.DB) string {
	var b strings.Builder
	err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		q := query.Of(h)
		rows, err := q.Query(`SELECT kind, state, due, failures, payload FROM work_items WHERE kind LIKE 'memory.%' ORDER BY seq`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var kind string
			var state, failures int64
			var due time.Time
			var payload []byte
			if err := rows.Scan(&kind, &state, &due, &failures, &payload); err != nil {
				rows.Close()
				return err
			}
			fmt.Fprintf(&b, "item %s state=%d due=%v fail=%d %s\n", kind, state, due, failures, payload)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = q.Query(`SELECT branch_id, branch_up_to_seq, due_at, closed FROM memory_cursors`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var br string
			var up int64
			var due *time.Time
			var closed bool
			if err := rows.Scan(&br, &up, &due, &closed); err != nil {
				rows.Close()
				return err
			}
			fmt.Fprintf(&b, "cursor %s up=%d due=%v closed=%v\n", br, up, due, closed)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var active string
		var fail int64
		if err := q.QueryRow(`SELECT active_run_id, fail_count FROM memory_state`).Scan(&active, &fail); err != nil {
			fmt.Fprintf(&b, "state err %v\n", err)
		} else {
			fmt.Fprintf(&b, "state active=%q fail=%d\n", active, fail)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(&b, "debug err %v", err)
	}
	return b.String()
}

// localMemoryPlan is the single form on the local identity with memory mirrored
// to dir.
func localMemoryPlan(t *testing.T, dir string) hostdomain.DeploymentPlan {
	t.Helper()
	plan, err := hostdomain.Plan(hostdomain.BinaryServer, hostdomain.RawConfig{Form: hostdomain.FormSingle, DSN: "sqlite:unused",
		BlobDir: t.TempDir(), Listen: "127.0.0.1:0", RootKey: kernel.NewSecret("wire-root"),
		Timings: hostdomain.DefaultTimings(), MemoryDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
