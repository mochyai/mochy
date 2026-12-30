package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
	"github.com/mochyai/mochy/internal/usage/httpapi"
)

var h0 = time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

func request(id string, owner kernel.OwnerID, at time.Time, in int64) app.RequestRow {
	return app.RequestRow{
		ID: domain.RequestID(id), StartedAt: at, Status: domain.StatusCompleted, EndedAt: at.Add(time.Second),
		Attribution: domain.Attribution{Owner: owner, TreeID: "t1", Purpose: "run",
			CatalogModelID: "m", ChannelID: "c", UpstreamModel: "up"},
		Usage: domain.TokenUsage{Known: true, Input: in},
	}
}

// fixture gives two owners rows under the same tree and run ids; owner a's
// token counts are 1, owner b's are 1000.
func fixture() *views {
	data := map[kernel.OwnerID]ownerData{}
	for o, n := range map[kernel.OwnerID]int64{"o-a": 1, "o-b": 1000} {
		tok, cnt := domain.Tokens{Input: n}, domain.Counts{Completed: 1}
		data[o] = ownerData{
			hours: []app.HourRow{{Hour: h0, CatalogModelID: "m", ChannelID: "c", Counts: cnt, Tokens: tok}},
			trees: map[kernel.TreeID][]app.TreeRow{"t1": {{CatalogModelID: "m", Counts: cnt, Tokens: tok}}},
			runs: map[kernel.RunID]map[domain.Scope]app.RunTotals{"r1": {
				domain.ScopeSelf:    {Counts: cnt, Tokens: tok},
				domain.ScopeLineage: {Counts: cnt, Tokens: domain.Tokens{Input: 2 * n}},
				domain.ScopeSubtree: {Counts: cnt, Tokens: domain.Tokens{Input: 3 * n}},
			}},
			requests: []app.RequestRow{
				request("q1-"+string(o), o, h0, n),
				request("q2-"+string(o), o, h0.Add(time.Minute), n),
				request("q3-"+string(o), o, h0.Add(time.Minute), n),
			},
		}
	}
	return &views{data: data}
}

func handler(v *views) http.Handler {
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		OwnerStats: app.NewOwnerStats(v), ConversationUsage: app.NewConversationUsage(v),
		RunUsage: app.NewRunUsage(v), ListRequests: app.NewListRequests(v),
	})
	return mux
}

// serve sends GET target as owner; an empty owner sends no Principal.
func serve(t *testing.T, h http.Handler, owner kernel.OwnerID, target string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner, Subject: "s"}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: body %q is not JSON: %v", target, rec.Body.String(), err)
	}
	return rec.Code, body
}

var dayRange = "from=" + url.QueryEscape(h0.Add(-time.Hour).Format(time.RFC3339)) +
	"&to=" + url.QueryEscape(h0.Add(2*time.Hour).Format(time.RFC3339))

// input digs the first input token count out of a response body.
func input(t *testing.T, body map[string]any, path ...string) float64 {
	t.Helper()
	var cur any = body
	for _, p := range path {
		switch c := cur.(type) {
		case map[string]any:
			cur = c[p]
		case []any:
			if len(c) == 0 {
				t.Fatalf("empty list at %q in %v", p, body)
			}
			cur = c[0].(map[string]any)[p]
		}
	}
	f, ok := cur.(float64)
	if !ok {
		t.Fatalf("no number at %v in %v", path, body)
	}
	return f
}

func TestOwnerIsolation(t *testing.T) {
	h := handler(fixture())
	for _, tc := range []struct {
		target string
		path   []string
		want   float64 // owner a's value; owner b's is 1000 times it
	}{
		{"/usage/stats?" + dayRange, []string{"hours", "tokens", "input"}, 1},
		{"/usage/trees/t1", []string{"models", "tokens", "input"}, 1},
		{"/usage/runs/r1", []string{"tokens", "input"}, 1},
		{"/usage/runs/r1?scope=lineage", []string{"tokens", "input"}, 2},
		{"/usage/runs/r1?scope=subtree", []string{"tokens", "input"}, 3},
		{"/usage/requests?" + dayRange, []string{"requests", "usage", "input"}, 1},
	} {
		for owner, scale := range map[kernel.OwnerID]float64{"o-a": 1, "o-b": 1000} {
			code, body := serve(t, h, owner, tc.target)
			if code != http.StatusOK {
				t.Fatalf("%s as %s: status %d %v", tc.target, owner, code, body)
			}
			if got := input(t, body, tc.path...); got != tc.want*scale {
				t.Errorf("%s as %s: input = %v, want %v", tc.target, owner, got, tc.want*scale)
			}
		}
	}
	// An owner with no data sees empty results, not another owner's.
	code, body := serve(t, h, "o-none", "/usage/requests?"+dayRange)
	if code != http.StatusOK || len(body["requests"].([]any)) != 0 {
		t.Fatalf("requests of o-none = %d %v", code, body)
	}
}

func TestRequestsPaging(t *testing.T) {
	v := fixture()
	h := handler(v)
	var ids []string
	target := "/usage/requests?" + dayRange + "&limit=2&purpose=run&tree=t1&run=r1"
	for range 3 {
		code, body := serve(t, h, "o-a", target)
		if code != http.StatusOK {
			t.Fatalf("status %d %v", code, body)
		}
		var last map[string]any
		for _, r := range body["requests"].([]any) {
			last = r.(map[string]any)
			ids = append(ids, last["request_id"].(string))
		}
		next, _ := body["next_cursor"].(string)
		if next == "" {
			break
		}
		// The token an earlier server minted for the same place: servers of
		// adjacent versions read each other's tokens.
		earlier := base64.RawURLEncoding.EncodeToString([]byte(`{"t":"` + last["started_at"].(string) + `","id":"` + last["request_id"].(string) + `"}`))
		if next != earlier {
			t.Fatalf("next_cursor = %q, an earlier server minted %q", next, earlier)
		}
		target = "/usage/requests?" + dayRange + "&limit=2&cursor=" + next
	}
	if want := []string{"q1-o-a", "q2-o-a", "q3-o-a"}; len(ids) != 3 || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("paged ids = %v, want %v", ids, want)
	}
	if f := v.lastFilter; f.Purpose != "" || f.TreeID != "" {
		t.Fatalf("second page filter = %+v, want only the range", f)
	}
	_, _ = serve(t, h, "o-a", "/usage/requests?"+dayRange+"&purpose=run&tree=t1&run=r1")
	if f := v.lastFilter; f.Purpose != "run" || f.TreeID != "t1" || f.RunID != "r1" || !f.From.Equal(h0.Add(-time.Hour)) {
		t.Fatalf("filter = %+v", f)
	}
}

func TestErrors(t *testing.T) {
	failing := fixture()
	failing.err = errStorage
	for _, tc := range []struct {
		name   string
		v      *views
		owner  kernel.OwnerID
		target string
		status int
		code   string
	}{
		{"no principal", fixture(), "", "/usage/trees/t1", http.StatusUnauthorized, "unauthorized"},
		{"missing from", fixture(), "o-a", "/usage/stats?to=2026-10-30T10:00:00Z", http.StatusBadRequest, "bad_request"},
		{"stats off the hour", fixture(), "o-a", "/usage/stats?from=2026-10-30T09:30:00Z&to=2026-10-30T10:00:00Z",
			http.StatusBadRequest, "invalid_query"},
		{"unknown scope", fixture(), "o-a", "/usage/runs/r1?scope=all", http.StatusBadRequest, "invalid_query"},
		{"bad run id", fixture(), "o-a", "/usage/runs/r:1", http.StatusBadRequest, "bad_request"},
		{"bad tree filter", fixture(), "o-a", "/usage/requests?" + dayRange + "&tree=a/b", http.StatusBadRequest, "bad_request"},
		{"bad cursor", fixture(), "o-a", "/usage/requests?" + dayRange + "&cursor=!!", http.StatusBadRequest, "bad_request"},
		{"cursor with trailing data", fixture(), "o-a", "/usage/requests?" + dayRange + "&cursor=" +
			base64.RawURLEncoding.EncodeToString([]byte(`{"t":"2026-10-30T09:00:00Z","id":"q1-o-a"}{}`)), http.StatusBadRequest, "bad_request"},
		{"limit over max", fixture(), "o-a", "/usage/requests?" + dayRange + "&limit=201", http.StatusBadRequest, "invalid_query"},
		{"limit not a number", fixture(), "o-a", "/usage/requests?" + dayRange + "&limit=x", http.StatusBadRequest, "bad_request"},
		{"bad order", fixture(), "o-a", "/usage/requests?" + dayRange + "&order=newest", http.StatusBadRequest, "invalid_query"},
		{"bad order uppercase", fixture(), "o-a", "/usage/requests?" + dayRange + "&order=DESC", http.StatusBadRequest, "invalid_query"},
		{"channel too long", fixture(), "o-a", "/usage/requests?" + dayRange + "&channel=" + strings.Repeat("a", 129), http.StatusBadRequest, "bad_request"},
		{"channel control char", fixture(), "o-a", "/usage/requests?" + dayRange + "&channel=ch%0a1", http.StatusBadRequest, "bad_request"},
		{"channel del char", fixture(), "o-a", "/usage/requests?" + dayRange + "&channel=ch%7f1", http.StatusBadRequest, "bad_request"},
		{"storage failure", failing, "o-a", "/usage/trees/t1", http.StatusInternalServerError, "internal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := serve(t, handler(tc.v), tc.owner, tc.target)
			if code != tc.status || body["error"] != tc.code {
				t.Fatalf("status %d %v, want %d %s", code, body, tc.status, tc.code)
			}
		})
	}
}

// An upstream that reported no usage lists as null usage, not zero tokens.
func TestUnknownUsageIsNull(t *testing.T) {
	v := fixture()
	d := v.data["o-a"]
	d.requests[0].Usage = domain.TokenUsage{}
	v.data["o-a"] = d
	_, body := serve(t, handler(v), "o-a", "/usage/requests?"+dayRange)
	rows := body["requests"].([]any)
	if u, ok := rows[0].(map[string]any)["usage"]; !ok || u != nil {
		t.Fatalf("unknown usage = %v (present %v), want null", u, ok)
	}
	if rows[1].(map[string]any)["usage"] == nil {
		t.Fatal("known usage listed as null")
	}
}

func TestRequestsChannelAndOrder(t *testing.T) {
	v := fixture()
	d := v.data["o-a"]
	d.requests[0].Attribution.ChannelID = "managed:a"
	d.requests[1].Attribution.ChannelID = "managed:b"
	d.requests[2].Attribution.ChannelID = "managed:a"
	v.data["o-a"] = d
	h := handler(v)

	// Explicit order=asc matches default ascending order and forwards ChannelID.
	code, body := serve(t, h, "o-a", "/usage/requests?"+dayRange+"&channel=managed:a&order=asc")
	if code != http.StatusOK {
		t.Fatalf("status %d %v", code, body)
	}
	if v.lastFilter.ChannelID != "managed:a" || v.lastFilter.Desc {
		t.Fatalf("filter = %+v, want channel=managed:a desc=false", v.lastFilter)
	}
	rows := body["requests"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["request_id"] != "q1-o-a" || rows[1].(map[string]any)["request_id"] != "q3-o-a" {
		t.Fatalf("asc channel rows = %v", rows)
	}

	// order=desc paginates newest first across multiple pages.
	var descIDs []string
	target := "/usage/requests?" + dayRange + "&limit=2&order=desc"
	for range 3 {
		code, body := serve(t, h, "o-a", target)
		if code != http.StatusOK {
			t.Fatalf("desc status %d %v", code, body)
		}
		if !v.lastFilter.Desc {
			t.Fatalf("expected Desc=true on %s", target)
		}
		for _, r := range body["requests"].([]any) {
			descIDs = append(descIDs, r.(map[string]any)["request_id"].(string))
		}
		next, _ := body["next_cursor"].(string)
		if next == "" {
			break
		}
		target = "/usage/requests?" + dayRange + "&limit=2&order=desc&cursor=" + next
	}
	if want := []string{"q3-o-a", "q2-o-a", "q1-o-a"}; len(descIDs) != 3 || descIDs[0] != want[0] || descIDs[1] != want[1] || descIDs[2] != want[2] {
		t.Fatalf("desc paged ids = %v, want %v", descIDs, want)
	}

	// 128-byte printable channel ID is accepted at the upper length boundary.
	maxCh := strings.Repeat("c", 128)
	code, body = serve(t, h, "o-a", "/usage/requests?"+dayRange+"&channel="+maxCh)
	if code != http.StatusOK || v.lastFilter.ChannelID != maxCh {
		t.Fatalf("128-byte channel: status %d filter %+v body %v", code, v.lastFilter, body)
	}
}

func TestRequestsCostMicro(t *testing.T) {
	v := fixture()
	d := v.data["o-a"]
	// Non-zero CostMicro and Searches are serialized directly.
	d.requests[0].CostMicro = 42
	d.requests[0].Usage.Searches = 3
	// Zero CostMicro and Searches are omitted.
	d.requests[1].CostMicro = 0
	// Unknown usage with zero CostMicro omits cost_micro.
	d.requests[2].Usage = domain.TokenUsage{}
	d.requests[2].CostMicro = 0
	v.data["o-a"] = d

	code, body := serve(t, handler(v), "o-a", "/usage/requests?"+dayRange)
	if code != http.StatusOK {
		t.Fatalf("status %d %v", code, body)
	}
	rows := body["requests"].([]any)
	if got := rows[0].(map[string]any)["cost_micro"]; got != float64(42) {
		t.Fatalf("cost_micro = %v, want 42", got)
	}
	if got := rows[0].(map[string]any)["usage"].(map[string]any)["searches"]; got != float64(3) {
		t.Fatalf("usage.searches = %v, want 3", got)
	}
	if _, present := rows[1].(map[string]any)["usage"].(map[string]any)["searches"]; present {
		t.Fatalf("zero searches should be omitted, got %v", rows[1])
	}
	if _, present := rows[1].(map[string]any)["cost_micro"]; present {
		t.Fatalf("zero cost_micro should be omitted, got %v", rows[1])
	}
	if _, present := rows[2].(map[string]any)["cost_micro"]; present {
		t.Fatalf("unknown usage should omit cost_micro, got %v", rows[2])
	}
}
