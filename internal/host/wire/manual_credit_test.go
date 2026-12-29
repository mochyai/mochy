package wire

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestAdminCreditsOnlyMeteredChannels(t *testing.T) {
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		deploy := testDeploy()
		deploy.Channels[0].Grant = new(2.0)
		mux := http.NewServeMux()
		newModelStack(t, db, deploy).registerModel(mux)
		post := func(admin bool, channel, amount string, want int, applied string) {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/admin/channels/"+channel+"/credits", strings.NewReader(`{"owner":"member","credit_id":"receipt","amount_micro":`+amount+`}`))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(identity.WithPrincipal(t.Context(), kernel.Principal{Owner: "operator", Admin: admin}))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%d want %d: %s", w.Code, want, w.Body)
			}
			if want == 200 && (!strings.Contains(w.Body.String(), `"balance_micro":2000003`) || !strings.Contains(w.Body.String(), `"applied":`+applied)) {
				t.Fatal(w.Body)
			}
		}
		post(false, "managed:managed-test", "3", 403, "")
		post(true, "missing", "3", 404, "")
		post(true, "managed:managed-test", "3", 200, "true")
		post(true, "managed:managed-test", "3", 200, "false")
		post(true, "managed:managed-test", "4", 409, "")
	})
}

func TestAdminCreditsSharedPoolChannel(t *testing.T) {
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		grant := 2.0
		deploy := testDeploy()
		deploy.Channels = []DeployChannel{
			{ID: "ch-a", Format: "openai", BaseURL: "https://a.example/v1", Grant: &grant, CreditPool: "pool-1", Models: []DeployBinding{{ID: "gpt-4"}}},
			{ID: "ch-b", Format: "openai", BaseURL: "https://b.example/v1", Grant: &grant, CreditPool: "pool-1", Models: []DeployBinding{{ID: "gpt-4"}}},
		}
		mux := http.NewServeMux()
		newModelStack(t, db, deploy).registerModel(mux)

		credit := func(channel, id, amount, wantBal string) {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/admin/channels/"+channel+"/credits",
				strings.NewReader(`{"owner":"member","credit_id":"`+id+`","amount_micro":`+amount+`}`))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(identity.WithPrincipal(t.Context(), kernel.Principal{Owner: "operator", Admin: true}))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"balance_micro":`+wantBal) {
				t.Fatalf("POST %s -> %d %s (want balance_micro %s)", channel, w.Code, w.Body.String(), wantBal)
			}
		}
		credit("managed:ch-a", "r1", "3", "2000003")
		credit("managed:ch-b", "r2", "4", "2000007")

		// Synthetic pool key is not a real deployment channel and must return 404.
		req := httptest.NewRequest(http.MethodPost, "/admin/channels/managed:pool-1/credits",
			strings.NewReader(`{"owner":"member","credit_id":"r3","amount_micro":2}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(identity.WithPrincipal(t.Context(), kernel.Principal{Owner: "operator", Admin: true}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("POST synthetic pool key -> %d %s, want 404", w.Code, w.Body.String())
		}
	})
}
