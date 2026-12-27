package wiretest

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func TestRunKeyIdempotency(t *testing.T) {
	t.Parallel()
	db, err := pg.Open(t.Context(), matrix.PGDatabase(t), wire.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	gate := fakeoai.NewGate()
	up := fakeoai.New(t, fakeoai.Reply{Content: []string{"one reply"}, Hold: gate, HoldBefore: 1})
	c := newClient(t, db, up)
	body := c.chat("same-key", "one input")
	const n = 10
	type admitResp struct {
		nativeAdmission
		Replayed bool `json:"replayed"`
	}
	replies := make([]string, n)
	statuses := make([]int, n)
	var wg sync.WaitGroup
	ready := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-ready
			r := c.request(http.MethodPost, "/api/trees", body, token)
			replies[i], statuses[i] = r.Body.String(), r.Code
		})
	}
	close(ready)
	select {
	case <-gate.Reached():
	case <-t.Context().Done():
		t.Fatal("model never reached")
	}
	wg.Wait()
	gate.Release()

	var first admitResp
	fresh := 0
	for i, reply := range replies {
		if statuses[i] != http.StatusAccepted {
			t.Fatalf("request %d: %d %s", i, statuses[i], reply)
		}
		var adm admitResp
		if err := json.Unmarshal([]byte(reply), &adm); err != nil {
			t.Fatalf("request %d decode: %v (%s)", i, err, reply)
		}
		if i == 0 {
			first = adm
		}
		if adm.Branch != first.Branch || adm.Run != first.Run || adm.Tree != first.Tree {
			t.Fatalf("request %d admission %+v, want %+v", i, adm.nativeAdmission, first.nativeAdmission)
		}
		if !adm.Replayed {
			fresh++
		}
	}
	if fresh != 1 || first.Branch == "" || first.Run == "" {
		t.Fatalf("fresh admissions = %d, first = %+v", fresh, first)
	}
	ev := c.request(http.MethodGet, "/api/branches/"+first.Branch+"/events?run="+first.Run, "", token)
	fs := frames(t, ev.Body.String())
	if ev.Code != http.StatusOK || len(fs) == 0 || fs[0]["type"] != "RUN_STARTED" || fs[0]["runId"] != "same-key" || fs[len(fs)-1]["type"] != "RUN_FINISHED" {
		t.Fatalf("stream: %d %s", ev.Code, ev.Body.String())
	}

	assertSingle := func() {
		t.Helper()
		var runs int
		if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
			return query.Of(s).QueryRow(`SELECT count(*) FROM execution_runs`).Scan(&runs)
		}); err != nil {
			t.Fatal(err)
		}
		if runs != 1 || len(up.Requests()) != 1 {
			t.Fatalf("runs %d, model calls %d", runs, len(up.Requests()))
		}
	}
	assertSingle()

	r := c.request(http.MethodPost, "/api/trees", body, token)
	var replayed admitResp
	if r.Code != http.StatusAccepted || json.Unmarshal(r.Body.Bytes(), &replayed) != nil ||
		!replayed.Replayed || replayed.Run != first.Run || replayed.Branch != first.Branch {
		t.Fatalf("replay: %d %s", r.Code, r.Body.String())
	}
	ev = c.request(http.MethodGet, "/api/branches/"+replayed.Branch+"/events?run="+replayed.Run, "", token)
	fs = frames(t, ev.Body.String())
	if ev.Code != http.StatusOK || len(fs) == 0 || fs[0]["type"] != "RUN_STARTED" || fs[len(fs)-1]["type"] != "RUN_FINISHED" {
		t.Fatalf("replay stream: %d %s", ev.Code, ev.Body.String())
	}
	assertSingle()

	for _, tc := range []struct {
		name   string
		change func(map[string]any)
	}{
		{"message", func(b map[string]any) {
			b["message"].(map[string]any)["content"] = "different"
		}},
		{"client id", func(b map[string]any) { b["client_id"] = "different-message" }},
		{"model", func(b map[string]any) { b["agent"].(map[string]any)["model"] = "different-model" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b map[string]any
			if err := json.Unmarshal([]byte(body), &b); err != nil {
				t.Fatal(err)
			}
			tc.change(b)
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			r := c.request(http.MethodPost, "/api/trees", string(raw), token)
			var problem struct {
				Error string `json:"error"`
			}
			if r.Code != http.StatusConflict {
				t.Fatalf("changed body: %d %.200s", r.Code, r.Body.String())
			}
			if err := json.Unmarshal(r.Body.Bytes(), &problem); err != nil || problem.Error != "idempotency_conflict" {
				t.Fatalf("changed body: %d %s (%v)", r.Code, r.Body.String(), err)
			}
			assertSingle()
		})
	}
}

func TestRunKeysAreScopedToOwner(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("first owner"), fakeoai.Text("second owner"), fakeoai.Text("third reply"))
		first := newClient(t, db, up)
		second := clientAs(t, first.h, up, otherToken)
		admitAndFinish := func(c *client, key, text, cred string) nativeAdmission {
			t.Helper()
			r := c.request(http.MethodPost, "/api/trees", c.chat(key, text), cred)
			if r.Code != http.StatusAccepted {
				t.Fatalf("POST /api/trees = %d %s", r.Code, r.Body.String())
			}
			var adm nativeAdmission
			if err := json.Unmarshal(r.Body.Bytes(), &adm); err != nil {
				t.Fatalf("decode admission: %v", err)
			}
			ev := c.request(http.MethodGet, "/api/branches/"+adm.Branch+"/events?run="+adm.Run, "", cred)
			fs := frames(t, ev.Body.String())
			if ev.Code != http.StatusOK || len(fs) == 0 || fs[0]["type"] != "RUN_STARTED" || fs[len(fs)-1]["type"] != "RUN_FINISHED" {
				t.Fatalf("stream %d %s", ev.Code, ev.Body.String())
			}
			return adm
		}
		a := admitAndFinish(first, "shared-key", "first question", token)
		b := admitAndFinish(second, "shared-key", "second question", otherToken)
		if a.Branch == b.Branch || len(up.Requests()) != 2 {
			t.Fatal("owners shared an admission")
		}
		if r := second.request(http.MethodPost, "/api/runs/stop", `{"key":"first-next-native"}`, otherToken); r.Code != http.StatusNoContent {
			t.Fatalf("owner stop: %d %s", r.Code, r.Body.String())
		}
		admitAndFinish(first, "first-next-native", "still allowed", token)
	})
}
