package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
)

// A route that fails unexpectedly answers a bare 500 and logs the cause
// with its path once; a missing monitor is the client's 404 and logs
// nothing.
func TestServeTreeLogsTheCauseOfA500(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		code   int
		body   string
		logged bool
	}{
		{"internal", errors.New("db down secret"), 500, `{"error":"internal_error","message":"Internal Server Error"}`, true},
		{"not found", fmt.Errorf("monitor m1: %w", store.ErrNotFound), 404, `{"error":"not_found","message":"monitor not found"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := testkit.CaptureLogs(t)
			r := httptest.NewRequest(http.MethodGet, "/trees/t1/monitors", nil)
			r.SetPathValue("tree", "t1")
			r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: "o1"}))
			w := httptest.NewRecorder()
			serveTree(w, r, func(domain.Reach) (any, error) { return nil, c.err })
			if w.Code != c.code || w.Body.String() != c.body+"\n" {
				t.Fatalf("= %d %s, want %d %s", w.Code, w.Body, c.code, c.body)
			}
			got := logs.String()
			if !c.logged {
				if got != "" {
					t.Fatalf("a %d was logged: %s", c.code, got)
				}
				return
			}
			if strings.Count(got, "\n") != 1 || !strings.Contains(got, "monitor/httpapi") ||
				!strings.Contains(got, "/trees/t1/monitors") || !strings.Contains(got, "db down secret") {
				t.Fatalf("log = %q, want one line with the path and the cause", got)
			}
		})
	}
}
