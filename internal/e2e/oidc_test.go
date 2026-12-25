//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// startOIDCServer runs the server on dsn with the old auth block pointed
// at idp; admin is the only sub of admin_subs. It returns the process and
// its address.
func startOIDCServer(t *testing.T, name, dsn string, idp *oidctest.IdP, admin string) (*proc, string) {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "config.yaml")
	body := "auth:\n  enabled: true\n  provider: " + idp.URL() + "\n  client_id: " + oidctest.ClientID +
		"\n  frontend_url: https://app.example\n  admin_subs: [" + admin + "]\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p := startServer(t, name, dsn, filepath.Join(dir, "state"), "-conf", conf)
	return p, strings.TrimPrefix(p.client.base, "http://")
}

// noRedirect is a client that hands back each redirect, as the tests
// follow the login's hops themselves.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout: time.Minute}

func get(t *testing.T, target string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// login runs the old frontend's login as a browser does: /api/auth/login
// on start, the IdP's approval of sub, and the callback on finish (the
// IdP sends the browser to whichever process the proxy picks), carrying
// the state cookie the login set. It returns the session cookie.
func login(t *testing.T, idp *oidctest.IdP, start, finish, sub string) *http.Cookie {
	t.Helper()
	l := get(t, "http://"+start+"/api/auth/login?return_to=/chat", nil)
	if l.StatusCode != http.StatusFound || !strings.HasPrefix(l.Header.Get("Location"), idp.URL()) {
		t.Fatalf("login = %d to %q", l.StatusCode, l.Header.Get("Location"))
	}
	back, err := url.Parse(idp.Approve(l.Header.Get("Location"), sub))
	if err != nil {
		t.Fatal(err)
	}
	return finishLogin(t, "http://"+finish+back.RequestURI(), l.Cookies(), "https://app.example/chat")
}

func finishLogin(t *testing.T, callback string, cookies []*http.Cookie, target string) *http.Cookie {
	t.Helper()
	cb := get(t, callback, cookies)
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != target {
		t.Fatalf("callback = %d to %q, want 302 to %q", cb.StatusCode, cb.Header.Get("Location"), target)
	}
	for _, c := range cb.Cookies() {
		if c.Name == "mochy_session" && c.MaxAge > 0 && c.HttpOnly && c.SameSite == http.SameSiteStrictMode {
			return c
		}
	}
	t.Fatal("missing HttpOnly, Strict session cookie")
	return nil
}

// signedIn is a client of addr carrying sub's session token as a bearer,
// as a non-browser client does.
func signedIn(t *testing.T, idp *oidctest.IdP, addr, sub string) *client {
	t.Helper()
	return newClient(t, addr, login(t, idp, addr, addr, sub).Value)
}

// browser sends c's requests with the session cookie instead of a bearer,
// and the given request headers.
func browser(c *client, session *http.Cookie, h map[string]string) func(method, path string) (int, []byte) {
	return func(method, path string) (int, []byte) {
		c.t.Helper()
		req := c.request(method, path, nil)
		req.Header.Del("Authorization")
		req.AddCookie(session)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			c.t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
}

// TestOIDCAdminCannotReadAnotherOwner: o1 is an admin (admin_subs) and o2
// is not. o1 reading o2's run, history, execution, stream and usage gets
// 404, as for something that does not exist, on the native routes and the old
// frontend's; o1 cannot stop o2's run, which ends as o2 sent it. Being
// admin opens the site usage summary, where o2's usage shows, and o2 is
// refused it.
func TestOIDCAdminCannotReadAnotherOwner(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t, time.Now)
	_, addr := startOIDCServer(t, "server", sqliteEngine.dsn(t), idp, "o1-sub")
	o1 := signedIn(t, idp, addr, "o1-sub")
	o2 := signedIn(t, idp, addr, "o2-sub")

	gate := fakeoai.NewGate()
	up := fakeoai.New(t, fakeoai.Reply{Content: []string{"mine"}, Hold: gate, HoldBefore: 0,
		Usage: &fakeoai.Usage{PromptTokens: 3, CompletionTokens: 1, TotalTokens: 4}})
	start := time.Now().UTC().Add(-time.Minute)
	msg := message(o2.configure(up), "hi")
	var a admission
	o2.call(http.MethodPost, "/api/trees", msg, http.StatusAccepted, &a)
	reached(t, gate)

	foreign := []struct{ method, path string }{
		{http.MethodGet, "/api/runs/" + a.Run},
		{http.MethodGet, "/api/branches/" + a.Branch + "/history"},
		{http.MethodGet, "/api/executions/" + a.Exec},
		{http.MethodGet, "/api/branches/" + a.Branch + "/events?run=" + a.Run},
		{http.MethodGet, "/api/usage/runs/" + a.Run},
		{http.MethodGet, "/api/usage/trees/" + a.Tree},
		{http.MethodGet, "/api/branches/" + a.Branch + "/events"},
		{http.MethodPost, "/api/executions/" + a.Exec + "/cancel"},
		{http.MethodPost, "/api/branches/" + a.Branch + "/cancel"},
	}
	for _, f := range foreign {
		if code, body := o1.do(f.method, f.path, nil); code != http.StatusNotFound {
			t.Errorf("admin o1 %s %s = %d %s; want 404", f.method, f.path, code, body)
		}
	}
	// A foreign branch's messages endpoint returns 403, and a stop by admit
	// key looks only among the caller's own keys, so o2's key stops nothing
	// of o2's.
	if code, body := o1.do(http.MethodGet, "/api/branches/"+a.Branch+"/messages", nil); code != http.StatusForbidden {
		t.Errorf("admin o1 reading o2's branch messages = %d %s; want 403", code, body)
	}
	if code, body := o1.do(http.MethodPost, "/api/runs/stop", map[string]any{"key": msg["key"].(string)}); code != http.StatusNoContent {
		t.Errorf("admin o1 stopping o2's run by key = %d %s; want 204 (scoped to o1 only)", code, body)
	}
	gate.Release()
	if end := o2.follow(a, "").toEnd(t); end[len(end)-1].Type != "RUN_FINISHED" || text(end) != "mine" {
		t.Fatalf("o2's run after o1's stops: %s %q; want it to finish as sent", end[len(end)-1].Raw, text(end))
	}
	o2.waitUsage(a.Tree, start, 1)
	for _, f := range foreign[:7] {
		if code, body := o1.do(f.method, f.path, nil); code != http.StatusNotFound {
			t.Errorf("admin o1 %s %s after the run = %d %s; want 404", f.method, f.path, code, body)
		}
	}
	if code, _ := o2.do(http.MethodGet, "/api/usage/runs/"+a.Run, nil); code != http.StatusOK {
		t.Fatalf("o2 reading its own run usage = %d; want 200", code)
	}

	hour := time.Now().UTC().Truncate(time.Hour)
	site := "/api/usage/site?" + url.Values{"from": {hour.Add(-time.Hour).Format(time.RFC3339)},
		"to": {hour.Add(time.Hour).Format(time.RFC3339)}}.Encode()
	var rows struct {
		Rows []struct {
			Owner string `json:"owner"`
		} `json:"rows"`
	}
	o1.call(http.MethodGet, site, nil, http.StatusOK, &rows)
	if len(rows.Rows) != 1 {
		t.Fatalf("site summary rows %+v; want o2's", rows.Rows)
	}
	var cells []struct {
		UserID string `json:"user_id"`
		Calls  int64  `json:"calls"`
	}
	o1.call(http.MethodGet, "/api/admin/usage/summary", nil, http.StatusOK, &cells)
	if len(cells) != 1 || cells[0].UserID != "o2-sub" || cells[0].Calls != 1 {
		t.Fatalf("admin usage summary %+v; want o2-sub's one call", cells)
	}
	for _, path := range []string{site, "/api/admin/usage/summary"} {
		if code, _ := o2.do(http.MethodGet, path, nil); code != http.StatusForbidden {
			t.Errorf("non-admin o2 %s = %d; want 403", path, code)
		}
	}
}

// TestOIDCLoginRoundTrip: the old frontend's login against the real
// binary. /api/auth/login redirects to the IdP and sets the state cookie;
// a callback without it is refused; with it the callback sets the one
// session cookie (HttpOnly, Strict) and deletes the old server's token
// cookies. /api/auth/userinfo answers the user (sub, the name and email
// userinfo gave at login, is_admin) on a same-origin request and is 401
// without the session, cross-site, or with an ID token of the IdP. The
// picture the IdP published is the avatar; an upload replaces it. Logout
// ends the session.
func TestOIDCLoginRoundTrip(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t, time.Now)
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRidp")
	idp.SetAvatar("u-admin", png)
	idp.SetUser("u-admin", oidctest.User{Name: "Ann", Email: "ann@example.com", Picture: idp.AvatarURL("u-admin")})
	_, addr := startOIDCServer(t, "server", sqliteEngine.dsn(t), idp, "u-admin")
	base := "http://" + addr

	l := get(t, base+"/api/auth/login?return_to=/chat", nil)
	back, _ := url.Parse(idp.Approve(l.Header.Get("Location"), "u-admin"))
	if r := get(t, base+back.Path+"?"+back.RawQuery, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback without the login's state cookie = %d; want 400", r.StatusCode)
	}
	cb := get(t, base+back.Path+"?"+back.RawQuery, l.Cookies())
	var session *http.Cookie
	deleted := map[string]bool{}
	for _, c := range cb.Cookies() {
		if c.Name == "mochy_session" {
			session = c
		} else if c.MaxAge < 0 {
			deleted[c.Name] = true
		}
	}
	if cb.StatusCode != http.StatusFound || session == nil || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode ||
		session.Path != "/" || !deleted["id_token"] || !deleted["access_token"] || !deleted["refresh_token"] {
		t.Fatalf("callback with the state cookie = %d, cookies %v; want the session cookie and the old ones deleted",
			cb.StatusCode, cb.Cookies())
	}
	if r := get(t, base+back.Path+"?"+back.RawQuery, l.Cookies()); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("the state used again = %d; want 400 (a state is taken once)", r.StatusCode)
	}

	c := newClient(t, addr, "")
	same := browser(c, session, nil)
	code, body := same(http.MethodGet, "/api/auth/userinfo")
	var info struct {
		Sub, Name, Email string
		IsAdmin          bool `json:"is_admin"`
	}
	if err := json.Unmarshal(body, &info); err != nil || code != http.StatusOK {
		t.Fatalf("userinfo with the session cookie = %d %s", code, body)
	}
	if info.Sub != "u-admin" || info.Name != "Ann" || info.Email != "ann@example.com" || !info.IsAdmin {
		t.Fatalf("userinfo = %+v", info)
	}
	if code, _ := browser(c, session, map[string]string{"Origin": "https://app.example", "Sec-Fetch-Site": "same-origin"})(
		http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK {
		t.Fatalf("userinfo from the frontend's origin = %d; want 200", code)
	}
	if code, _ := browser(c, session, map[string]string{"Origin": "https://evil.example"})(http.MethodGet, "/api/auth/userinfo"); code != http.StatusUnauthorized {
		t.Fatalf("userinfo from another origin = %d; want 401", code)
	}
	if code, _ := newClient(t, addr, idp.IDToken("u-admin")).do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusUnauthorized {
		t.Fatalf("userinfo with the IdP's ID token = %d; want 401", code)
	}
	if code, _ := newClient(t, addr, session.Value).do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusOK {
		t.Fatalf("userinfo with the session token as a bearer = %d; want 200", code)
	}

	if code, got := same(http.MethodGet, "/api/user/u-admin/avatar"); code != http.StatusOK || string(got) != string(png) {
		t.Fatalf("avatar after the first login = %d %q; want the IdP's picture", code, got)
	}
	newer := []byte("GIF89a-mine")
	uploadAvatar(t, c, session, newer)
	if code, got := same(http.MethodGet, "/api/user/u-admin/avatar"); code != http.StatusOK || string(got) != string(newer) {
		t.Fatalf("avatar after the upload = %d %q", code, got)
	}
	if code, body := same(http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK ||
		!strings.Contains(string(body), `"name":"Ann"`) || !strings.Contains(string(body), `"email":"ann@example.com"`) {
		t.Fatalf("userinfo after the upload = %d %s", code, body)
	}
	idp.SetUser("u-admin", oidctest.User{Name: "Renamed at the IdP", Email: "ann@example.com", Picture: idp.AvatarURL("u-admin")})
	again := login(t, idp, addr, addr, "u-admin")
	if code, body := browser(c, again, nil)(http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK ||
		!strings.Contains(string(body), `"name":"Ann"`) || !strings.Contains(string(body), `"email":"ann@example.com"`) {
		t.Fatalf("a later login changed the deployment's profile: %d %s", code, body)
	}
	if code, got := same(http.MethodGet, "/api/user/u-admin/avatar"); string(got) != string(newer) {
		t.Fatalf("a later login replaced the uploaded avatar: %d %q", code, got)
	}

	// The user removes the uploaded avatar; the profile it belongs to is
	// unchanged, before and after.
	if code, _ := browser(c, again, nil)(http.MethodDelete, "/api/user/avatar"); code != http.StatusOK {
		t.Fatalf("avatar delete = %d", code)
	}
	if code, _ := same(http.MethodGet, "/api/user/u-admin/avatar"); code != http.StatusNotFound {
		t.Fatalf("avatar after the delete = %d; want 404", code)
	}
	if code, body := browser(c, again, nil)(http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK ||
		!strings.Contains(string(body), `"name":"Ann"`) || !strings.Contains(string(body), `"email":"ann@example.com"`) {
		t.Fatalf("userinfo after the avatar delete = %d %s", code, body)
	}

	if code, _ := same(http.MethodPost, "/api/auth/logout"); code != http.StatusOK {
		t.Fatalf("logout = %d", code)
	}
	if code, _ := same(http.MethodGet, "/api/auth/userinfo"); code != http.StatusUnauthorized {
		t.Fatalf("userinfo after logout = %d; want 401", code)
	}
	if code, _ := browser(c, again, nil)(http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK {
		t.Fatalf("the other tab's session after this one logged out = %d; want 200", code)
	}
}

// uploadAvatar posts data as the old frontend's multipart avatar upload.
func uploadAvatar(t *testing.T, c *client, session *http.Cookie, data []byte) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile("file", "a.gif")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPost, c.base+"/api/user/avatar", &b)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(session)
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("avatar upload = %d", resp.StatusCode)
	}
}

// A restart preserves both an existing session and a login in progress.
// Each must resolve to the same profile, history, files and paired computer.
func TestOIDCLoginAcrossRestart(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t, time.Now)
	idp.SetUser("member", oidctest.User{Name: "Original", Email: "same@example.org"})
	dsn, dir := sqliteEngine.dsn(t), t.TempDir()
	conf := filepath.Join(dir, "config.yaml")
	body := "server:\n  base_url: https://app.example\nmachines:\n  enabled: true\nauth:\n  enabled: true\n  provider: " + idp.URL() +
		"\n  client_id: " + oidctest.ClientID + "\n  frontend_url: https://app.example\n  admin_subs: [admin]\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	before := startServer(t, "before", dsn, state, "-conf", conf)
	member := signedIn(t, idp, before.addr(), "member")
	up := fakeoai.New(t, fakeoai.Reply{Content: []string{"preserved"}})
	adm := member.newTree(member.configure(up), "hello")
	member.follow(adm, "").requireSuccess(t)
	file := upload(t, member, "sample.txt", "fixture")
	device := pairComputer(t, &proc{client: member}).id

	const target = "https://app.example/chat/settings/devices#login-1234"
	start := get(t, before.base+"/api/auth/login?return_to="+url.QueryEscape(target), nil)
	loc := start.Header.Get("Location")
	if start.StatusCode != http.StatusFound || !strings.HasPrefix(loc, idp.URL()+"/") || strings.Contains(loc, "login-1234") {
		t.Fatal("expected a direct redirect without the device link fragment")
	}
	back, err := url.Parse(idp.Approve(loc, "member"))
	if err != nil || back.Scheme != "https" || back.Host != "app.example" || back.Path != "/api/auth/callback" {
		t.Fatal("wrong callback")
	}
	before.terminate()

	after := startServer(t, "after", dsn, state, "-conf", conf)
	fresh := finishLogin(t, after.base+back.RequestURI(), start.Cookies(), target)
	for _, token := range []string{member.token, fresh.Value} {
		c := newClient(t, after.addr(), token)
		var info struct {
			Sub, Name string
			Admin     bool `json:"is_admin"`
		}
		c.call(http.MethodGet, "/api/auth/userinfo", nil, http.StatusOK, &info)
		if info.Sub != "member" || info.Name != "Original" || info.Admin {
			t.Fatalf("wrong member profile after restart: %+v", info)
		}
		history := c.history(adm.Branch)
		if len(history) == 0 || history[len(history)-1].text() != "preserved" {
			t.Fatal("history missing")
		}
		var listed struct {
			Machines []struct{ ID string } `json:"machines"`
		}
		c.call(http.MethodGet, "/api/machines", nil, http.StatusOK, &listed)
		if len(listed.Machines) != 1 || listed.Machines[0].ID != device {
			t.Fatal("paired device changed")
		}
		checkFixtureDownload(t, c, file, "fixture")
	}

	idp.SetUser("admin", oidctest.User{Email: "same@example.org"})
	admin := signedIn(t, idp, after.addr(), "admin")
	var info struct {
		Sub   string
		Admin bool `json:"is_admin"`
	}
	admin.call(http.MethodGet, "/api/auth/userinfo", nil, http.StatusOK, &info)
	if info.Sub != "admin" || !info.Admin {
		t.Fatalf("wrong admin profile after restart: %+v", info)
	}
	if code, _ := admin.do(http.MethodGet, "/api/branches/"+adm.Branch+"/history", nil); code != http.StatusNotFound {
		t.Fatalf("foreign history = %d", code)
	}
}

func checkFixtureDownload(t *testing.T, c *client, key, want string) {
	t.Helper()
	var signed struct{ URL string }
	c.call(http.MethodGet, "/api/files/download-url?s3_key="+url.QueryEscape(key), nil, http.StatusOK, &signed)
	if !strings.HasPrefix(signed.URL, "/api/blob/") {
		t.Fatal("expected a local signed blob path")
	}
	resp, err := noRedirect.Get(c.base + signed.URL)
	if err != nil {
		t.Fatal("signed GET failed")
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(got) != want {
		t.Fatal("fixture bytes changed")
	}
}

// TestOIDCSessionAcrossInstances: two processes on one database. A login
// started on A finishes on B; the session works on both, a browser
// follows a run's stream on A with only its cookie (no ticket), and the
// same-origin rule holds for the stream. Logout on B ends that stream on
// A and refuses the session on both; an operator deleting a session row
// refuses the next request too.
func TestOIDCSessionAcrossInstances(t *testing.T) {
	t.Parallel()
	dsn := pgEngine.dsn(t)
	idp := oidctest.New(t, time.Now)
	_, addrA := startOIDCServer(t, "A", dsn, idp, "")
	_, addrB := startOIDCServer(t, "B", dsn, idp, "")
	session := login(t, idp, addrA, addrB, "u1")
	a, b := newClient(t, addrA, session.Value), newClient(t, addrB, session.Value)
	for _, c := range []*client{a, b} {
		if code, _ := c.do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusOK {
			t.Fatalf("session on %s = %d", c.base, code)
		}
	}

	gate := fakeoai.NewGate()
	up := fakeoai.New(t, fakeoai.Reply{Content: []string{"held"}, Hold: gate, HoldBefore: 0})
	var adm admission
	a.call(http.MethodPost, "/api/trees", message(a.configure(up), "hi"), http.StatusAccepted, &adm)
	reached(t, gate)
	cookieOnly := newClient(t, addrA, "")
	streamReq := func(h map[string]string) *http.Request {
		req := cookieOnly.request(http.MethodGet, "/api/branches/"+adm.Branch+"/events?run="+adm.Run, nil)
		req.Header.Del("Authorization")
		req.AddCookie(session)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		return req
	}
	resp, err := noRedirect.Do(streamReq(map[string]string{"Origin": "https://evil.example"}))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cross-site stream with the cookie = %d; want 401", resp.StatusCode)
	}
	resp, err = (&http.Client{}).Do(streamReq(map[string]string{"Origin": "https://app.example"}))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin stream with the cookie = %v %v", resp, err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	if code, _ := b.do(http.MethodPost, "/api/auth/logout", nil); code != http.StatusOK {
		t.Fatalf("logout on B = %d", code)
	}
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the stream on A outlived the logout on B")
	}
	gate.Release()
	for _, c := range []*client{a, b} {
		if code, _ := c.do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusUnauthorized {
			t.Fatalf("session on %s after logout = %d; want 401", c.base, code)
		}
	}

	other := login(t, idp, addrB, addrB, "u2")
	if code, _ := newClient(t, addrA, other.Value).do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusOK {
		t.Fatalf("u2 before the row is deleted = %d", code)
	}
	deleteIdentitySession(t, dsn, "u2")
	if code, _ := newClient(t, addrA, other.Value).do(http.MethodGet, "/api/auth/userinfo", nil); code != http.StatusUnauthorized {
		t.Fatalf("u2 after an operator deleted its session row = %d; want 401", code)
	}
}
