//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func TestPairedPortPreview(t *testing.T) {
	t.Parallel()
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"), append([]string{"--sandbox=none"}, machinesConfig(t, 120)...)...)
	pc := pairComputer(t, s)
	pc.start()
	eventually(t, "computer online", func() bool { return s.online(pc.id) })
	root := "/api/environments/" + pc.id
	var detail struct {
		Preview bool `json:"machine_preview"`
	}
	s.call(http.MethodGet, root, nil, http.StatusOK, &detail)
	if !detail.Preview {
		t.Fatal("paired client did not negotiate preview support")
	}
	content := bytes.Repeat([]byte("paired loopback\n"), 5200)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			serveEchoWS(w, r)
			return
		}
		if r.URL.Path != "/demo" {
			http.NotFound(w, r)
			return
		}
		if _, err := w.Write(content); err != nil {
			t.Errorf("response: %v", err)
		}
	}))
	defer upstream.Close()
	var grant struct {
		ID      string
		Machine string `json:"machine_id"`
	}
	s.call(http.MethodPost, root+"/previews", map[string]any{"port": upstream.Listener.Addr().(*net.TCPAddr).Port, "target_kind": "local_host", "initial_path": "/demo"}, http.StatusCreated, &grant)
	if grant.Machine != pc.id {
		t.Fatal("preview bound to wrong device")
	}
	var list []struct{ ID string }
	s.call(http.MethodGet, root+"/previews?target_kind=local_host", nil, http.StatusOK, &list)
	if len(list) != 1 || list[0].ID != grant.ID {
		t.Fatalf("preview list: %+v", list)
	}
	var ticket struct {
		URL string `json:"url"`
	}
	endpoint := "/api/environments/previews/" + grant.ID
	s.call(http.MethodPost, endpoint+"/open-ticket", nil, http.StatusOK, &ticket)
	u, err := url.Parse(ticket.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", s.addr())
	}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	auth, err := client.Get(ticket.URL)
	if err != nil {
		t.Fatal(err)
	}
	auth.Body.Close()
	if len(auth.Cookies()) == 0 {
		t.Fatalf("ticket exchange: %d", auth.StatusCode)
	}
	cookie := auth.Cookies()[0]
	origin := u.Scheme + "://" + u.Host
	get := func(want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin+"/demo", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if want == http.StatusOK && (res.StatusCode != want || !bytes.Equal(body, content)) {
			t.Fatalf("preview status %d, %d bytes", res.StatusCode, len(body))
		}
		if want != http.StatusOK && res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusNotFound && res.StatusCode != http.StatusGone && res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("revoked status %d", res.StatusCode)
		}
	}
	get(http.StatusOK)
	payload := []byte("paired preview")
	code, out, err := dialRawWS(s.addr(), u.Host, "/ws", origin, cookie.Name+"="+cookie.Value, "binary", payload)
	if err != nil || code != 101 || !bytes.Equal(out, append([]byte("echo:"), payload...)) {
		t.Fatalf("preview websocket: %v, %d, %q", err, code, out)
	}
	s.call(http.MethodDelete, endpoint, nil, http.StatusNoContent, nil)
	get(http.StatusForbidden)
}
