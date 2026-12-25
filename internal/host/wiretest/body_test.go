package wiretest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func TestChatBodyBoundariesThroughHost(t *testing.T) {
	t.Parallel()
	up := fakeoai.New(t, fakeoai.Text("accepted"))
	c := newClient(t, sqliteDB(t), up)
	body := c.chat("body-limit", "hello")
	const cap = 20 << 20
	// run/httpapi reads with io.LimitReader(r.Body, maxBody+1), so a body of
	// exactly cap bytes is accepted while cap+2 truncates the closing brace.
	for _, tc := range []struct {
		n    int
		want int
	}{
		{cap, http.StatusAccepted},
		{cap + 2, http.StatusBadRequest},
	} {
		rec := c.request(http.MethodPost, "/api/trees", strings.Repeat(" ", tc.n-len(body))+body, token)
		if rec.Code != tc.want {
			t.Fatalf("%d bytes: %d %.200s, want %d", tc.n, rec.Code, rec.Body, tc.want)
		}
		if tc.want == http.StatusAccepted {
			var adm nativeAdmission
			if err := json.Unmarshal(rec.Body.Bytes(), &adm); err != nil {
				t.Fatalf("decode admission: %v", err)
			}
			ev := c.request(http.MethodGet, "/api/branches/"+adm.Branch+"/events?run="+adm.Run, "", token)
			fs := frames(t, ev.Body.String())
			if ev.Code != http.StatusOK || len(fs) < 2 || fs[0]["type"] != "RUN_STARTED" || fs[len(fs)-1]["type"] != "RUN_FINISHED" {
				t.Fatalf("accepted run stream = %d %s", ev.Code, ev.Body.String())
			}
		}
	}
	for name, raw := range map[string]string{"truncated": body[:len(body)-1], "trailing": body + "garbage"} {
		rec := c.request(http.MethodPost, "/api/trees", raw, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	srv := httptest.NewServer(c.h)
	defer srv.Close()
	// A raw connection exercises net/http's declared-length reader, which a
	// direct handler call and httptest.NewRequest do not provide.
	for _, length := range []int{len(body) - 1, len(body) + 1} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			status, raw := rawExchange(t, srv.URL, http.MethodPost, "/api/trees", length, body,
				"Authorization: Bearer "+token, "Content-Type: application/json")
			if status != http.StatusBadRequest {
				t.Fatalf("length %d: %d %s", length, status, raw)
			}
		})
	}
	if len(up.Requests()) != 1 {
		t.Fatalf("model calls %d, want only the accepted body", len(up.Requests()))
	}
}

// rawExchange sends one request whose Content-Length says length, whatever
// body really holds, and returns the status and body of the answer. A body
// shorter than declared is followed by a half-close, which is how the
// server learns that no more bytes are coming; a complete one is not,
// because net/http takes a closed read side for a caller that went away
// and cancels the request.
func rawExchange(t *testing.T, serverURL, method, path string, length int, body string, headers ...string) (int, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(serverURL, "http://"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\nConnection: close\r\n", method, path, length)
	for _, h := range headers {
		head += h + "\r\n"
	}
	if _, err := io.WriteString(conn, head+"\r\n"+body); err != nil {
		t.Fatal(err)
	}
	if len(body) < length {
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}
