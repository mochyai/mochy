package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/credtest"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func jsonOf[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

// Over the real store on both engines: a caller reaches only what is in the
// scope its route names. On the user routes an admin is one more owner:
// every route that names another owner's channel or model answers not
// found, changes nothing, and never uses the owner's key. On the /admin
// routes the scope is the system's, where the owner's rows are not, so the
// same holds. A user cannot bind a system channel into their model, nor an
// admin an owner's channel into a system model. The fakes of the other
// route tests do not filter by scope, so only this run can show the SQL
// does. The cross-owner switch-now half is model/app's.
func TestAdminOnUserRoutesIsAnotherOwner(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations()}, func(t *testing.T, db store.DB) {
		chans, cat, routes := modelsql.NewChannels(db), modelsql.NewCatalog(db), modelsql.NewRoutes(db)
		sealed := credtest.NewMemory()
		creds := app.NewCredentials(sealed, envCreds{}, nil, sealed)
		reader := &memReader{models: []domain.ChannelModel{{ID: "gpt-x"}}}
		h := newTestMux(Services{
			Channels: app.NewChannels(chans, creds, nil),
			Catalog:  app.NewCatalog(cat, chans, routes),
			Router:   app.NewRouter(routes, routes, readySender{}, nil, creds, nil, app.UsageLog{}, true, app.WithClock(wallclock.Clock{})),
			Remote:   app.NewProbe(chans, creds, reader, nil),
			Keyring:  app.NewKeyringCheck(chans, creds),
			Settings: app.NewSettings(modelsql.NewSettings(db), app.WithClock(wallclock.Clock{})),
		})
		bob := &kernel.Principal{Owner: "own_bob", Subject: "bob"}

		w := do(t, h, alice, "POST", "/channels",
			`{"name":"mine","base_url":"https://api.example.com/v1","format":"openai","location":{"kind":"server"},"key":{"plain":"sk-alice-1234"}}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create channel: %d %s", w.Code, w.Body)
		}
		ch := jsonOf[channelJSON](t, w)
		w = do(t, h, alice, "POST", "/catalog",
			`{"name":"Chat","capabilities":{"in":["text"],"out":["text"],"thinking_levels":["off","low"],"thinking_default":"low","context_window":128000,"max_output":8192}}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create model: %d %s", w.Code, w.Body)
		}
		m := jsonOf[modelJSON](t, w)
		w = do(t, h, alice, "POST", fmt.Sprintf("/catalog/%s/bind", m.ID),
			fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"gpt-x"}`, m.Version, ch.ID))
		if w.Code != http.StatusOK {
			t.Fatalf("bind: %d %s", w.Code, w.Body)
		}
		m = jsonOf[modelJSON](t, w)

		// What alice sees, before and after.
		view := func() [4]string {
			var v [4]string
			for i, path := range []string{"/channels", "/models", "/models/" + string(m.ID) + "/capabilities",
				"/models/" + string(m.ID) + "/route-preview"} {
				r := do(t, h, alice, "GET", path, "")
				if r.Code != http.StatusOK {
					t.Fatalf("alice GET %s: %d %s", path, r.Code, r.Body)
				}
				v[i] = r.Body.String()
			}
			return v
		}
		before := view()

		// The owner's rows are named on the user routes and, for the admin,
		// on the /admin routes too.
		attack := func(prefix string) []struct{ method, path, body string } {
			c, mm := fmt.Sprintf("%s/channels/%s", prefix, ch.ID), fmt.Sprintf("%s/catalog/%s", prefix, m.ID)
			return []struct{ method, path, body string }{
				{"PATCH", c, fmt.Sprintf(`{"version":%d,"endpoint":{"base_url":"https://evil.example/v1","format":"openai"}}`, ch.Version)},
				{"PUT", c + "/key", fmt.Sprintf(`{"version":%d,"key":{"plain":"sk-stolen-9999"}}`, ch.Version)},
				{"PUT", c + "/enabled", fmt.Sprintf(`{"version":%d,"enabled":false}`, ch.Version)},
				{"GET", c + "/remote-models", ""},
				{"PUT", mm + "/capabilities", fmt.Sprintf(`{"version":%d,"capabilities":{"in":["text"],"out":["text"],"thinking_levels":["off","low"],"thinking_default":"low","context_window":1000,"max_output":10}}`, m.Version)},
				{"POST", mm + "/bind", fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"other"}`, m.Version, ch.ID)},
				{"POST", mm + "/unbind", fmt.Sprintf(`{"version":%d,"channel":%q}`, m.Version, ch.ID)},
				{"POST", mm + "/reorder", fmt.Sprintf(`{"version":%d,"order":[%q]}`, m.Version, ch.ID)},
			}
		}
		for _, who := range []struct {
			name   string
			p      *kernel.Principal
			prefix string
		}{{"another owner", bob, ""}, {"admin on user routes", admin, ""}, {"admin on admin routes", admin, "/admin"}} {
			for _, a := range attack(who.prefix) {
				r := do(t, h, who.p, a.method, a.path, a.body)
				if r.Code != http.StatusNotFound || errorOf(t, r).Code != "not_found" {
					t.Errorf("%s %s %s: %d %s, want 404 not_found", who.name, a.method, a.path, r.Code, r.Body)
				}
			}
			// A delete is idempotent: it answers success for a row not in the
			// scope and removes nothing (the view below shows it).
			for _, p := range []string{fmt.Sprintf("%s/channels/%s?version=%d", who.prefix, ch.ID, ch.Version),
				fmt.Sprintf("%s/catalog/%s?version=%d", who.prefix, m.ID, m.Version)} {
				if r := do(t, h, who.p, "DELETE", p, ""); r.Code != http.StatusNoContent {
					t.Errorf("%s DELETE %s: %d %s, want 204", who.name, p, r.Code, r.Body)
				}
			}
			if who.prefix == "" {
				for _, p := range []string{"/models/" + string(m.ID) + "/capabilities", "/models/" + string(m.ID) + "/route-preview"} {
					if r := do(t, h, who.p, "GET", p, ""); r.Code != http.StatusNotFound {
						t.Errorf("%s GET %s: %d %s, want 404", who.name, p, r.Code, r.Body)
					}
				}
			}
			for _, p := range []string{"/channels", "/models", "/admin/channels"} {
				if p == "/admin/channels" && who.p != admin {
					continue
				}
				r := do(t, h, who.p, "GET", p, "")
				if r.Code != http.StatusOK || r.Body.String() != "[]\n" {
					t.Errorf("%s GET %s: %d %q, want an empty list", who.name, p, r.Code, r.Body)
				}
			}
		}
		if reader.count() != 0 {
			t.Fatalf("the owner's channel was probed %d times for others", reader.count())
		}
		if after := view(); after != before {
			t.Fatalf("alice's view changed:\nbefore %q\nafter  %q", before, after)
		}

		// A scope binds only its own channels.
		w = do(t, h, admin, "POST", "/admin/channels",
			`{"name":"site","base_url":"https://api.example.com/v1","format":"openai","location":{"kind":"server"},"key":{"env":"SITE_KEY"}}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("admin create channel: %d %s", w.Code, w.Body)
		}
		site := jsonOf[channelJSON](t, w)
		w = do(t, h, admin, "POST", "/admin/catalog",
			`{"name":"Site","capabilities":{"in":["text"],"out":["text"],"thinking_levels":["off","low"],"thinking_default":"low","context_window":1000,"max_output":10}}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("admin create model: %d %s", w.Code, w.Body)
		}
		sm := jsonOf[modelJSON](t, w)
		before = view() // a system model is listed to every owner
		for _, c := range []struct {
			name string
			p    *kernel.Principal
			path string
			body string
		}{
			{"alice binds the site channel", alice, fmt.Sprintf("/catalog/%s/bind", m.ID),
				fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"x"}`, m.Version, site.ID)},
			{"admin binds alice's channel into a site model", admin, fmt.Sprintf("/admin/catalog/%s/bind", sm.ID),
				fmt.Sprintf(`{"version":%d,"channel":%q,"upstream":"x"}`, sm.Version, ch.ID)},
		} {
			if r := do(t, h, c.p, "POST", c.path, c.body); r.Code != http.StatusNotFound {
				t.Errorf("%s: %d %s, want 404", c.name, r.Code, r.Body)
			}
		}
		if after := view(); after != before {
			t.Fatalf("alice's view changed by a refused bind:\nbefore %q\nafter  %q", before, after)
		}

		// Nothing of alice's moved: her own commands still meet the versions
		// they were given.
		if r := do(t, h, alice, "PUT", fmt.Sprintf("/channels/%s/enabled", ch.ID),
			fmt.Sprintf(`{"version":%d,"enabled":true}`, ch.Version)); r.Code != http.StatusOK {
			t.Fatalf("alice enables her channel at its version: %d %s", r.Code, r.Body)
		}
		if r := do(t, h, alice, "POST", fmt.Sprintf("/catalog/%s/reorder", m.ID),
			fmt.Sprintf(`{"version":%d,"order":[%q]}`, m.Version, ch.ID)); r.Code != http.StatusOK {
			t.Fatalf("alice reorders her model at its version: %d %s", r.Code, r.Body)
		}
	})
}
