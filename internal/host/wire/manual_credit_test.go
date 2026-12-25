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
