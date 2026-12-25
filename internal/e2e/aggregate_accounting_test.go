//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Public API closed-loop check on the real server binary: metered source
// failures deduct balance, backup serves while balance remains, exhausted
// balance blocks further fallback, and public usage bills never leak private
// source identifiers. Full 4-case x 2-engine operator audit reconciliation
// against usage_source_attempts lives in internal/host/wiretest/aggregate_test.go.
func TestAggregatePublicBillAndBalance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		grant   int
		recover bool
	}{
		{"backup serves after metered failure", 100, true},
		{"failed usage exhausts balance", 11, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Inject after the role, text, finish and usage chunks. The upstream
			// has reported billable tokens even though the stream fails.
			first := fakeoai.Reply{
				Content:      []string{"abandoned"},
				Usage:        &fakeoai.Usage{PromptTokens: 7, CompletionTokens: 2, TotalTokens: 9},
				Inject:       fakeoai.MalformedChunk,
				InjectBefore: 4,
			}
			ok := fakeoai.Reply{
				Content: []string{"replacement"},
				Usage:   &fakeoai.Usage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8},
			}
			up := fakeoai.New(t, first, ok)
			s := startServer(t, "server", sqliteEngine.dsn(t), t.TempDir(), "--deploy-config", aggregateRouteConfig(t, up, tc.grant, "{max_retries: 0}"))
			adm := newAggregateRun(s)
			es := s.follow(adm, "").toEnd(t)
			sent := []string{"private-a"}
			input, output, charge, status := 7, 2, 11, "failed"
			if tc.recover {
				sent = append(sent, "private-b")
				input, output, charge, status = 12, 5, 22, "completed"
				s.checkCompleted(adm, es, "replacement")
			} else {
				end := es[len(es)-1]
				if end.Type != "RUN_ERROR" || end.Code != "credits_exhausted" {
					t.Fatalf("expected credits_exhausted after spending the balance, got %s", end.Raw)
				}
				s.checkRun(adm.Branch, adm.Run, "failed", end.Code)
			}
			checkSourceRequests(t, up, sent)
			var officials struct {
				Channels []struct {
					ID      string
					Balance *float64
				}
			}
			s.call(http.MethodGet, "/api/channels/official", nil, http.StatusOK, &officials)
			if len(officials.Channels) != 1 || officials.Channels[0].ID != "managed:public" || officials.Channels[0].Balance == nil {
				t.Fatalf("missing public balance: %+v", officials)
			}
			if got, want := *officials.Channels[0].Balance, float64(tc.grant-charge); got != want {
				t.Fatalf("official balance %v, want %v", got, want)
			}
			q := url.Values{
				"tree": {adm.Tree},
				"from": {time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)},
				"to":   {time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
			}
			var raw json.RawMessage
			s.call(http.MethodGet, "/api/usage/requests?"+q.Encode(), nil, http.StatusOK, &raw)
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
		})
	}
}
