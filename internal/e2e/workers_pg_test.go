//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The peer observes the scheduled monitor before its creator exits, then
// takes the due work and delivers one notice to the original conversation.
func TestMonitorFiresOnSurvivingPeer(t *testing.T) {
	t.Parallel()
	dsn := pgEngine.dsn(t)
	dir := t.TempDir()
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), leaseFlags...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), leaseFlags...)
	up := fakeoai.New(t)
	preset := a.configure(up, "shell")
	at := dueIn(10 * time.Second)
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{monitorCall("reminder", "meeting", at, "")}}, fakeoai.Text("set"), fakeoai.Text("noted"))
	adm := a.newTree(preset, "remind me")
	if es := a.follow(adm, "").toEnd(t); text(es) != "set" {
		t.Fatalf("setup: %s", types(es))
	}
	id := taskIDs(t, up.ChatRequests()[1].Body, "reminder")["reminder"]
	if _, ok := b.monitorStatuses(adm.Tree)[id]; !ok {
		t.Fatal("monitor missing on peer")
	}
	a.kill()
	if !time.Now().Before(at) {
		t.Fatal("monitor already due before takeover")
	}
	eventually(t, "peer to finish the reminder", func() bool {
		return b.monitorStatuses(adm.Tree)[id] == "done" && len(up.ChatRequests()) >= 3 && !b.activity()[adm.Branch].Running
	})
	reqs := up.ChatRequests()
	if len(reqs) != 3 || strings.Count(string(reqs[2].Body), "<monitor-task>") != 1 || !strings.Contains(string(reqs[2].Body), id) {
		t.Fatalf("expected one wake for %s, got %d requests: %s", id, len(reqs), reqs[2].Body)
	}
}

// Both servers can claim maintenance. Advancing just the pending cursor
// avoids waiting for the debounce window or changing worker timings.
func TestLibrarianSettlesOnceAcrossPeers(t *testing.T) {
	dsn := pgEngine.dsn(t)
	dir := t.TempDir()
	conf := filepath.Join(dir, "deploy.yaml")
	if err := os.WriteFile(conf, []byte("memories:\n  enabled: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	blobs := s3server.Start(t)
	blobs.Bucket(t, "memory")
	opts := []string{"-conf", conf, "--blob-url", blobs.URL("memory", "mochy/")}
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), opts...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), opts...)
	card, err := memorydomain.FormatCard(memorydomain.Card{ID: "c-indent", Title: "Indentation", Summary: "Indentation",
		Origin: memorydomain.OriginBackground, UpdatedAt: time.Now().UTC(), Body: "The user indents with tabs."})
	if err != nil {
		t.Fatal(err)
	}
	path := "space:/" + memorydomain.CloudRoot + "/" + memorydomain.GlobalCardsPrefix + "indent.md"
	args, err := json.Marshal(map[string]string{"file_path": path, "content": string(card)})
	if err != nil {
		t.Fatal(err)
	}
	up := fakeoai.New(t, fakeoai.Text("noted"))
	hold := fakeoai.NewGate()
	defer hold.Release()
	lib := fakeoai.New(t, fakeoai.Reply{Hold: hold, ToolCalls: []fakeoai.ToolCall{{ID: "write", Name: "Write", Arguments: string(args)}}}, fakeoai.Text("Saved indentation preference."))
	preset := a.configure(up)
	model := configureModel(a.client, lib, "librarian")
	settings := map[string]any{"enabled": true, "model": model}
	a.call(http.MethodPut, "/api/memory/settings", settings, http.StatusOK, nil)
	adm := a.newTree(preset, "I indent with tabs.")
	if es := a.follow(adm, "").toEnd(t); text(es) != "noted" {
		t.Fatalf("foreground: %s", types(es))
	}
	expireMemoryWindow(t, dsn)
	b.call(http.MethodPut, "/api/memory/settings", settings, http.StatusOK, nil)
	select {
	case <-hold.Reached():
	case <-time.After(time.Minute):
		t.Fatal("librarian did not reach its model")
	}
	checkList := func(peer *proc) {
		t.Helper()
		entries := peer.activity()
		if len(entries) != 1 || entries[adm.Branch].Branch != adm.Branch {
			t.Fatalf("want only the foreground conversation, got %v", entries)
		}
	}
	checkList(a)
	checkList(b)
	hold.Release()
	for _, peer := range []*proc{a, b} {
		eventually(t, "one card and the generated summary on both peers", func() bool {
			var status struct {
				Ready bool `json:"ready"`
				Cards int  `json:"max_thread_count"`
			}
			peer.call(http.MethodGet, "/api/memory/readiness?min_consolidated_threads=1", nil, http.StatusOK, &status)
			return status.Ready && status.Cards == 1
		})
		checkList(peer)
	}
	reqs := lib.ChatRequests()
	if len(reqs) != 2 || !strings.Contains(string(reqs[0].Body), "ReadSession(") || len(up.ChatRequests()) != 1 {
		t.Fatalf("foreground calls %d, librarian calls %d", len(up.ChatRequests()), len(reqs))
	}
}
