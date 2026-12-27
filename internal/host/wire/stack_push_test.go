package wire

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestPushCapabilityAndRoutes(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		for _, enabled := range []bool{false, true} {
			opt := Options{}
			if enabled {
				opt.Push = testPushConfig(t)
			}
			rt, err := New(catalog(nil), nil, &keyStore{}, opt).Assemble(t.Context(), plan, db, booting)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			rt.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
			if want := fmt.Sprintf(`"push":%v`, enabled); !strings.Contains(w.Body.String(), want) {
				t.Errorf("enabled=%v: capabilities %s missing %s", enabled, w.Body.String(), want)
			}
		}
	})
}
