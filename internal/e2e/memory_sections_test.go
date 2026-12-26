//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func writeMemoryFile(t *testing.T, memDir, rel, body string) {
	t.Helper()
	path := filepath.Join(memDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func cardMarkdown(id, title, summary, body string) string {
	return "---\nid: " + id + "\ntitle: " + title + "\nsummary: " + summary + "\norigin: background\nupdated_at: 2026-12-01T00:00:00Z\n---\n" + body + "\n"
}

// requestWith is the last upstream request whose messages hold text.
func requestWith(t *testing.T, up *fakeoai.Server, text string) []byte {
	t.Helper()
	reqs := up.ChatRequests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if strings.Contains(wireMessagesText(t, reqs[i].Body), text) {
			return reqs[i].Body
		}
	}
	t.Fatalf("no upstream request holds %q", text)
	return nil
}

type epochOnBranch struct {
	Reason   string
	Sections []string
}

func branchEpochs(c *client, branch string) []epochOnBranch {
	c.t.Helper()
	var hist struct {
		Entries []struct {
			Kind string `json:"kind"`
			Body struct {
				Reason string `json:"reason"`
				Env    struct {
					MemorySections []string `json:"memory_sections"`
				} `json:"env"`
			} `json:"body"`
		} `json:"entries"`
	}
	c.call(http.MethodGet, "/api/branches/"+branch+"/history", nil, http.StatusOK, &hist)
	var out []epochOnBranch
	for _, e := range hist.Entries {
		if e.Kind == wire.KindContextEpoch {
			out = append(out, epochOnBranch{e.Body.Reason, e.Body.Env.MemorySections})
		}
	}
	return out
}

// isolateMemoryMaintenance routes background librarian runs to a dedicated
// held fakeoai upstream so tests asserting foreground L0 memory snapshots and
// one-time upgrade seeding never race with background extraction on the
// foreground upstream script.
func isolateMemoryMaintenance(t *testing.T, d *proc) {
	t.Helper()
	hold := fakeoai.NewGate()
	t.Cleanup(hold.Release)
	memUp := fakeoai.New(t, fakeoai.Reply{Content: []string{"ok"}, Hold: hold})
	memModel := configureModel(d.client, memUp, "mem-maintenance")
	d.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true, "model": memModel}, http.StatusOK, nil)
}

// A preset's memory sections load when its conversation opens; another
// preset with other sections on the same branch opens a new epoch for
// them; a chat run of the branch, by override or by a chat preset, sends
// no memory at all.
func TestPresetMemorySectionsOverHTTP(t *testing.T) {
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SKILLS_DIRS", "")
	t.Setenv("MOCHY_MEMORIES_DIR", "")

	const (
		globalFact = "Global pinned fact."
		workFact   = "Work pinned fact."
		homeFact   = "Home pinned fact."
	)
	memDir := filepath.Join(home, ".agents", "memories")
	writeMemoryFile(t, memDir, "global/cards/global.md", cardMarkdown("c-global", "Global", globalFact, globalFact))
	writeMemoryFile(t, memDir, "sections/work/cards/work.md", cardMarkdown("c-work", "Work", workFact, workFact))
	writeMemoryFile(t, memDir, "sections/home/cards/home.md", cardMarkdown("c-home", "Home", homeFact, homeFact))

	up := fakeoai.New(t, fakeoai.Text("work ready"), fakeoai.Text("home ready"),
		fakeoai.Text("chat by override"), fakeoai.Text("chat by preset"))
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	isolateMemoryMaintenance(t, d)

	var listed struct {
		Sections []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"sections"`
	}
	d.call(http.MethodGet, "/api/memory/sections", nil, http.StatusOK, &listed)
	if len(listed.Sections) != 2 || listed.Sections[0].Name != "home" || listed.Sections[1].Name != "work" {
		t.Fatalf("GET /api/memory/sections = %+v", listed.Sections)
	}

	modelID := configureModel(d.client, up, "memory-sections")
	newPreset := func(id, mode string, sections []string) string {
		t.Helper()
		groups := []string{}
		if mode == "agent" {
			groups = []string{"memory"}
		}
		spec := map[string]any{"name": id, "instructions": "Be brief.", "model": modelID, "mode": mode,
			"tool_groups": groups, "skills": []string{}}
		if sections != nil {
			spec["memory_sections"] = sections
		}
		var out struct {
			ID   string `json:"id"`
			Spec struct {
				MemorySections []string `json:"memory_sections"`
			} `json:"spec"`
		}
		d.call(http.MethodPost, "/api/agents", map[string]any{"id": id, "spec": spec}, http.StatusCreated, &out)
		if sections != nil && !slices.Equal(out.Spec.MemorySections, sections) {
			t.Fatalf("preset %s memory_sections = %v, want %v", id, out.Spec.MemorySections, sections)
		}
		return out.ID
	}
	work := newPreset("work-agent", "agent", []string{"work"})
	homeAgent := newPreset("home-agent", "agent", []string{"home"})
	chat := newPreset("plain-chat", "chat", nil)
	run := func(a admission, want string) {
		t.Helper()
		es := d.follow(a, "").toEnd(t)
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != want {
			t.Fatalf("run = %q (%s), want %q", text(es), types(es), want)
		}
	}

	// The work agent opens the conversation with its section loaded and
	// the other one only listed.
	adm := d.newTree(work, "open with work")
	run(adm, "work ready")
	body := requestWith(t, up, "open with work")
	assertMemoryInSnapshot(t, body, workFact)
	assertMemoryInSnapshot(t, body, globalFact)
	if strings.Contains(string(body), "### Section: home") || strings.Contains(string(body), "sections/home/cards/home.md") ||
		!strings.Contains(string(body), "sections/home/summary.md") {
		t.Fatalf("unpinned section loaded or unlisted: %s", body)
	}
	if strings.Contains(string(body), "sections/work/summary.md") {
		t.Fatalf("loaded section still listed: %s", body)
	}

	// Another preset with another section on the same branch.
	run(d.send(adm.Branch, homeAgent, "switch to home"), "home ready")
	body = requestWith(t, up, "switch to home")
	if !strings.Contains(string(body), "### Section: home") || !strings.Contains(string(body), "sections/home/cards/home.md") {
		t.Fatalf("switched preset's section not loaded: %s", body)
	}
	eps := branchEpochs(d.client, adm.Branch)
	if len(eps) != 2 || eps[1].Reason != "memory_scope_changed" || !slices.Equal(eps[1].Sections, []string{"home"}) ||
		!slices.Equal(eps[0].Sections, []string{"work"}) {
		t.Fatalf("epochs after switching presets = %+v", eps)
	}

	// The same agent run as a chat, then a chat preset: no memory, no new
	// epoch.
	noMemory := func(said string) {
		t.Helper()
		msgs := wireMessagesText(t, requestWith(t, up, said))
		for _, fact := range []string{globalFact, workFact, homeFact, "global/cards/", "## Active Cards", "Memory card paths:"} {
			if strings.Contains(msgs, fact) {
				t.Fatalf("chat request for %q carries memory %q: %s", said, fact, msgs)
			}
		}
	}
	override := message(homeAgent, "chat by override please")
	override["agent"].(map[string]any)["chat"] = true
	var a admission
	d.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", override, http.StatusAccepted, &a)
	run(a, "chat by override")
	noMemory("chat by override please")
	run(d.send(adm.Branch, chat, "chat preset please"), "chat by preset")
	noMemory("chat preset please")
	if eps := branchEpochs(d.client, adm.Branch); len(eps) != 2 {
		t.Fatalf("chat runs opened epochs: %+v", eps)
	}

	// Branch history and messages endpoints report epoch_has_memory=true.
	for _, path := range []string{
		"/api/branches/" + adm.Branch + "/history",
		"/api/branches/" + adm.Branch + "/messages",
	} {
		var state struct {
			EpochHasMemory bool `json:"epoch_has_memory"`
		}
		d.call(http.MethodGet, path, nil, http.StatusOK, &state)
		if !state.EpochHasMemory {
			t.Fatalf("GET %s epoch_has_memory = false, want true", path)
		}
	}
}

// When memory is disabled (default), switching between writable and read-only
// agent presets with different MemorySections never opens a second Epoch, and
// history endpoints omit epoch_has_memory.
func TestMemoryOffPresetSwitchDoesNotRebakeOverHTTP(t *testing.T) {
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SKILLS_DIRS", "")
	t.Setenv("MOCHY_MEMORIES_DIR", "")

	up := fakeoai.New(t, fakeoai.Text("writable ok"), fakeoai.Text("readonly ok"))
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	modelID := configureModel(d.client, up, "memory-off-switch")

	newPreset := func(id string, groups, sections []string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		d.call(http.MethodPost, "/api/agents", map[string]any{
			"id": id,
			"spec": map[string]any{
				"name":            id,
				"instructions":    "Be brief.",
				"model":           modelID,
				"mode":            "agent",
				"tool_groups":     groups,
				"skills":          []string{},
				"memory_sections": sections,
			},
		}, http.StatusCreated, &out)
		return out.ID
	}
	writable := newPreset("writer-off", []string{"memory"}, []string{"work"})
	readOnly := newPreset("reader-off", []string{}, []string{"home"})

	adm := d.newTree(writable, "turn 1")
	es1 := d.follow(adm, "").toEnd(t)
	if text(es1) != "writable ok" {
		t.Fatalf("turn 1 = %q (%s)", text(es1), types(es1))
	}
	es2 := d.follow(d.send(adm.Branch, readOnly, "turn 2"), "").toEnd(t)
	if text(es2) != "readonly ok" {
		t.Fatalf("turn 2 = %q (%s)", text(es2), types(es2))
	}
	if eps := branchEpochs(d.client, adm.Branch); len(eps) != 1 {
		t.Fatalf("memory-off preset switch opened extra epochs: %+v", eps)
	}
	var msgs map[string]any
	d.call(http.MethodGet, "/api/branches/"+adm.Branch+"/messages", nil, http.StatusOK, &msgs)
	if _, present := msgs["epoch_has_memory"]; present {
		t.Fatalf("memory-off /messages unexpectedly included epoch_has_memory: %v", msgs)
	}
}

// A memory root left by an earlier release under _global/cards/ is imported
// once into the database under global/cards/ (with relinked frontmatter links)
// without destructively deleting the user's legacy files, mirrored to global/,
// and presented in Epoch with Memory* tools and global/ paths only.
func TestLegacyGlobalDirectorySeedsIntoDBOverHTTP(t *testing.T) {
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SKILLS_DIRS", "")
	t.Setenv("MOCHY_MEMORIES_DIR", "")

	memDir := filepath.Join(home, ".agents", "memories")
	writeMemoryFile(t, memDir, "_global/cards/tea.md",
		"---\nid: c-0123456789ab\ntitle: Tea\nsummary: Drinks tea.\nlinks:\n  - _global/cards/other.md\norigin: background\nupdated_at: 2026-12-01T00:00:00Z\n---\nGreen, mostly.\n")

	up := fakeoai.New(t, fakeoai.Text("first done"))
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	isolateMemoryMaintenance(t, d)
	modelID := configureModel(d.client, up, "legacy-global")
	var preset struct {
		ID string `json:"id"`
	}
	d.call(http.MethodPost, "/api/agents", map[string]any{"id": "writer", "spec": map[string]any{
		"name": "writer", "instructions": "Be brief.", "model": modelID, "mode": "agent",
		"tool_groups": []string{"memory"}, "skills": []string{}}}, http.StatusCreated, &preset)

	es := d.follow(d.newTree(preset.ID, "first conversation"), "").toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "first done" {
		t.Fatalf("run = %q (%s), want first done", text(es), types(es))
	}
	body := requestWith(t, up, "first conversation")
	assertMemoryInSnapshot(t, body, "Drinks tea.")
	for _, want := range []string{"](global/cards/tea.md)", "`global/cards/*.md`", "MemoryWrite"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("request lacks %q: %s", want, body)
		}
	}
	if strings.Contains(wireMessagesText(t, body), "_global") || strings.Contains(string(body), "_global/") {
		t.Fatalf("request names the old directory: %s", body)
	}
	// Mirror exports the relinked card to global/cards/tea.md asynchronously.
	eventually(t, "mirrored global/cards/tea.md", func() bool {
		card, err := os.ReadFile(filepath.Join(memDir, "global", "cards", "tea.md"))
		return err == nil && strings.Contains(string(card), "  - global/cards/other.md\n") && strings.HasSuffix(string(card), "Green, mostly.\n")
	})
}
