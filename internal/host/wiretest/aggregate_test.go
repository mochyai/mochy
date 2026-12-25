package wiretest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func aggregateDeployConfig(up *fakeoai.Server, grant float64, sourcePolicy modeldomain.RetryPolicy) *wire.DeployConfig {
	outer := modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 0, MaxDelay: 0}
	return &wire.DeployConfig{
		DefaultModel:  "published",
		DefaultModels: []wire.DeployModel{{ID: "published", Name: "Published", ContextWindow: 128000}},
		Retry:         &outer,
		Channels: []wire.DeployChannel{{
			ID:    "public",
			Name:  "public",
			Grant: &grant,
			Retry: &sourcePolicy,
			Models: []wire.DeployBinding{{
				ID:          "published",
				Input:       1000000,
				Output:      2000000,
				SourceOrder: []modeldomain.BindingRef{{Channel: "a"}, {Channel: "b"}, {Channel: "c"}},
			}},
			Sources: []wire.DeployChannel{
				{ID: "c", Name: "c", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-c"), Models: []wire.DeployBinding{{ID: "published", APIModelID: "private-c"}}},
				{ID: "b", Name: "b", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-b"), Models: []wire.DeployBinding{{ID: "published", APIModelID: "private-b"}}},
				{ID: "a", Name: "a", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-a"), Models: []wire.DeployBinding{{ID: "published", APIModelID: "private-a"}}},
			},
		}},
	}
}

func newAggregateAgent(s *nativeAPI) string {
	s.t.Helper()
	var models []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	s.call(http.MethodGet, "/api/models", nil, http.StatusOK, &models)
	at := slices.IndexFunc(models, func(m struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}) bool {
		return m.Name == "Published"
	})
	if at < 0 {
		s.t.Fatalf("missing Published model in catalog %+v", models)
	}
	var a struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/agents", map[string]any{
		"id": "aggregate-agent",
		"spec": map[string]any{
			"name":         "aggregate-agent",
			"instructions": "test",
			"model":        models[at].ID,
			"mode":         "chat",
			"tool_groups":  []string{},
			"skills":       []string{},
		},
	}, http.StatusCreated, &a)
	return a.ID
}

func bindPublishedChannel(s *nativeAPI, clientKey, upstream string, up *fakeoai.Server) {
	s.t.Helper()
	var ch struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/channels", map[string]any{
		"client_key": clientKey,
		"name":       clientKey,
		"base_url":   up.URL(),
		"format":     "openai",
		"formats":    []string{"openai"},
		"location":   map[string]any{"kind": "server"},
		"key":        map[string]any{"plain": "example-" + clientKey},
	}, http.StatusCreated, &ch)
	var models []struct {
		ID      string `json:"id"`
		Key     string `json:"key"`
		Version int    `json:"version"`
	}
	s.call(http.MethodGet, "/api/models", nil, http.StatusOK, &models)
	at := slices.IndexFunc(models, func(m struct {
		ID      string `json:"id"`
		Key     string `json:"key"`
		Version int    `json:"version"`
	}) bool {
		return m.Key == "published"
	})
	if at < 0 {
		s.t.Fatalf("missing published model in catalog %+v", models)
	}
	s.call(http.MethodPost, "/api/catalog/"+models[at].ID+"/bind", map[string]any{
		"version":  models[at].Version,
		"channel":  ch.ID,
		"upstream": upstream,
	}, http.StatusOK, nil)
}

func configurePersonalRoute(s *nativeAPI, up *fakeoai.Server, order []string) {
	s.t.Helper()
	bindPublishedChannel(s, "personal", "personal", up)
	s.call(http.MethodPost, "/api/channels/reorder", map[string]any{"ids": order}, http.StatusNoContent, nil)
}

func checkAggregateSourceRequests(t *testing.T, up *fakeoai.Server, want []string) {
	t.Helper()
	var got []string
	for _, r := range up.ChatRequests() {
		var body struct{ Model string }
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		got = append(got, body.Model)
		if auth := r.Header.Get("Authorization"); auth != "Bearer example-"+strings.TrimPrefix(body.Model, "private-") {
			t.Errorf("model %s got the wrong credential %q", body.Model, auth)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("upstream order %v, want %v", got, want)
	}
}

type usageRow struct {
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
}

func (s *nativeAPI) waitUsage(tree string, from time.Time, n int) []usageRow {
	s.t.Helper()
	var rows []usageRow
	testkit.Eventually(s.t, "usage records", 30*time.Second, func() bool {
		q := url.Values{
			"from": {from.Format(time.RFC3339)},
			"to":   {time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
			"tree": {tree},
		}
		var out struct {
			Requests []usageRow `json:"requests"`
		}
		s.call(http.MethodGet, "/api/usage/requests?"+q.Encode(), nil, http.StatusOK, &out)
		rows = out.Requests
		for _, r := range rows {
			if r.Status == "open" {
				return false
			}
		}
		return len(rows) >= n
	})
	if len(rows) != n {
		s.t.Fatalf("usage records = %+v, want %d", rows, n)
	}
	return rows
}

// TestAggregateRoutesThroughUserAndSourceOrder verifies user-channel vs
// aggregate-source routing order, outer retry restart, manual switch stop,
// and redaction of private source names from public SSE streams.
func TestAggregateRoutesThroughUserAndSourceOrder(t *testing.T) {
	t.Parallel()
	const a, b, c, pers = "private-a", "private-b", "private-c", "personal"
	pass := []string{a, a, b, b, c, c}
	retryOnce := modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 0, MaxDelay: 0, SuspectWindow: 0}
	for _, tc := range []struct {
		name             string
		order            []string
		manual, failLast bool
		want             []string
		notices          []string
	}{
		{"primary succeeds", []string{"managed:public", pers}, false, false, []string{a}, nil},
		{"same source recovers", []string{"managed:public", pers}, false, false, []string{a, a}, nil},
		{"third source succeeds", []string{"managed:public", pers}, false, false, []string{a, a, b, b, c}, nil},
		{"outer retry restarts sources", []string{"managed:public", pers}, false, false, append(slices.Clone(pass), a), nil},
		{"exhausted public falls back to personal", []string{"managed:public", pers}, false, false, append(slices.Repeat(pass, 2), pers), []string{"fallback:public>personal:retries_exhausted"}},
		{"manual still switches sources", []string{"managed:public", pers}, true, false, []string{a, a, b}, nil},
		{"manual stops at exhausted public", []string{"managed:public", pers}, true, true, slices.Repeat(pass, 2), []string{"retry:public:1", "stopped:public:channel_failed"}},
		{"personal wins owner priority", []string{pers, "managed:public"}, false, false, []string{pers}, nil},
		{"personal fails into public", []string{pers, "managed:public"}, false, false, []string{pers, pers, a}, []string{"fallback:personal>public:retries_exhausted"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
				replies := fakeoai.Times(len(tc.want), fakeoai.Fail(http.StatusServiceUnavailable, "private-error"))
				for i, model := range tc.want {
					if model == pers {
						replies[i] = fakeoai.Fail(503, "personal channel busy")
					}
				}
				if !tc.failLast {
					replies[len(replies)-1] = fakeoai.Text("ready")
				}
				up := fakeoai.New(t, replies...)
				s := startNative(t, db, wire.Options{
					Deploy:       aggregateDeployConfig(up, 100, retryOnce),
					RetryBackoff: func(int) time.Duration { return 0 },
				})
				configurePersonalRoute(s, up, tc.order)
				if tc.manual {
					s.call(http.MethodPut, "/api/model/settings", map[string]bool{"manual_channel_switch": true}, http.StatusOK, nil)
				}
				adm := s.newTree(newAggregateAgent(s), "hello")
				events := s.openStream(adm).toEnd()
				checkAggregateSourceRequests(t, up, tc.want)
				if got := nativeModelNotices(t, events); !slices.Equal(got, tc.notices) {
					t.Fatalf("public notices %v, want %v", got, tc.notices)
				}
				if end := events[len(events)-1].Type; tc.failLast && end != "RUN_ERROR" || !tc.failLast && (end != "RUN_FINISHED" || nativeText(events) != "ready") {
					t.Fatalf("events %s, text %q", nativeEventTypes(events), nativeText(events))
				}
				for _, e := range events {
					if strings.Contains(e.Raw, "private-") {
						t.Fatalf("private source in public stream: %s", e.Raw)
					}
				}
			})
		})
	}
}

// TestAggregateSourceResponseTimeout verifies first-frame and idle source
// timeouts fail over silently to the next source inside an aggregate channel.
func TestAggregateSourceResponseTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		policy modeldomain.RetryPolicy
		hold   int
	}{
		{"before first frame", modeldomain.RetryPolicy{MaxRetries: 0, AttemptLimits: modeldomain.AttemptLimits{FirstFrameTimeout: time.Second}}, 0},
		{"idle after content", modeldomain.RetryPolicy{MaxRetries: 0, AttemptLimits: modeldomain.AttemptLimits{IdleTimeout: time.Second}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
				gate := fakeoai.NewGate()
				defer gate.Release()
				up := fakeoai.New(t,
					fakeoai.Reply{Hold: gate, HoldBefore: tc.hold, Content: []string{"partial", "tail"}},
					fakeoai.Text("recovered"))
				s := startNative(t, db, wire.Options{Deploy: aggregateDeployConfig(up, 100, tc.policy)})
				adm := s.newTree(newAggregateAgent(s), "hello")
				events := s.openStream(adm).toEnd()
				checkAggregateSourceRequests(t, up, []string{"private-a", "private-b"})
				h := s.nativeHistory(adm.Branch)
				if events[len(events)-1].Type != "RUN_FINISHED" || len(nativeModelNotices(t, events)) != 0 || len(h) == 0 || h[len(h)-1].text() != "recovered" {
					t.Fatalf("events %s, history %s", nativeEventTypes(events), nativeTexts(h))
				}
			})
		})
	}
}

// TestStopActiveAggregateSource verifies stopping a run mid-stream or during
// source retry backoff ends stopped without touching backup sources.
func TestStopActiveAggregateSource(t *testing.T) {
	t.Parallel()
	retryOnce := modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 0, MaxDelay: 0, SuspectWindow: 0}
	for _, phase := range []string{"stream", "retry backoff"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
				gate := fakeoai.NewGate()
				defer gate.Release()
				reply := fakeoai.Reply{Content: []string{"partial", "tail"}, Hold: gate, HoldBefore: 2}
				policy := retryOnce
				if phase == "retry backoff" {
					reply = fakeoai.Fail(503, "busy")
					policy = modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 2 * time.Minute, MaxDelay: 2 * time.Minute}
				}
				up := fakeoai.New(t, reply, fakeoai.Text("unexpected backup"))
				s := startNative(t, db, wire.Options{Deploy: aggregateDeployConfig(up, 100, policy)})
				body := nativeMessage(newAggregateAgent(s), "stop this run")
				var adm nativeAdmission
				from := time.Now().UTC().Add(-time.Minute)
				s.call(http.MethodPost, "/api/trees", body, http.StatusAccepted, &adm)
				st := s.openStream(adm)
				if phase == "stream" {
					st.until(func(e nativeEvent) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
				} else if rows := s.waitUsage(adm.Tree, from, 1); rows[0].Status != "failed" {
					t.Fatalf("expected the first source to have failed: %+v", rows)
				}
				s.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
				es := st.toEndBy(time.Now().Add(15 * time.Second))
				var run struct{ Outcome struct{ Kind string } }
				s.call(http.MethodGet, "/api/runs/"+adm.Run, nil, http.StatusOK, &run)
				if run.Outcome.Kind != "stopped" || es[len(es)-1].Type != "RUN_FINISHED" || len(nativeModelNotices(t, es)) != 0 {
					t.Fatalf("outcome %s, events %s", run.Outcome.Kind, nativeEventTypes(es))
				}
				checkAggregateSourceRequests(t, up, []string{"private-a"})
			})
		})
	}
}

// TestTargetedPublicSwitchDuringSourceBackoff verifies that a targeted switch
// interrupts an aggregate source's retry backoff and emits the public
// provider_fallback notice to the chosen personal channel.
func TestTargetedPublicSwitchDuringSourceBackoff(t *testing.T) {
	t.Parallel()
	matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Fail(503, "busy"), fakeoai.Text("selected"))
		policy := modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 2 * time.Minute, MaxDelay: 2 * time.Minute}
		s := startNative(t, db, wire.Options{Deploy: aggregateDeployConfig(up, 100, policy)})
		bindPublishedChannel(s, "middle", "middle", up)
		configurePersonalRoute(s, up, []string{"managed:public", "middle", "personal"})
		from := time.Now().UTC().Add(-time.Minute)
		adm := s.newTree(newAggregateAgent(s), "hello")
		if rows := s.waitUsage(adm.Tree, from, 1); rows[0].Status != "failed" {
			t.Fatalf("first attempt %+v", rows)
		}
		s.call(http.MethodPost, "/api/branches/"+adm.Branch+"/switch-channel", map[string]string{
			"from": "managed:public", "to": "personal",
		}, http.StatusOK, nil)
		deadline := time.Now().Add(15 * time.Second)
		events := s.openStreamBy(adm, deadline).toEndBy(deadline)
		checkAggregateSourceRequests(t, up, []string{"private-a", "personal"})
		if nativeText(events) != "selected" || !slices.Equal(nativeModelNotices(t, events), []string{"fallback:public>personal:skipped"}) {
			t.Fatalf("answer %q, notices %v", nativeText(events), nativeModelNotices(t, events))
		}
	})
}
