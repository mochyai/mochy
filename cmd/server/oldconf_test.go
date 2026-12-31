package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
)

// Port of the old conf TestValidateClientExecutorConfig, same cases.
func TestValidateClientExecutorConfig(t *testing.T) {
	tests := []struct {
		name    string
		cfg     deployFile
		wantErr bool
	}{
		{name: "disabled", cfg: deployFile{}},
		{name: "auth required", cfg: deployFile{Server: serverSection{BaseURL: "http://localhost:52538"}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"http://localhost:5173"}}}, wantErr: true},
		{name: "unauthenticated loopback allowed", cfg: deployFile{Server: serverSection{BaseURL: "http://127.0.0.1:52538"}, ClientExecutor: clientExecutorSection{Enabled: true, AllowUnauthenticatedLoopback: true, AllowedOrigins: []string{"http://localhost:5175"}}}},
		{name: "unauthenticated public origin rejected", cfg: deployFile{Server: serverSection{BaseURL: "http://127.0.0.1:52538"}, ClientExecutor: clientExecutorSection{Enabled: true, AllowUnauthenticatedLoopback: true, AllowedOrigins: []string{"https://app.example.com"}}}, wantErr: true},
		{name: "unauthenticated public server rejected", cfg: deployFile{Server: serverSection{BaseURL: "https://api.example.com"}, ClientExecutor: clientExecutorSection{Enabled: true, AllowUnauthenticatedLoopback: true, AllowedOrigins: []string{"http://localhost:5175"}}}, wantErr: true},
		{name: "origin required", cfg: deployFile{Server: serverSection{BaseURL: "http://localhost:52538"}, Auth: authSection{Enabled: true}, ClientExecutor: clientExecutorSection{Enabled: true}}, wantErr: true},
		{name: "loopback http allowed", cfg: deployFile{Server: serverSection{BaseURL: "http://127.0.0.1:52538"}, Auth: authSection{Enabled: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"http://localhost:5173"}}}},
		{name: "public http rejected", cfg: deployFile{Server: serverSection{BaseURL: "http://api.example.com"}, Auth: authSection{Enabled: true, CookieSecure: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"https://app.example.com"}}}, wantErr: true},
		{name: "public insecure cookie rejected", cfg: deployFile{Server: serverSection{BaseURL: "https://api.example.com"}, Auth: authSection{Enabled: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"https://app.example.com"}}}, wantErr: true},
		{name: "public secure", cfg: deployFile{Server: serverSection{BaseURL: "https://api.example.com"}, Auth: authSection{Enabled: true, CookieSecure: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"https://app.example.com"}}}},
		{name: "origin path rejected", cfg: deployFile{Server: serverSection{BaseURL: "http://localhost:52538"}, Auth: authSection{Enabled: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"http://localhost:5173/path"}}}, wantErr: true},
		{name: "negative executor rate rejected", cfg: deployFile{Server: serverSection{BaseURL: "http://localhost:52538"}, Auth: authSection{Enabled: true}, ClientExecutor: clientExecutorSection{Enabled: true, AllowedOrigins: []string{"http://localhost:5173"}, RequestsPerMinute: -1}}, wantErr: true},
		{name: "negative import rate rejected", cfg: deployFile{ConversationImport: importSection{RequestsPerMinute: -1}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateClientExecutorConfig(&tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

// Port of the old conf TestValidateMachinesConfig, same cases.
func TestValidateMachinesConfig(t *testing.T) {
	ok := machinesSection{Enabled: true, MaxMachinesPerUser: 10, MaxMessageBytes: 32 << 20, MaxConcurrency: 8, PingIntervalSeconds: 20}
	with := func(f func(*machinesSection)) machinesSection { m := ok; f(&m); return m }
	local := serverSection{BaseURL: "http://localhost:52538"}
	public := serverSection{BaseURL: "https://devops.example.com"}
	authOn := authSection{Enabled: true}
	tests := []struct {
		name    string
		cfg     deployFile
		wantErr bool
	}{
		{name: "disabled", cfg: deployFile{}},
		{name: "auth enabled", cfg: deployFile{Server: public, Auth: authOn, Machines: ok}},
		{name: "auth off without loopback flag", cfg: deployFile{Server: local, Machines: ok}, wantErr: true},
		{name: "auth off loopback dev", cfg: deployFile{Server: local, Machines: with(func(m *machinesSection) { m.AllowUnauthenticatedLoopback = true })}},
		{name: "auth off loopback on public base url", cfg: deployFile{Server: public, Machines: with(func(m *machinesSection) { m.AllowUnauthenticatedLoopback = true })}, wantErr: true},
		{name: "message limit too small", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.MaxMessageBytes = 1024 })}, wantErr: true},
		{name: "negative concurrency", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.MaxConcurrency = -1 })}, wantErr: true},
		{name: "ping beyond read deadline", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PingIntervalSeconds = 60 })}, wantErr: true},
		{name: "ping at limit", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PingIntervalSeconds = 30 })}},
		{name: "ping too close to read deadline", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PingIntervalSeconds = 31 })}, wantErr: true},
		{name: "ping zero", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PingIntervalSeconds = 0 })}, wantErr: true},
		{name: "grace zero", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PendingGraceSeconds = intPtr(0) })}},
		{name: "grace max", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PendingGraceSeconds = intPtr(3600) })}},
		{name: "grace negative", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PendingGraceSeconds = intPtr(-1) })}, wantErr: true},
		{name: "grace over an hour", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PendingGraceSeconds = intPtr(3601) })}, wantErr: true},
		{name: "message limit at protocol minimum", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.MaxMessageBytes = minMachineMessageBytes })}},
		{name: "message limit below protocol minimum", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.MaxMessageBytes = minMachineMessageBytes - 1 })}, wantErr: true},
		{name: "trusted proxies v4 and v6", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.TrustedProxies = []string{"10.0.0.0/8", " 2001:db8::/32 "} })}},
		{name: "trusted proxy bare ip rejected", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.TrustedProxies = []string{"10.0.0.1"} })}, wantErr: true},
		{name: "trusted proxy garbage rejected", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.TrustedProxies = []string{"10.0.0.0/8", "proxy.example"} })}, wantErr: true},
		{name: "trusted proxy empty entry rejected", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.TrustedProxies = []string{""} })}, wantErr: true},
		{name: "negative pairing rate", cfg: deployFile{Server: public, Auth: authOn, Machines: with(func(m *machinesSection) { m.PairingLookupsPerUserMinute = -1 })}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateMachinesConfig(&tt.cfg, tt.cfg.Auth.Enabled); (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
	if err := validateMachinesConfig(&deployFile{Server: public, Machines: ok}, true); err != nil {
		t.Fatalf("builtin password auth should allow machines: %v", err)
	}
}

func intPtr(v int) *int { return &v }

// writeFile writes body as a config file in a temporary directory.
func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// conversation_import.requests_per_minute reaches the plan as given; an
// unset or zero one, and no file, leave conversation's default.
func TestImportsPerMinute(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"set":   {"conversation_import: {requests_per_minute: 3}\n", 3},
		"zero":  {"conversation_import: {requests_per_minute: 0}\n", 0},
		"unset": {"server: {}\n", 0},
	} {
		got, err := parseConfig([]string{"--state-dir", "/s", "-conf", writeFile(t, c.body)}, func(string) string { return "" }, io.Discard)
		if err != nil || got.Raw.ImportsPerMinute != c.want {
			t.Errorf("%s: %d, %v; want %d", name, got.Raw.ImportsPerMinute, err, c.want)
		}
	}
	if got, err := parseConfig([]string{"--state-dir", "/s"}, func(string) string { return "" }, io.Discard); err != nil || got.Raw.ImportsPerMinute != 0 {
		t.Errorf("no file: %d, %v", got.Raw.ImportsPerMinute, err)
	}
}

// The old names still set what they set (internal/conf Load and
// cmd/server/main.go): the old env name, then the file field, each below
// the MOCHY_* name and the flag; the old -conf flag and CONFIG_PATH name
// the file; the file's env section fills names the process left unset.
func TestOldNames(t *testing.T) {
	file := writeFile(t, `env:
  LOG_LEVEL: warn
database:
  dsn: postgres://file/db
  max_open_conns: 30
  max_idle_conns: 10
  max_lifetime: 600
  max_idle_time: 60
server:
  log:
    file: /logs/from-file.log
    max_size: 50
`)
	tests := []struct {
		name  string
		args  []string
		env   map[string]string
		check func(t *testing.T, c config)
	}{
		{name: "file dsn takes the file pool", args: []string{"-conf", file},
			check: func(t *testing.T, c config) {
				wantStr(t, "dsn", c.Raw.DSN, "postgres://file/db?max_conn_idle_time=1m0s&max_conn_lifetime=10m0s&max_conns=30&max_idle_conns=10")
			}},
		{name: "DATABASE_DSN wins over the file and keeps its own pool keys", args: []string{"--deploy-config", file},
			env: map[string]string{"DATABASE_DSN": "postgres://env/db?max_conns=4"},
			check: func(t *testing.T, c config) {
				wantStr(t, "dsn", c.Raw.DSN, "postgres://env/db?max_conn_idle_time=1m0s&max_conn_lifetime=10m0s&max_conns=4&max_idle_conns=10")
			}},
		{name: "sqlite takes no pool", args: []string{"-conf", file}, env: map[string]string{"MOCHY_DSN": "sqlite:/d"},
			check: func(t *testing.T, c config) { wantStr(t, "dsn", c.Raw.DSN, "sqlite:/d") }},
		// The old server never read CONFIG_PATH (only its Dockerfile set it).
		{name: "CONFIG_PATH is not read", env: map[string]string{"CONFIG_PATH": file},
			check: func(t *testing.T, c config) { wantStr(t, "deploy config", c.DeployConfig, "") }},
		// The old loader fell back to info on an unknown level and ignored
		// a LOG_MAX_* it could not parse (9fe5a2d conf.go:463-486,
		// main.go:98-106); both are now warned of.
		{name: "unknown level is info", env: map[string]string{"LOG_LEVEL": "loud"},
			check: func(t *testing.T, c config) {
				wantStr(t, "log level", c.Log.Level, "")
				wantWarning(t, c, "log level")
			}},
		{name: "unparsable LOG_MAX_ is ignored", args: []string{"-conf", file},
			env: map[string]string{"LOG_MAX_SIZE": "big", "LOG_MAX_BACKUPS": "x", "LOG_MAX_AGE": "y"},
			check: func(t *testing.T, c config) {
				if f := c.Log.File; f.MaxSizeMB != 50 || f.MaxBackups != 0 || f.MaxAgeDays != 0 {
					t.Errorf("log file %+v, want the file's size and the defaults", f)
				}
				for _, k := range []string{"LOG_MAX_SIZE", "LOG_MAX_BACKUPS", "LOG_MAX_AGE"} {
					wantWarning(t, c, k)
				}
			}},
		{name: "env section fills an unset name", args: []string{"-conf", file},
			check: func(t *testing.T, c config) { wantStr(t, "log level", c.Log.Level, "warn") }},
		{name: "process env wins over the env section", args: []string{"-conf", file}, env: map[string]string{"LOG_LEVEL": "error"},
			check: func(t *testing.T, c config) { wantStr(t, "log level", c.Log.Level, "error") }},
		{name: "file log", args: []string{"-conf", file},
			check: func(t *testing.T, c config) {
				wantStr(t, "log file", c.Log.File.Path, "/logs/from-file.log")
				if c.Log.File.MaxSizeMB != 50 {
					t.Errorf("max size %d, want 50", c.Log.File.MaxSizeMB)
				}
			}},
		{name: "log flags", args: []string{"--log-level", "error", "--log-format", "json", "--log-file", "/f.log", "--log-max-age", "9"},
			env: map[string]string{"MOCHY_LOG_LEVEL": "debug"},
			check: func(t *testing.T, c config) {
				if c.Log.Level != "error" || c.Log.Format != "json" || c.Log.File.Path != "/f.log" || c.Log.File.MaxAgeDays != 9 {
					t.Errorf("log %+v", c.Log)
				}
			}},
		{name: "the old WEB_ names set the search backend", env: map[string]string{"WEB_PROVIDER": "firecrawl",
			"WEB_API_KEY": "fc-env", "WEB_BASE_URL": "https://fc.example"},
			check: func(t *testing.T, c config) {
				if c.Search.Backend != "firecrawl" || c.Search.APIKey.Reveal() != "fc-env" || c.Search.BaseURL != "https://fc.example" {
					t.Errorf("search %+v", c.Search)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			c, err := parseConfig(append([]string{"--state-dir", "/s"}, tt.args...), getenv, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, c)
		})
	}
}

func wantStr(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func wantWarning(t *testing.T, c config, what string) {
	t.Helper()
	if !slices.ContainsFunc(c.Warnings, func(s string) bool { return strings.Contains(s, what) }) {
		t.Errorf("warnings %q, want one naming %q", c.Warnings, what)
	}
}

func wantDisabled(t *testing.T, c config, what string) {
	t.Helper()
	if !slices.ContainsFunc(c.Disabled, func(s string) bool { return strings.HasPrefix(s, what) }) {
		t.Errorf("disabled %q, want an entry starting %q", c.Disabled, what)
	}
}

// authOnFile is an auth block the OIDC provider accepts.
const authOnFile = "auth: {enabled: true, provider: \"https://idp.example\", client_id: web}\n"

// A section the old loader refused is refused at start (exit 2 from run):
// the old file is accepted as it was, never more loosely.
func TestOldSectionsRejected(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		env        map[string]string
	}{
		{"negative executions", "executions: {background_total: -1}\n", nil},
		{"bad runner label prefix", "runner: {label_prefix: 'a b'}\n", nil},
		{"machines without auth", "machines: {enabled: true}\n", nil},
		{"MACHINES_ENABLED without auth", "", map[string]string{"MACHINES_ENABLED": "true"}},
		{"bad MACHINES_TRUSTED_PROXIES", authOnFile + "machines: {enabled: true}\n",
			map[string]string{"MACHINES_TRUSTED_PROXIES": "10.0.0.0/8,nope"}},
		{"client executor without origins", authOnFile + "client_executor: {enabled: true}\n", nil},
		{"negative import rate", "conversation_import: {requests_per_minute: -1}\n", nil},
		{"unknown log format", "", map[string]string{"MOCHY_LOG_FORMAT": "xml"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := writeFile(t, tt.body)
			getenv := func(k string) string { return tt.env[k] }
			if _, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, getenv, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

// A configured part this server does not link is reported and left off, and the
// server starts, as the old server started without a blob store
// (cmd/server/main.go:280-351). The defaults the old loader applied let a
// bare `enabled: true` validate. The web block, the runner (the Docker
// sandbox) and user machines are linked.
func TestDisabledSections(t *testing.T) {
	file := writeFile(t, `server:
  base_url: http://127.0.0.1:52538
auth: {enabled: true, provider: "https://idp.example", client_id: web}
storage: {blob_url: "s3://bucket?region=us-east-1"}
runner: {enabled: true}
web: {provider: firecrawl, api_key: fc-x}
client_executor: {enabled: true, allowed_origins: ["http://localhost:5173"]}
machines: {enabled: true}
executions: {background_total: 4}
`)
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"executions"} {
		wantDisabled(t, c, what)
	}
	if slices.ContainsFunc(c.Disabled, func(s string) bool {
		return strings.HasPrefix(s, "auth") || strings.HasPrefix(s, "storage") || strings.HasPrefix(s, "web") ||
			strings.HasPrefix(s, "runner") || strings.HasPrefix(s, "machines") || strings.HasPrefix(s, "client_executor")
	}) {
		t.Errorf("a linked part reported off: %q", c.Disabled)
	}
	if ce := c.ClientExecutor; ce == nil || !slices.Equal(ce.AllowedOrigins, []string{"http://localhost:5173"}) ||
		ce.ConnectsPerMinute != 30 || ce.LeasesPerMinute != 240 || ce.RequestsPerMinute != 120 || ce.TransferBytesPerMinute != 1<<30 {
		t.Errorf("client executor = %+v, want allowed_origins [http://localhost:5173] and old default rate limits", c.ClientExecutor)
	}
	if c.Raw.Identity != domain.IdentityOIDC || c.Raw.BlobURL == "" || c.Raw.Sandbox != domain.SandboxDocker {
		t.Errorf("identity %q, blob URL %q, sandbox %q: auth, storage and runner are linked", c.Raw.Identity, c.Raw.BlobURL, c.Raw.Sandbox)
	}
	if m := c.Machines; m == nil || m.MaxMachinesPerUser != 10 || m.MaxMessageBytes != 32<<20 || m.Grace != nil ||
		m.PingInterval != 20*time.Second || m.PairingStartsPerIP != 10 || m.PairingStarts != 300 ||
		m.PairingLookupsPerUser != 5 || m.DownloadURL != DefaultMachineDownloadURL {
		t.Errorf("machines %+v, want the old defaults", c.Machines)
	}
	if c.Search.Backend != "firecrawl" || c.Search.APIKey.Reveal() != "fc-x" {
		t.Errorf("search %+v, want the file's web block", c.Search)
	}
	c, err = parseConfig([]string{"--state-dir", "/s"}, func(string) string { return "" }, io.Discard)
	if err != nil || c.Disabled != nil {
		t.Fatalf("no file: disabled %q, err %v", c.Disabled, err)
	}
}

// The old storage block sets blob/s3 and the file limits (internal/conf/
// conf.go:200-206, 361-366, 456-458): presign_expiry is seconds, max_file_size
// bytes, and 0 or less is the default, as the old loader replaced 0 and let
// nothing else be set. Which name wins is TestSettingsPrecedence's.
func TestOldStorageNames(t *testing.T) {
	file := writeFile(t, `storage:
  blob_url: "s3://devops-files?region=us-east-1&endpoint=http://minio:9000&s3ForcePathStyle=true"
  presign_endpoint: "https://oss.example.com"
  max_file_size: 52428800
  presign_expiry: 600
`)
	zero := writeFile(t, "storage: {blob_url: \"s3://b\", max_file_size: 0, presign_expiry: -5}\n")
	tests := []struct {
		name string
		file string
		want domain.RawConfig
	}{
		{name: "the file's storage block", file: file,
			want: domain.RawConfig{BlobURL: "s3://devops-files?region=us-east-1&endpoint=http://minio:9000&s3ForcePathStyle=true",
				PresignEndpoint: "https://oss.example.com", MaxFileSize: 50 << 20, PresignExpiry: 10 * time.Minute}},
		{name: "zero and negative are the defaults", file: zero, want: domain.RawConfig{BlobURL: "s3://b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := parseConfig([]string{"--state-dir", "/s", "-conf", tt.file}, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			got := domain.RawConfig{BlobURL: c.Raw.BlobURL, PresignEndpoint: c.Raw.PresignEndpoint,
				MaxFileSize: c.Raw.MaxFileSize, PresignExpiry: c.Raw.PresignExpiry}
			if got != tt.want {
				t.Fatalf("storage = %+v, want %+v", got, tt.want)
			}
			if slices.ContainsFunc(c.Disabled, func(s string) bool { return strings.HasPrefix(s, "storage") }) {
				t.Errorf("an s3:// blob URL reported off: %q", c.Disabled)
			}
		})
	}
}

// A blob URL that is not s3:// (the old file:// fileblob) is reported and
// left off, and blobs stay in --blob-dir, as before blob/s3 was linked.
func TestOldStorageFileURL(t *testing.T) {
	file := writeFile(t, "storage: {blob_url: \"file:///var/blob\"}\n")
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	wantDisabled(t, c, "storage.blob_url")
	if c.Raw.BlobURL != "" || c.Raw.BlobDir != filepath.Join("/s", "blob") {
		t.Fatalf("blob URL %q dir %q, want localfs in the state dir", c.Raw.BlobURL, c.Raw.BlobDir)
	}
}

// MOCHY_ROOT_KEY reaches the plan, which a form without a root key store
// (s3 on PG: more than one process) needs.
func TestRootKeyFromEnv(t *testing.T) {
	c, err := parseConfig([]string{"--state-dir", "/s"}, func(k string) string {
		return map[string]string{"MOCHY_ROOT_KEY": "k-from-env"}[k]
	}, io.Discard)
	if err != nil || c.Raw.RootKey.Reveal() != "k-from-env" {
		t.Fatalf("root key %q, err %v", c.Raw.RootKey.Reveal(), err)
	}
}

// The old drain names keep their semantics through the table: a negative
// file budget still fails validation rather than meaning the default.
func TestOldShutdownBudgetNegative(t *testing.T) {
	file := writeFile(t, "server: {shutdown_budget: -2s}\n")
	if _, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("err = %v", err)
	}
	ok := writeFile(t, "server: {shutdown_budget: 30s}\n")
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", ok}, func(string) string { return "" }, io.Discard)
	if err != nil || c.Raw.Timings.DrainGrace != 30*time.Second {
		t.Fatalf("grace %v, err %v", c.Raw.Timings.DrainGrace, err)
	}
}

// -conf defaults to configs/config.yaml, as the old server's did
// (cmd/server/main.go:83). That default missing is the built-in catalog;
// a path given and missing is an error.
func TestDefaultConfPath(t *testing.T) {
	none := func(string) string { return "" }
	t.Chdir(t.TempDir())
	c, err := parseConfig([]string{"--state-dir", "/s"}, none, io.Discard)
	if err != nil || c.DeployConfig != "" {
		t.Fatalf("no default file: deploy config %q, err %v", c.DeployConfig, err)
	}
	for _, tt := range []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"-conf", []string{"-conf", "missing.yaml"}, nil},
		{"--deploy-config", []string{"--deploy-config", "configs/config.yaml"}, nil},
		{"MOCHY_DEPLOY_CONFIG", nil, map[string]string{"MOCHY_DEPLOY_CONFIG": "missing.yaml"}},
	} {
		getenv := func(k string) string { return tt.env[k] }
		if _, err := parseConfig(append([]string{"--state-dir", "/s"}, tt.args...), getenv, io.Discard); err == nil {
			t.Errorf("%s naming a missing file: no error", tt.name)
		}
	}
	if err := os.MkdirAll("configs", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("configs", "config.yaml"), []byte("server: {log_level: warn}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = parseConfig([]string{"--state-dir", "/s"}, none, io.Discard)
	if err != nil || c.DeployConfig != DefaultConf || c.Log.Level != "warn" {
		t.Fatalf("default file: deploy config %q, level %q, err %v", c.DeployConfig, c.Log.Level, err)
	}
}

// Negative log and pool limits start, as the old server started with them:
// the log limits mean no backup or age limit (size: the default), and the
// pool values reach store/pg's DSN keys as given, where database/sql reads
// them as no limit and no expiry.
func TestNegativeLimitsAccepted(t *testing.T) {
	file := writeFile(t, `database:
  dsn: postgres://h/db
  max_open_conns: -1
  max_idle_conns: -1
  max_lifetime: -1
  max_idle_time: -1
server:
  log: {file: /x.log, max_size: -1, max_backups: -1, max_age: -1}
`)
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	wantStr(t, "dsn", c.Raw.DSN, "postgres://h/db?max_conn_idle_time=-1s&max_conn_lifetime=-1s&max_conns=-1&max_idle_conns=-1")
	if f := c.Log.File; f.MaxSizeMB != -1 || f.MaxBackups != -1 || f.MaxAgeDays != -1 {
		t.Errorf("log file %+v", f)
	}
	if c.Warnings != nil {
		t.Errorf("warnings %q", c.Warnings)
	}
}

func TestServerTrustedProxies(t *testing.T) {
	file := writeFile(t, authOnFile+`server:
  trusted_proxies: ["10.0.0.0/8", "172.16.0.0/16"]
machines:
  enabled: true
  trusted_proxies: ["172.16.0.0/16", "192.168.1.1/32"]
`)
	c, err := parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(c.TrustedProxies))
	for i, p := range c.TrustedProxies {
		got[i] = p.String()
	}
	want := []string{"10.0.0.0/8", "172.16.0.0/16", "192.168.1.1/32"}
	if !slices.Equal(got, want) {
		t.Fatalf("trusted proxies = %v, want %v", got, want)
	}

	c, err = parseConfig([]string{"--state-dir", "/s", "-conf", file}, func(k string) string {
		return map[string]string{"MOCHY_TRUSTED_PROXIES": "2001:db8::/32"}[k]
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got = make([]string, len(c.TrustedProxies))
	for i, p := range c.TrustedProxies {
		got[i] = p.String()
	}
	want = []string{"2001:db8::/32", "172.16.0.0/16", "192.168.1.1/32"}
	if !slices.Equal(got, want) {
		t.Fatalf("env override trusted proxies = %v, want %v", got, want)
	}

	c, err = parseConfig([]string{"--state-dir", "/s"}, func(k string) string {
		return map[string]string{"MOCHY_TRUSTED_PROXIES": "10.0.0.0/8"}[k]
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies) != 1 || c.TrustedProxies[0].String() != "10.0.0.0/8" {
		t.Fatalf("no-file env trusted proxies = %v", c.TrustedProxies)
	}

	for _, tc := range []struct {
		name string
		body string
		env  map[string]string
	}{
		{"bad server.trusted_proxies in file", "server: {trusted_proxies: ['10.0.0.1']}\n", nil},
		{"bad MOCHY_TRUSTED_PROXIES without file", "", map[string]string{"MOCHY_TRUSTED_PROXIES": "not-a-cidr"}},
		{"bad MOCHY_TRUSTED_PROXIES with file", "server: {}\n", map[string]string{"MOCHY_TRUSTED_PROXIES": "10.0.0.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--state-dir", "/s"}
			if tc.body != "" {
				args = append(args, "-conf", writeFile(t, tc.body))
			}
			if _, err := parseConfig(args, func(k string) string { return tc.env[k] }, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
		})
	}
}
