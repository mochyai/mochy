// Package wsclient implements the outbound machine pairing and WebSocket
// session transport shared by the CLI client and desktop application.
package wsclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net/url"
	"strings"
)

// NormalizeServer validates and canonicalizes a server origin. Plain http is
// only allowed for loopback hosts so key exchange never runs in clear text
// over a network.
func NormalizeServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("invalid server URL %q", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("invalid server URL %q", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("server %q must use https", raw)
		}
	default:
		return "", fmt.Errorf("server URL must start with https://")
	}
	path := strings.TrimRight(strings.TrimSuffix(u.Path, "/api"), "/")
	return u.Scheme + "://" + u.Host + path, nil
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// APIURL maps the web origin to the backend API, which is mounted at /api.
func APIURL(server, path string) string {
	return server + "/api" + path
}

// WSURL maps the web origin and API path to the corresponding WebSocket URL.
func WSURL(server, path string) string {
	u := APIURL(server, path)
	if strings.HasPrefix(u, "https://") {
		return "wss://" + strings.TrimPrefix(u, "https://")
	}
	return "ws://" + strings.TrimPrefix(u, "http://")
}

// NewKey creates a fresh key for a new pairing. Re-pairing always rotates the
// key, so a leaked old key is useless once the old machine is revoked.
func NewKey() (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	return priv, err
}
