package wire

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	capturedomain "github.com/mochyai/mochy/internal/capture/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// experienceProc is a compat process whose recordings keep their bytes in
// a root of their own, apart from the files root.
func experienceProc(t *testing.T, db store.DB) (*compatProc, string) {
	t.Helper()
	dir := t.TempDir()
	plan, err := hostdomain.Plan(hostdomain.BinaryServer, hostdomain.RawConfig{Form: hostdomain.FormSingle, DSN: "sqlite:unused",
		BlobDir: t.TempDir(), ExperienceBlobDir: dir, Listen: "127.0.0.1:0", RootKey: kernel.NewSecret("compat-root"),
		Timings: hostdomain.DefaultTimings()})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ExperienceBlob != hostdomain.BlobLocalFS || plan.Cfg.ExperienceRetention != capturedomain.DefaultRetention {
		t.Fatalf("plan %s %v", plan.ExperienceBlob, plan.Cfg.ExperienceRetention)
	}
	p := &compatProc{t: t, proc: &readiness{}}
	rt, err := New(catalog(nil), nil, &keyStore{}, Options{}).Assemble(t.Context(), plan, db, p.proc.get)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	p.rt = rt.(*Runtime)
	p.srv = httptest.NewServer(p.rt.Handler())
	t.Cleanup(func() { stop(t, p.rt) })
	t.Cleanup(p.srv.Close)
	return p, dir
}

func files(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	if err := filepath.WalkDir(filepath.Join(dir, "obj"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// The old recording routes on the assembled stack: a turn uploaded while
// opted in is one recording whose bytes are under the recordings' own
// root; the admin (the single user) lists it and reads its bundle.
func TestCompatExperience(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		p, dir := experienceProc(t, db)
		p.start()
		putPrefs(t, p, `{"experience_improvement_enabled":true}`, http.StatusOK)
		now := time.Now().UTC()
		turn := map[string]any{"schema_version": 1, "sent_at": now, "summary": map[string]string{"title": "T"},
			"events": []map[string]any{{"id": "e1", "kind": "ui_action", "at": now.Add(time.Second)}}}
		var res struct {
			Accepted int            `json:"accepted"`
			Rejected map[string]int `json:"rejected"`
		}
		const turnID = "6f1c2a52-3b5e-4c55-9f61-6f1f3a1d2e7b"
		p.call(http.MethodPut, "/api/v1/experience/turns/"+turnID, turn, http.StatusOK, &res)
		if res.Accepted != 1 || len(res.Rejected) != 0 {
			t.Fatalf("upload %+v", res)
		}
		if n := files(t, dir); n != 1 {
			t.Fatalf("%d files under the recordings' root, want the bundle", n)
		}
		var page struct {
			Items []capturedomain.Capture `json:"items"`
		}
		p.call(http.MethodGet, "/api/v1/experience/recordings?source=client", nil, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].Title != "T" || page.Items[0].EventCount != 1 {
			t.Fatalf("list %+v", page.Items)
		}
		resp, err := testClient.Do(p.request(http.MethodGet, "/api/v1/experience/recordings/"+page.Items[0].ID+"/bundle", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		// The transport decodes the gzip: the request did not ask for one.
		var b capturedomain.Bundle
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&b) != nil || len(b.Events) != 1 || b.Events[0].ID != "e1" {
			t.Fatalf("bundle %d %+v", resp.StatusCode, b)
		}
	})
}

// A chat run's model call is recorded through the assembled stack: the
// router's sender is the recording one, and the recording carries the
// run's lineage. With the switch off the next call is not recorded.
func TestCompatExperienceRecordsModelCalls(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("recorded answer"), fakeoai.Text("unrecorded answer"), fakeoai.Text("recorded again"))
		p, _ := experienceProc(t, db)
		p.start()
		p.configure(up)
		putPrefs(t, p, `{"experience_improvement_enabled":true}`, http.StatusOK)
		r := p.send(p.chat("run-rec", "", "hello"))
		p.waitEntry(r.thread, r.session, func(e oldEntry) bool { return e.LatestRun != nil && e.LatestRun.Status == "succeeded" })
		var page struct {
			Items []capturedomain.Capture `json:"items"`
		}
		eventuallyWire(t, "the call is written", func() bool {
			p.call(http.MethodGet, "/api/v1/experience/recordings?source=server&run=run-rec", nil, http.StatusOK, &page)
			return len(page.Items) == 1
		})
		c := page.Items[0]
		if c.ThreadID != r.thread || c.HasError || c.EventCount < 6 || c.Model == "" {
			t.Fatalf("recording %+v (thread %s)", c, r.thread)
		}
		resp, err := testClient.Do(p.request(http.MethodGet, "/api/v1/experience/recordings/"+c.ID+"/bundle", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b capturedomain.Bundle
		if err := json.NewDecoder(resp.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		var answer []byte
		var config struct {
			BaseURL string `json:"base_url"`
		}
		for _, e := range b.Events {
			if e.Kind == capturedomain.KindProviderConfig {
				if err := json.Unmarshal(e.Meta, &config); err != nil {
					t.Fatal(err)
				}
			}
			if e.SessionID != r.session || e.RunID != "run-rec" {
				t.Fatalf("event lineage %+v", e.Identity)
			}
			if e.Kind == capturedomain.KindLLMResponseBody {
				answer = append(answer, e.Body...)
			}
		}
		if config.BaseURL != up.URL() {
			t.Fatalf("provider_config base_url %q, want the channel's %q", config.BaseURL, up.URL())
		}
		if !strings.Contains(string(answer), "recorded answer") {
			t.Fatalf("response body %q", answer)
		}

		putPrefs(t, p, `{"experience_improvement_enabled":false}`, http.StatusOK)
		r2 := p.send(p.chat("run-off", r.session, "again"))
		p.waitEntry(r2.thread, r2.session, func(e oldEntry) bool { return e.LatestRun != nil && e.LatestRun.Status == "succeeded" })
		putPrefs(t, p, `{"experience_improvement_enabled":true}`, http.StatusOK)
		p.send(p.chat("run-after-off", r.session, "record again"))
		eventuallyWire(t, "the following capture is written", func() bool {
			p.call(http.MethodGet, "/api/v1/experience/recordings?source=server&run=run-after-off", nil, http.StatusOK, &page)
			return len(page.Items) == 1
		})
		p.call(http.MethodGet, "/api/v1/experience/recordings?source=server&run=run-off", nil, http.StatusOK, &page)
		if len(page.Items) != 0 {
			t.Fatalf("call recorded after the switch went off: %+v", page.Items)
		}
	})
}

func eventuallyWire(t *testing.T, what string, ok func() bool) {
	t.Helper()
	testkit.Eventually(t, what, testkit.Patience, ok)
}
