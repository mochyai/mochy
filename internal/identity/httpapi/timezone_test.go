package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/identity/httpapi"
	"github.com/mochyai/mochy/internal/testkit"
)

// A zone the embedded tzdata does not carry is 400; a write that loses
// its version race twice is 409, once is retried and stored.
func TestTimeZoneStatuses(t *testing.T) {
	mw, profiles, accts := services(t)
	h := mw(httpapi.TimeZone(profiles))
	for _, c := range []struct {
		body   string
		racing int
		want   int
		substr string
	}{
		{`{"time_zone":""}`, 0, http.StatusBadRequest, "IANA"},
		{`{"time_zone":"asia/shanghai"}`, 0, http.StatusBadRequest, "IANA"},
		{`{"time_zone":"posixrules"}`, 0, http.StatusBadRequest, "IANA"},
		{`{"time_zone":"Asia/Shanghai"}`, 0, http.StatusOK, `{"time_zone":"Asia/Shanghai"}`},
		{`{"time_zone":"Europe/London"}`, 2, http.StatusConflict, "try again"},
		{`{"time_zone":"Europe/London"}`, 1, http.StatusOK, `{"time_zone":"Europe/London"}`},
	} {
		accts.mu.Lock()
		accts.racing = c.racing
		accts.mu.Unlock()
		w := do(h, http.MethodPut, httpapi.TimeZonePath, "u2", strings.NewReader(c.body), "application/json")
		if w.Code != c.want || !strings.Contains(w.Body.String(), c.substr) {
			t.Fatalf("%s racing %d = %d %s; want %d with %q", c.body, c.racing, w.Code, w.Body, c.want, c.substr)
		}
	}
	if w := do(h, http.MethodGet, httpapi.TimeZonePath, "u2", nil, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"Europe/London"`) {
		t.Fatalf("read back %d %s", w.Code, w.Body)
	}
}

// A route whose store fails answers 500 with its fixed message, never the
// cause, and logs the cause with the path once.
func TestStoreFailuresAreLogged(t *testing.T) {
	mw, profiles, accts := services(t)
	_, account := httpapi.New(profiles).AccountRoutes()
	tz, acc := mw(httpapi.TimeZone(profiles)), mw(account)
	accts.mu.Lock()
	accts.byOwnerErr = errors.New("accounts db down")
	accts.unknownErr = accts.byOwnerErr
	accts.mu.Unlock()
	for _, c := range []struct {
		name, msg string
		send      func() (int, string)
		path      string
	}{
		{"read time zone", "failed to read the time zone", func() (int, string) {
			w := do(tz, http.MethodGet, httpapi.TimeZonePath, "u2", nil, "")
			return w.Code, w.Body.String()
		}, httpapi.TimeZonePath},
		{"store time zone", "failed to store the time zone", func() (int, string) {
			w := do(tz, http.MethodPut, httpapi.TimeZonePath, "u2", strings.NewReader(`{"time_zone":"Asia/Shanghai"}`), "application/json")
			return w.Code, w.Body.String()
		}, httpapi.TimeZonePath},
		{"store avatar", "failed to store avatar", func() (int, string) {
			w := upload(t, acc, "u2", png)
			return w.Code, w.Body.String()
		}, "/user/avatar"},
		{"delete avatar", "failed to delete avatar", func() (int, string) {
			w := do(acc, http.MethodDelete, "/user/avatar", "u2", nil, "")
			return w.Code, w.Body.String()
		}, "/user/avatar"},
		{"read avatar", "failed to read avatar", func() (int, string) {
			w := do(acc, http.MethodGet, "/user/ghost/avatar", "u2", nil, "")
			return w.Code, w.Body.String()
		}, "/user/ghost/avatar"},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := testkit.CaptureLogs(t)
			code, body := c.send()
			if code != http.StatusInternalServerError || body != `{"error":"internal_error","message":"`+c.msg+`"}`+"\n" {
				t.Fatalf("= %d %s, want 500 %q", code, body, c.msg)
			}
			if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "identity/httpapi") ||
				!strings.Contains(got, c.path) || !strings.Contains(got, "accounts db down") {
				t.Fatalf("log = %q, want one line with the path and the cause", got)
			}
		})
	}
}
