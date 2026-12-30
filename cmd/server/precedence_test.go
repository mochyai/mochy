package main

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSettingsPrecedence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.yaml")
	content := `server:
  base_url: https://file.example.com
  preview_domain: preview-file.example.net
  preview_listen: 127.0.0.1:52549
  shutdown_budget: 27s
  log_level: warn
  log_format: json
  log:
    file: /file.log
    max_size: 17
    max_backups: 18
    max_age: 19
runner:
  idle_sleep_after: 33m
  isolated_idle_sleep_after: 12m
  isolated_reclaim_after: 96h
database:
  dsn: sqlite:/file
storage:
  blob_url: s3://file-bucket
  presign_endpoint: https://file.example.com
  presign_public_origin: https://files.example.com
  max_file_size: 300
  presign_expiry: 30
  model_edge_mode: hmac
  model_edge_origin: https://edge-file.example.com
  model_edge_key_id: k-file
  model_edge_time_bucket: 86400
ask_user:
  timeout_seconds: 31
  engaged_timeout_seconds: 32
auth:
  frontend_url: https://file.example.com
web:
  provider: firecrawl
  base_url: https://file.example.com
  fetch_provider: tavily
  fetch_base_url: https://file.example.com
eino:
  model_catalog_url: https://file.example.com/models.json
`
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var deploy deployFile
	if err := readDeploy(file, &deploy); err != nil {
		t.Fatal(err)
	}
	values := map[string][2]string{
		"form": {"single", "cloud"}, "sandbox": {"none", "docker"}, "dsn": {"sqlite:/env-a", "sqlite:/env-b"},
		"state-dir": {"/state-a", "/state-b"}, "blob-dir": {"/blob-a", "/blob-b"}, "blob-url": {"s3://a", "s3://b"},
		"hint-bus-url": {"redis://a:6379", "redis://b:6379"}, "presign-endpoint": {"https://a.example.com", "https://b.example.com"},
		"presign-public-origin": {"https://files-a.example.com", "https://files-b.example.com"},
		"max-file-size":         {"100", "200"}, "presign-expiry": {"10s", "20s"},
		"model-edge-mode":        {"hmac", "cloudfront_rsa"},
		"model-edge-origin":      {"https://edge-a.example.com", "https://edge-b.example.com"},
		"model-edge-key-id":      {"k-a", "k-b"},
		"model-edge-time-bucket": {"2h", "4h"},
		"listen":                 {"127.0.0.1:1234", "127.0.0.1:1235"},
		"frontend-dir":           {"/front-a", "/front-b"}, "skills-dirs": {"/skills-a", "/skills-b"},
		"pprof-addr": {"127.0.0.1:3333", "127.0.0.1:3334"}, "metrics-addr": {"127.0.0.1:9090", "127.0.0.1:9091"},
		"site-url":           {"https://a.example.com", "https://b.example.com"},
		"base-url":           {"https://a.example.com", "https://b.example.com"},
		"model-catalog-url":  {"https://a.example.com/models.json", "https://b.example.com/models.json"},
		"title-summary":      {"off", "on"},
		"preview-domain":     {"preview-a.example.net", "preview-b.example.net"},
		"preview-listen":     {"127.0.0.1:2234", "127.0.0.1:2235"},
		"sandbox-idle-sleep": {"25m", "35m"}, "sandbox-isolated-sleep": {"10m", "20m"},
		"sandbox-reclaim-after": {"48h", "72h"}, "search-backend": {"brave", "firecrawl"},
		"search-base-url": {"https://a.example.com", "https://b.example.com"}, "webfetch-allow-private": {"true", "false"},
		"fetch-backend": {"jina", "exa"}, "fetch-base-url": {"https://a.example.com", "https://b.example.com"},
		"lease-ttl": {"35s", "40s"}, "drain-grace": {"31s", "32s"}, "drain-probe-delay": {"2s", "3s"},
		"ask-away-timeout": {"4s", "5s"}, "ask-engaged-timeout": {"6s", "7s"}, "log-level": {"debug", "error"},
		"log-format": {"text", "json"}, "log-file": {"/a.log", "/b.log"}, "log-max-size": {"8", "9"},
		"log-max-backups": {"6", "7"}, "log-max-age": {"4", "5"},
	}
	parse := func(t *testing.T, args []string, env map[string]string) config {
		t.Helper()
		args = append([]string{"--deploy-config", file}, args...)
		get := func(k string) string {
			if v, ok := env[k]; ok {
				return v
			}
			if k == "MOCHY_STATE_DIR" {
				return "/state"
			}
			return ""
		}
		c, err := parseConfig(args, get, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	equal := func(t *testing.T, got, want config) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("config = %+v\nwant %+v", got, want)
		}
	}
	// The old server's variable names are a contract the table above cannot
	// check, since it reads its names from the table: a name dropped from the
	// table would leave every row green.
	t.Run("old names", func(t *testing.T) {
		for _, old := range []struct{ env, flag string }{
			{"DATABASE_DSN", "dsn"}, {"STORAGE_PRESIGN_ENDPOINT", "presign-endpoint"},
			{"SKILLS_DIRS", "skills-dirs"}, {"OIDC_FRONTEND_URL", "site-url"}, {"SERVER_BASE_URL", "base-url"},
			{"WEB_PROVIDER", "search-backend"}, {"WEB_BASE_URL", "search-base-url"},
			{"SERVER_SHUTDOWN_BUDGET", "drain-grace"}, {"LOG_LEVEL", "log-level"}, {"LOG_FILE", "log-file"},
			{"LOG_MAX_SIZE", "log-max-size"}, {"LOG_MAX_BACKUPS", "log-max-backups"}, {"LOG_MAX_AGE", "log-max-age"},
		} {
			t.Run(old.env, func(t *testing.T) {
				// The first sample differs from the deploy file's value, so a dropped
				// name falls back to a visibly different config.
				value := values[old.flag][0]
				equal(t, parse(t, nil, map[string]string{old.env: value}), parse(t, []string{"--" + old.flag + "=" + value}, nil))
			})
		}
	})
	t.Run("public origin reaches the store config", func(t *testing.T) {
		if got := parse(t, nil, nil).Raw.PresignPublicOrigin; got != "https://files.example.com" {
			t.Fatalf("public origin from file = %q", got)
		}
		env := map[string]string{"MOCHY_PRESIGN_PUBLIC_ORIGIN": "https://proxy.example.com"}
		if got := parse(t, nil, env).Raw.PresignPublicOrigin; got != env["MOCHY_PRESIGN_PUBLIC_ORIGIN"] {
			t.Fatalf("public origin from environment = %q", got)
		}
	})
	for _, s := range settings {
		t.Run(s.flag, func(t *testing.T) {
			v, ok := values[s.flag]
			if !ok {
				t.Fatalf("setting has no legal sample: %s", s.flag)
			}
			flag := func(value string) []string { return []string{"--" + s.flag + "=" + value} }
			env := map[string]string{}
			for _, name := range s.env {
				env[name] = v[0]
			}
			equal(t, parse(t, flag(v[1]), env), parse(t, flag(v[1]), nil))
			for i, name := range s.env {
				lower := maps.Clone(env)
				for _, earlier := range s.env[:i] {
					delete(lower, earlier)
				}
				lower[name] = v[1]
				equal(t, parse(t, nil, lower), parse(t, flag(v[1]), nil))
			}
			if s.file != nil {
				value := s.file(&deploy)
				if value == "" {
					t.Fatal("file field has no sample")
				}
				equal(t, parse(t, nil, nil), parse(t, flag(value), nil))
			}
			if s.lenient {
				bad := maps.Clone(env)
				bad[s.env[0]] = "invalid"
				got := parse(t, nil, bad)
				if len(got.Warnings) != 1 {
					t.Fatalf("warnings %v", got.Warnings)
				}
				got.Warnings = nil
				delete(bad, s.env[0])
				equal(t, got, parse(t, nil, bad))
			}
		})
	}
}
