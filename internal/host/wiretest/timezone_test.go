package wiretest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

// The user's time zone is served in every form, desktop's local identity
// included, which has no account routes, and beside the account routes'
// /user/ prefix where a login has them; only the signed-in user reaches
// it, and only a zone name is stored.
func TestTimeZoneRouteInEveryForm(t *testing.T) {
	t.Parallel()
	noMachine := func(context.Context, *machineapp.Service, kernel.OwnerID, string, *localroot.Root) (io.Closer, error) {
		return io.NopCloser(nil), nil
	}
	for name, assembled := range map[string]func(t *testing.T) app.Runtime{
		"desktop": func(t *testing.T) app.Runtime {
			return assembleWith(t, sqliteDB(t), wire.Options{LocalMachine: noMachine},
				func(r *domain.RawConfig) { r.Form = domain.FormDesktop })
		},
		"single server":                    func(t *testing.T) app.Runtime { return assemble(t, sqliteDB(t)) },
		"single server with account login": func(t *testing.T) app.Runtime { return assembleInteractiveAdmin(t, sqliteDB(t)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := assembled(t).Handler()
			for _, c := range []struct {
				method, tok, body string
				want              int
				substr            string
			}{
				{"GET", "", "", http.StatusUnauthorized, ""},
				{"PUT", "", `{"time_zone":"Asia/Shanghai"}`, http.StatusUnauthorized, ""},
				{"GET", token, "", http.StatusOK, `{"time_zone":""}`},
				{"PUT", token, `{"time_zone":"Asia/Shanghai"}`, http.StatusOK, `{"time_zone":"Asia/Shanghai"}`},
				{"PUT", token, `{"time_zone":"Asia/Shanghai"}`, http.StatusOK, `{"time_zone":"Asia/Shanghai"}`},
				{"GET", token, "", http.StatusOK, `{"time_zone":"Asia/Shanghai"}`},
				{"PUT", token, `{"time_zone":"Local"}`, http.StatusBadRequest, "IANA"},
				{"PUT", token, `{"time_zone":"Mars/Olympus"}`, http.StatusBadRequest, "IANA"},
				{"PUT", token, `not json`, http.StatusBadRequest, "time_zone"},
				{"GET", token, "", http.StatusOK, `{"time_zone":"Asia/Shanghai"}`},
			} {
				rec := doAPI(h, c.method, "/api/user/time-zone", c.tok, c.body)
				if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.substr) {
					t.Fatalf("%s %s = %d %s; want %d with %q", c.method, c.body, rec.Code, rec.Body.String(), c.want, c.substr)
				}
			}
		})
	}
}
