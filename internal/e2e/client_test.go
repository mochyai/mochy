//go:build e2e

package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// client calls one process with its launch token.
type client struct {
	t      *testing.T
	base   string
	token  string
	http   *http.Client
	preAPI bool
}

func newClient(t *testing.T, addr, token string) *client {
	return &client{t: t, base: "http://" + addr, token: token, http: &http.Client{Timeout: time.Minute}}
}

// translatePath rewrites native /api/... paths to the pre-cutover root paths
// when driving an older server binary in rollback compatibility checks.
func (c *client) translatePath(path string) string {
	if !c.preAPI {
		return path
	}
	if rest, ok := strings.CutPrefix(path, "/api/executions/"); ok {
		return "/v1/executions/" + rest
	}
	if path == "/api/runs/stop" {
		return "/v1/runs/stop"
	}
	for _, keep := range []string{"/api/machine/", "/api/auth/", "/api/usage/", "/api/blob/", "/api/signed/"} {
		if strings.HasPrefix(path, keep) {
			return path
		}
	}
	if path == "/api/health" {
		return path
	}
	if rest, ok := strings.CutPrefix(path, "/api/"); ok {
		return "/" + rest
	}
	return path
}

func (c *client) request(method, path string, body any) *http.Request {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+c.translatePath(path), r)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// do sends a request and returns the status and body.
func (c *client) do(method, path string, body any) (int, []byte) {
	c.t.Helper()
	resp, err := c.http.Do(c.request(method, path, body))
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("%s %s: body: %v", method, path, err)
	}
	return resp.StatusCode, b
}

// call expects want and decodes the body into out when out is non-nil.
func (c *client) call(method, path string, body any, want int, out any) {
	c.t.Helper()
	code, b := c.do(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s = %d, want %d: %s", method, path, code, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("%s %s: decode %s: %v", method, path, b, err)
		}
	}
}

// key is a fresh admit key; admit keys have the syntax of an ID.
func key() string { return rand.Text() }
