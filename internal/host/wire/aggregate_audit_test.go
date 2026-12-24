package wire

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func aggregateAuditDeployConfig(up *fakeoai.Server, grant float64, sourcePolicy modeldomain.RetryPolicy) *DeployConfig {
	outer := modeldomain.RetryPolicy{MaxRetries: 1, InitialDelay: 0, MaxDelay: 0}
	return &DeployConfig{
		DefaultModel:  "published",
		DefaultModels: []DeployModel{{ID: "published", Name: "Published", ContextWindow: 128000}},
		Retry:         &outer,
		Channels: []DeployChannel{{
			ID:    "public",
			Name:  "public",
			Grant: &grant,
			Retry: &sourcePolicy,
			Models: []DeployBinding{{
				ID:          "published",
				Input:       1000000,
				Output:      2000000,
				SourceOrder: []modeldomain.BindingRef{{Channel: "a"}, {Channel: "b"}, {Channel: "c"}},
			}},
			Sources: []DeployChannel{
				{ID: "c", Name: "c", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-c"), Models: []DeployBinding{{ID: "published", APIModelID: "private-c"}}},
				{ID: "b", Name: "b", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-b"), Models: []DeployBinding{{ID: "published", APIModelID: "private-b"}}},
				{ID: "a", Name: "a", Format: "openai", BaseURL: up.URL(), Key: kernel.NewSecret("example-a"), Models: []DeployBinding{{ID: "published", APIModelID: "private-a"}}},
			},
		}},
	}
}

func checkAggregateSourceAuditRequests(t *testing.T, up *fakeoai.Server, want []string) {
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

func checkAggregateSourceAudit(t *testing.T, db store.DB, publicID string, recovered bool) {
	t.Helper()
	type attempt struct {
		Seq                   int
		Source, Model, Status string
		Input, Output         int
	}
	var got []attempt
	err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		rows, err := query.Of(snap).Query(`SELECT a.source_attempt,a.source_id,a.source_model,a.status,a.input,a.output
		FROM usage_source_attempts a JOIN usage_records head ON head.request_id=? AND a.owner=head.owner AND a.logical_id=head.logical_id
		ORDER BY a.source_attempt`, publicID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a attempt
			if err := rows.Scan(&a.Seq, &a.Source, &a.Model, &a.Status, &a.Input, &a.Output); err != nil {
				return err
			}
			got = append(got, a)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []attempt{{1, "a", "private-a", "failed", 7, 2}}
	if recovered {
		want = append(want, attempt{2, "b", "private-b", "completed", 5, 3})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("operator audit %+v, want %+v", got, want)
	}
}

func readNativeTerminalType(t *testing.T, p *compatProc, branch, run string, client *http.Client) string {
	t.Helper()
	q := url.Values{"run": {run}, "profile": {"3"}}
	req := p.request(http.MethodGet, "/api/branches/"+url.PathEscape(branch)+"/events?"+q.Encode(), nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d, want 200", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if len(data) == 0 {
				continue
			}
			raw := strings.Join(data, "\n")
			data = nil
			var ev struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal([]byte(raw), &ev); err != nil {
				t.Fatalf("event %q: %v", raw, err)
			}
			if ev.Type == "RUN_FINISHED" || ev.Type == "RUN_ERROR" {
				return ev.Type
			}
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read events: %v", err)
	}
	t.Fatal("events stream ended without a terminal event")
	return ""
}

// TestAggregatePublicBillMatchesSourceAudit verifies on both SQLite and
// PostgreSQL that metered source failures are billed, stop fallback once the
// public grant is exhausted, hide private source details from public APIs, and
// reconcile against usage_source_attempts via the same public request_id.
// It stays in white-box package wire because it joins private usage tables.
func TestAggregatePublicBillMatchesSourceAudit(t *testing.T) {
	t.Parallel()
	matrix.Fresh(t, Migrations(), func(t *testing.T, fresh func(*testing.T) store.DB) {
		// Each engine owns its stores and upstreams, so the real timeouts can overlap.
		t.Parallel()
		for _, tc := range []struct {
			name    string
			grant   float64
			recover bool
			timeout string
		}{
			{"backup serves after metered failure", 100, true, ""},
			{"failed usage exhausts balance", 11, false, ""},
			{"idle timeout after usage exhausts balance", 11, false, "idle_timeout"},
			{"first response timeout after usage exhausts balance", 11, false, "first_frame_timeout"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				// Use a fresh database per subcase so grant balances do not carry over.
				subDB := fresh(t)
				first := fakeoai.Reply{
					Content:      []string{"abandoned"},
					Usage:        &fakeoai.Usage{PromptTokens: 7, CompletionTokens: 2, TotalTokens: 9},
					Inject:       fakeoai.MalformedChunk,
					InjectBefore: 4,
				}
				policy := modeldomain.RetryPolicy{MaxRetries: 0}
				var minWait time.Duration
				if tc.timeout != "" {
					gate := fakeoai.NewGate()
					defer gate.Release()
					first.Inject = ""
					first.Hold, first.HoldBefore = gate, 4
					if tc.timeout == "first_frame_timeout" {
						first.Content = nil
						first.HoldBefore = 3
						policy.FirstFrameTimeout = 2 * time.Second
						// Usage ends the receive timeout, but the public route still
						// waits for actual output until its first-frame deadline.
						minWait = 120 * time.Second
					} else {
						policy.IdleTimeout = 2 * time.Second
						minWait = policy.IdleTimeout
					}
				}
				ok := fakeoai.Reply{
					Content: []string{"replacement"},
					Usage:   &fakeoai.Usage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8},
				}
				up := fakeoai.New(t, first, ok)
				p := newCompatProcWith(t, subDB, Options{Deploy: aggregateAuditDeployConfig(up, tc.grant, policy)})
				p.start()

				var models []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				}
				p.call(http.MethodGet, "/api/models", nil, http.StatusOK, &models)
				at := slices.IndexFunc(models, func(m struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				}) bool {
					return m.Name == "Published"
				})
				if at < 0 {
					t.Fatalf("missing Published model in catalog %+v", models)
				}
				var ag struct {
					ID string `json:"id"`
				}
				p.call(http.MethodPost, "/api/agents", map[string]any{
					"id": "aggregate-agent",
					"spec": map[string]any{
						"name":         "aggregate-agent",
						"instructions": "test",
						"model":        models[at].ID,
						"mode":         "chat",
						"tool_groups":  []string{},
						"skills":       []string{},
					},
				}, http.StatusCreated, &ag)

				var adm struct {
					Run    string `json:"run"`
					Tree   string `json:"tree"`
					Branch string `json:"branch"`
				}
				started := time.Now()
				p.call(http.MethodPost, "/api/trees", map[string]any{
					"key":     "aggregate-audit-key",
					"message": map[string]any{"content": "hello"},
					"agent":   map[string]any{"preset_id": ag.ID},
				}, http.StatusAccepted, &adm)
				terminal := readNativeTerminalType(t, p, adm.Branch, adm.Run, &http.Client{})
				if elapsed := time.Since(started); elapsed < minWait {
					t.Errorf("%s ended after %s, want at least %s", tc.timeout, elapsed, minWait)
				}

				sent := []string{"private-a"}
				input, output, charge, end, status := 7, 2, 11.0, "RUN_ERROR", "failed"
				if tc.recover {
					sent = append(sent, "private-b")
					input, output, charge, end, status = 12, 5, 22.0, "RUN_FINISHED", "completed"
				}
				checkAggregateSourceAuditRequests(t, up, sent)
				if terminal != end {
					t.Fatalf("terminal event %s, want %s", terminal, end)
				}

				var officials struct {
					Channels []struct {
						ID      string
						Balance *float64
					}
				}
				p.call(http.MethodGet, "/api/v1/providers/official", nil, http.StatusOK, &officials)
				if len(officials.Channels) != 1 || officials.Channels[0].ID != "managed:public" || officials.Channels[0].Balance == nil {
					t.Fatalf("missing public balance: %+v", officials)
				}
				if got, want := *officials.Channels[0].Balance, tc.grant-charge; got != want {
					t.Fatalf("official balance %v, want %v", got, want)
				}

				q := url.Values{
					"tree": {adm.Tree},
					"from": {time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)},
					"to":   {time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
				}
				var raw json.RawMessage
				p.call(http.MethodGet, "/api/usage/requests?"+q.Encode(), nil, http.StatusOK, &raw)
				if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "source_id") {
					t.Fatalf("private data in public bill: %s", raw)
				}
				var bill struct {
					Requests []struct {
						ID      string `json:"request_id"`
						Channel string `json:"channel_id"`
						Model   string `json:"upstream_model"`
						Status  string
						Usage   struct{ Input, Output int }
					}
				}
				if err := json.Unmarshal(raw, &bill); err != nil {
					t.Fatal(err)
				}
				if len(bill.Requests) != 1 {
					t.Fatalf("public bill = %s", raw)
				}
				row := bill.Requests[0]
				if row.Channel != "managed:public" || row.Model != "published" || row.Status != status || row.Usage.Input != input || row.Usage.Output != output {
					t.Fatalf("public bill = %s", raw)
				}
				checkAggregateSourceAudit(t, subDB, row.ID, tc.recover)
			})
		}
	})
}
