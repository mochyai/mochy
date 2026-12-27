package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mochyai/mochy/internal/host/domain"
)

func testP256PEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestPushConfigResolution(t *testing.T) {
	// Default: unset -> nil config (disabled).
	cfg, err := pushConfig(func(string) string { return "" })
	if err != nil || cfg != nil {
		t.Fatalf("unset pushConfig = %+v, %v; want nil, nil", cfg, err)
	}

	// Partial APNs env fails with ErrInvalidConfig.
	if _, err := pushConfig(envMap(map[string]string{
		"MOCHY_APNS_KEY_ID": "KEY123",
	})); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("partial pushConfig err = %v, want ErrInvalidConfig", err)
	}

	// Inline private key succeeds (ServeRelay remains nil).
	pemStr := testP256PEM(t)
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_APNS_KEY_ID":      "KEY123",
		"MOCHY_APNS_TEAM_ID":     "TEAM123",
		"MOCHY_APNS_BUNDLE_ID":   "ai.mochy.ios",
		"MOCHY_APNS_PRIVATE_KEY": pemStr,
	}))
	if err != nil || cfg == nil || cfg.APNs == nil || cfg.APNs.BundleID != "ai.mochy.ios" || cfg.ServeRelay != nil || cfg.Relay != nil {
		t.Fatalf("inline pushConfig = %+v, %v", cfg, err)
	}

	// Key file path + ServeRelay=true + bearer token succeeds.
	p8 := filepath.Join(t.TempDir(), "apns.p8")
	if err := os.WriteFile(p8, []byte(pemStr), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_APNS_KEY_ID":             "KEY123",
		"MOCHY_APNS_TEAM_ID":            "TEAM123",
		"MOCHY_APNS_BUNDLE_ID":          "ai.mochy.ios",
		"MOCHY_APNS_KEY_FILE":           p8,
		"MOCHY_PUSH_RELAY_SERVE":        "true",
		"MOCHY_PUSH_RELAY_BEARER_TOKEN": "shared-secret",
	}))
	if err != nil || cfg == nil || cfg.APNs == nil || cfg.APNs.KeyID != "KEY123" || cfg.ServeRelay == nil || cfg.ServeRelay.BearerToken.Reveal() != "shared-secret" {
		t.Fatalf("keyfile+serve pushConfig = %+v, %v", cfg, err)
	}

	// ServeRelay=1 without bearer token succeeds with empty bearer.
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_APNS_KEY_ID":      "KEY123",
		"MOCHY_APNS_TEAM_ID":     "TEAM123",
		"MOCHY_APNS_BUNDLE_ID":   "ai.mochy.ios",
		"MOCHY_APNS_PRIVATE_KEY": pemStr,
		"MOCHY_PUSH_RELAY_SERVE": "1",
	}))
	if err != nil || cfg == nil || cfg.ServeRelay == nil || cfg.ServeRelay.BearerToken.Reveal() != "" {
		t.Fatalf("serve=1 pushConfig = %+v, %v", cfg, err)
	}

	// ServeRelay=false leaves ServeRelay nil.
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_APNS_KEY_ID":      "KEY123",
		"MOCHY_APNS_TEAM_ID":     "TEAM123",
		"MOCHY_APNS_BUNDLE_ID":   "ai.mochy.ios",
		"MOCHY_APNS_PRIVATE_KEY": pemStr,
		"MOCHY_PUSH_RELAY_SERVE": "false",
	}))
	if err != nil || cfg == nil || cfg.APNs == nil || cfg.ServeRelay != nil {
		t.Fatalf("serve=false pushConfig = %+v, %v", cfg, err)
	}

	// Relay client mode (HTTPS URL + optional token).
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_PUSH_RELAY_URL":   "https://relay.example.com",
		"MOCHY_PUSH_RELAY_TOKEN": "client-tok",
	}))
	if err != nil || cfg == nil || cfg.APNs != nil || cfg.ServeRelay != nil || cfg.Relay == nil ||
		cfg.Relay.EndpointURL != "https://relay.example.com" || cfg.Relay.BearerToken.Reveal() != "client-tok" {
		t.Fatalf("relay client pushConfig = %+v, %v", cfg, err)
	}

	// Relay client mode without token and loopback HTTP.
	cfg, err = pushConfig(envMap(map[string]string{
		"MOCHY_PUSH_RELAY_URL": "http://127.0.0.1:52538",
	}))
	if err != nil || cfg == nil || cfg.Relay == nil || cfg.Relay.BearerToken.Reveal() != "" {
		t.Fatalf("loopback relay pushConfig = %+v, %v", cfg, err)
	}

	// Error cases: mutual exclusion, serve without APNs, invalid bool, non-HTTPS non-loopback URL.
	for name, env := range map[string]map[string]string{
		"both apns and relay": {
			"MOCHY_APNS_KEY_ID":      "KEY123",
			"MOCHY_APNS_TEAM_ID":     "TEAM123",
			"MOCHY_APNS_BUNDLE_ID":   "ai.mochy.ios",
			"MOCHY_APNS_PRIVATE_KEY": pemStr,
			"MOCHY_PUSH_RELAY_URL":   "https://relay.example.com",
		},
		"serve without apns": {
			"MOCHY_PUSH_RELAY_SERVE": "true",
		},
		"serve with relay client only": {
			"MOCHY_PUSH_RELAY_URL":   "https://relay.example.com",
			"MOCHY_PUSH_RELAY_SERVE": "1",
		},
		"invalid serve bool": {
			"MOCHY_PUSH_RELAY_SERVE": "maybe",
		},
		"non-https non-loopback relay url": {
			"MOCHY_PUSH_RELAY_URL": "http://relay.example.com",
		},
	} {
		if _, err := pushConfig(envMap(env)); !errors.Is(err, domain.ErrInvalidConfig) {
			t.Errorf("%s: err = %v, want ErrInvalidConfig", name, err)
		}
	}
}
