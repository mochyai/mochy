package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/obs/otlp"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
)

func parseConfig(args []string, getenv func(string) string, stderr io.Writer) (config, error) {
	return parseConfigWith(args, getenv, stderr)
}

func TestParseConfig(t *testing.T) {
	dir := t.TempDir()
	envFile, flagFile := filepath.Join(dir, "e.yaml"), filepath.Join(dir, "f.json")
	for _, p := range []string{envFile, flagFile} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	def := domain.DefaultTimings()
	short := domain.Timings{LivenessTTL: 3 * time.Second, DrainGrace: 4 * time.Second, DrainProbeDelay: 0}
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		want    config
		wantErr error
		anyErr  bool
	}{
		{
			name: "defaults",
			args: []string{"--state-dir", "/s", "--dsn", "sqlite:/d"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, DSN: "sqlite:/d",
				BlobDir: filepath.Join("/s", "blob"), Listen: "127.0.0.1:52538"}},
		},
		{
			name: "env fills every flag",
			env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_DSN": "postgres://h/db", "MOCHY_BLOB_DIR": "/b",
				"MOCHY_LISTEN": "127.0.0.1:0", "MOCHY_WEBFETCH_ALLOW_PRIVATE": "true", "MOCHY_FRONTEND_DIR": "/web"},
			want: config{StateDir: "/s", FrontendDir: "/web", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, DSN: "postgres://h/db",
				BlobDir: "/b", Listen: "127.0.0.1:0", WebFetchAllowPrivate: true}},
		},
		{
			name: "flags override env",
			args: []string{"--state-dir", "/f", "--listen", "[::1]:9", "--webfetch-allow-private=false", "--frontend-dir", "/fw"},
			env: map[string]string{"MOCHY_STATE_DIR": "/e", "MOCHY_LISTEN": "127.0.0.1:1", "MOCHY_WEBFETCH_ALLOW_PRIVATE": "1",
				"MOCHY_FRONTEND_DIR": "/ew"},
			want: config{StateDir: "/f", FrontendDir: "/fw", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/f", "blob"), Listen: "[::1]:9"}},
		},
		{name: "explicit single", args: []string{"--form=single", "--state-dir", "/s"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		// The form table, not the flag, decides what cloud admits.
		{name: "cloud form", env: map[string]string{"MOCHY_FORM": "cloud", "MOCHY_STATE_DIR": "/s", "MOCHY_LISTEN": "0.0.0.0:52538"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormCloud, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: "0.0.0.0:52538"}}},
		{name: "unknown form rejected", args: []string{"--form=selfhost", "--state-dir", "/s"}, wantErr: ErrFormNotAvailable},
		{name: "desktop rejected", env: map[string]string{"MOCHY_FORM": "desktop", "MOCHY_STATE_DIR": "/s"}, wantErr: ErrFormNotAvailable},
		{name: "empty search backend", args: []string{"--state-dir", "/s", "--search-backend="},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "search backend flags", args: []string{"--state-dir", "/s", "--search-backend", "brave", "--search-base-url", "https://b.example"},
			want: config{StateDir: "/s", Search: searchConfig{Backend: "brave", BaseURL: "https://b.example"}, Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "search backend env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_SEARCH_BACKEND": "firecrawl",
			"MOCHY_SEARCH_BASE_URL": "https://fc.example/v2", "MOCHY_SEARCH_API_KEY": "fc-new", "WEB_API_KEY": "fc-old"},
			want: config{StateDir: "/s", Search: searchConfig{Backend: "firecrawl", BaseURL: "https://fc.example/v2", APIKey: kernel.NewSecret("fc-new")},
				Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "timing flags", args: []string{"--state-dir", "/s", "--lease-ttl=3s", "--drain-grace=4s", "--drain-probe-delay=0s"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: short,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "timing env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_LEASE_TTL": "3s",
			"MOCHY_DRAIN_GRACE": "4s", "MOCHY_DRAIN_PROBE_DELAY": "0s"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: short,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "timing flag overrides env", args: []string{"--state-dir", "/s", "--lease-ttl=3s"},
			env: map[string]string{"MOCHY_LEASE_TTL": "9s"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: domain.Timings{LivenessTTL: 3 * time.Second, DrainGrace: def.DrainGrace, DrainProbeDelay: def.DrainProbeDelay},
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "ask away flag", args: []string{"--state-dir", "/s", "--ask-away-timeout=150ms"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: domain.Timings{LivenessTTL: def.LivenessTTL, DrainGrace: def.DrainGrace, DrainProbeDelay: def.DrainProbeDelay,
					AskAway: 150 * time.Millisecond}, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "ask away env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_ASK_AWAY_TIMEOUT": "2m"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: domain.Timings{LivenessTTL: def.LivenessTTL, DrainGrace: def.DrainGrace, DrainProbeDelay: def.DrainProbeDelay,
					AskAway: 2 * time.Minute}, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "negative ask away", args: []string{"--state-dir", "/s", "--ask-away-timeout=-1s"}, wantErr: domain.ErrInvalidConfig},
		{name: "pprof loopback", args: []string{"--state-dir", "/s", "--pprof-addr", "127.0.0.1:0"},
			want: config{StateDir: "/s", PprofAddr: "127.0.0.1:0", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "pprof env localhost", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_PPROF_ADDR": "localhost:6060"},
			want: config{StateDir: "/s", PprofAddr: "localhost:6060", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "pprof all interfaces rejected", args: []string{"--state-dir", "/s", "--pprof-addr", ":6060"}, wantErr: ErrPprofNotLoopback},
		{name: "pprof public rejected", args: []string{"--state-dir", "/s", "--pprof-addr", "10.0.0.1:6060"}, wantErr: ErrPprofNotLoopback},
		{name: "pprof no port", args: []string{"--state-dir", "/s", "--pprof-addr", "127.0.0.1"}, anyErr: true},
		{name: "metrics addr flag", args: []string{"--state-dir", "/s", "--metrics-addr", "127.0.0.1:9090"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen, MetricsAddr: "127.0.0.1:9090"}}},
		{name: "metrics addr env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_METRICS_ADDR": "127.0.0.1:9091"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen, MetricsAddr: "127.0.0.1:9091"}}},
		{name: "metrics addr flag overrides env", args: []string{"--state-dir", "/s", "--metrics-addr", "127.0.0.1:9092"},
			env: map[string]string{"MOCHY_METRICS_ADDR": "127.0.0.1:9091"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen, MetricsAddr: "127.0.0.1:9092"}}},
		{name: "bad duration env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_DRAIN_GRACE": "soon"}, anyErr: true},
		{name: "bad duration flag", args: []string{"--state-dir", "/s", "--lease-ttl=x"}, anyErr: true},
		{name: "probe delay not below grace", args: []string{"--state-dir", "/s", "--drain-grace=5s", "--drain-probe-delay=5s"},
			wantErr: domain.ErrInvalidConfig},
		// Port of TestLoadShutdownBudget: the drain budget must be a positive
		// duration.
		{name: "zero drain grace", args: []string{"--state-dir", "/s", "--drain-grace=0s", "--drain-probe-delay=0s"},
			wantErr: domain.ErrInvalidConfig},
		{name: "negative drain grace", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_DRAIN_GRACE": "-1s"},
			wantErr: domain.ErrInvalidConfig},
		{name: "lease ttl below minimum", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_LEASE_TTL": "10ms"},
			wantErr: domain.ErrInvalidConfig},
		{name: "deploy config env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_DEPLOY_CONFIG": envFile},
			want: config{StateDir: "/s", DeployConfig: envFile, Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "deploy config flag overrides env", args: []string{"--state-dir", "/s", "--deploy-config", flagFile},
			env: map[string]string{"MOCHY_DEPLOY_CONFIG": envFile},
			want: config{StateDir: "/s", DeployConfig: flagFile, Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "skills dirs env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "SKILLS_DIRS": "/a,/b"},
			want: config{StateDir: "/s", SkillsDirs: "/a,/b", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "skills dirs flag overrides env", args: []string{"--state-dir", "/s", "--skills-dirs", "/c"},
			env: map[string]string{"SKILLS_DIRS": "/a,/b"},
			want: config{StateDir: "/s", SkillsDirs: "/c", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "site url env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_SITE_URL": "https://chat.example.com"},
			want: config{StateDir: "/s", SiteURL: "https://chat.example.com", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "site url flag overrides env", args: []string{"--state-dir", "/s", "--site-url", "https://f.example.com"},
			env: map[string]string{"MOCHY_SITE_URL": "https://e.example.com"},
			want: config{StateDir: "/s", SiteURL: "https://f.example.com", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "model attachment key from env only", env: map[string]string{
			"MOCHY_STATE_DIR": "/s", "MOCHY_BASE_URL": "https://chat.example", "MOCHY_MODEL_ATTACHMENT_KEY": "synthetic model attachment key for tests"},
			want: config{StateDir: "/s", BaseURL: "https://chat.example", ModelAttachmentKey: kernel.NewSecret("synthetic model attachment key for tests"),
				Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "model attachment key is no flag", args: []string{"--state-dir", "/s", "--model-attachment-key", "test"}, anyErr: true},
		{name: "launch token from env only", env: map[string]string{"MOCHY_STATE_DIR": "/s", LaunchTokenEnv: "tok"},
			want: config{StateDir: "/s", LaunchToken: "tok", Raw: domain.RawConfig{Form: domain.FormSingle,
				Timings: def, BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}}},
		{name: "launch token is no flag", args: []string{"--state-dir", "/s", "--launch-token", "tok"}, anyErr: true},
		{name: "no state dir", args: []string{"--dsn", "sqlite:/d"}, wantErr: ErrStateDirRequired},
		{name: "bad bool env", env: map[string]string{"MOCHY_WEBFETCH_ALLOW_PRIVATE": "maybe"}, anyErr: true},
		{name: "unknown flag", args: []string{"--nope"}, anyErr: true},
		{name: "positional argument", args: []string{"--state-dir", "/s", "extra"}, anyErr: true},
		{
			name: "recordings from the old env names",
			env:  map[string]string{"MOCHY_STATE_DIR": "/s", "EXPERIENCE_BLOB_URL": "s3://rec?region=r", "EXPERIENCE_RETENTION_DAYS": "7"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, BlobDir: filepath.Join("/s", "blob"),
				Listen: DefaultListen, ExperienceBlobURL: "s3://rec?region=r", ExperienceRetention: 7 * 24 * time.Hour}},
		},
		{
			name: "recordings in a file URL",
			args: []string{"--state-dir", "/s", "--experience-blob-url", "file:///rec"},
			want: config{StateDir: "/s", Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def, BlobDir: filepath.Join("/s", "blob"),
				Listen: DefaultListen, ExperienceBlobDir: filepath.FromSlash("/rec")}},
		},
		{
			name: "recordings URL not linked",
			args: []string{"--state-dir", "/s", "--experience-blob-url", "gs://rec"},
			want: config{StateDir: "/s", Disabled: []string{"experience-blob-url gs://rec: only s3:// and file:// are linked; recordings stay in " +
				filepath.Join("/s", "experience-blobs")}, Raw: domain.RawConfig{Form: domain.FormSingle, Timings: def,
				BlobDir: filepath.Join("/s", "blob"), Listen: DefaultListen}},
		},
		{name: "retention not whole days", args: []string{"--state-dir", "/s", "--experience-retention-days", "1.5"}, wantErr: domain.ErrInvalidConfig},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := parseConfig(tt.args, getenv, io.Discard)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			case tt.anyErr:
				if err == nil {
					t.Fatalf("err = nil, want an error (got %+v)", got)
				}
				return
			case err != nil:
				t.Fatalf("err = %v", err)
			}
			// Every case keeps its recordings in the default root and for the
			// default time unless it says otherwise.
			if tt.want.Raw.ExperienceBlobDir == "" && tt.want.Raw.ExperienceBlobURL == "" {
				tt.want.Raw.ExperienceBlobDir = filepath.Join(tt.want.StateDir, "experience-blobs")
			}
			if tt.want.Raw.ExperienceRetention == 0 {
				tt.want.Raw.ExperienceRetention = 30 * 24 * time.Hour
			}
			if tt.want.BaseURL == "" {
				tt.want.BaseURL = DefaultBaseURL
			}
			// No case's file names a channel, skill directory or memory
			// setting.
			if tt.want.Deploy == nil {
				tt.want.Deploy = &wire.DeployConfig{}
			}
			if tt.want.SkillsDirs == "" {
				tt.want.SkillsDirs = DefaultSkillsDir
			}
			if tt.want.Memory == (memorydomain.Config{}) {
				tt.want.Memory = memorydomain.DefaultConfig()
			}
			if tt.want.Titles == (titlesdomain.Config{}) {
				tt.want.Titles = titlesdomain.DefaultConfig()
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// The resolved public backend address (--base-url, MOCHY_BASE_URL,
// SERVER_BASE_URL, server.base_url, DefaultBaseURL) supplies OIDC's default
// callback URL unless auth.redirect_url or OIDC_REDIRECT_URL sets one
// explicitly; SiteURL never overwrites OIDC's FrontendURL.
func TestBaseURLReachesDefaultOIDCRedirect(t *testing.T) {
	baseAuth := writeFile(t, `server: {base_url: "http://localhost:52538"}
auth:
  enabled: true
  provider: "https://idp.example"
  client_id: "web"
  frontend_url: "https://login-front.example"
`)
	explicitRedirect := writeFile(t, `server: {base_url: "http://localhost:52538"}
auth:
  enabled: true
  provider: "https://idp.example"
  client_id: "web"
  redirect_url: "https://explicit.example/custom/cb"
  frontend_url: "https://login-front.example"
`)
	noServerBase := writeFile(t, `auth:
  enabled: true
  provider: "https://idp.example"
  client_id: "web"
  frontend_url: "https://login-front.example"
`)

	for _, tt := range []struct {
		name         string
		file         string
		args         []string
		env          map[string]string
		wantRedirect string
		wantFrontend string
		wantSite     string
	}{
		{
			name:         "default base url when file omits server.base_url",
			file:         noServerBase,
			wantRedirect: DefaultBaseURL + "/api/auth/callback",
			wantFrontend: "https://login-front.example",
			wantSite:     "https://login-front.example",
		},
		{
			name:         "MOCHY_BASE_URL overrides file and SERVER_BASE_URL",
			file:         baseAuth,
			env:          map[string]string{"MOCHY_BASE_URL": "https://env-api.example", "SERVER_BASE_URL": "https://old-env.example"},
			wantRedirect: "https://env-api.example/api/auth/callback",
			wantFrontend: "https://login-front.example",
			wantSite:     "https://login-front.example",
		},
		{
			name:         "flag --base-url overrides env and --site-url leaves FrontendURL intact",
			file:         baseAuth,
			args:         []string{"--base-url", "https://flag-api.example", "--site-url", "https://referer-only.example"},
			env:          map[string]string{"MOCHY_BASE_URL": "https://env-api.example"},
			wantRedirect: "https://flag-api.example/api/auth/callback",
			wantFrontend: "https://login-front.example",
			wantSite:     "https://referer-only.example",
		},
		{
			name:         "explicit auth.redirect_url wins over --base-url and MOCHY_BASE_URL",
			file:         explicitRedirect,
			args:         []string{"--base-url", "https://flag-api.example"},
			env:          map[string]string{"MOCHY_BASE_URL": "https://env-api.example", "MOCHY_SITE_URL": "https://site.example"},
			wantRedirect: "https://explicit.example/custom/cb",
			wantFrontend: "https://login-front.example",
			wantSite:     "https://site.example",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"--state-dir", "/s", "--deploy-config", tt.file}, tt.args...)
			got, err := parseConfig(args, func(k string) string { return tt.env[k] }, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if got.OIDC == nil {
				t.Fatal("OIDC config is nil")
			}
			if got.OIDC.RedirectURL != tt.wantRedirect {
				t.Errorf("RedirectURL = %q, want %q", got.OIDC.RedirectURL, tt.wantRedirect)
			}
			if got.OIDC.FrontendURL != tt.wantFrontend {
				t.Errorf("FrontendURL = %q, want %q", got.OIDC.FrontendURL, tt.wantFrontend)
			}
			if got.SiteURL != tt.wantSite {
				t.Errorf("SiteURL = %q, want %q", got.SiteURL, tt.wantSite)
			}
		})
	}
}

// The deploy file is read once, by parseConfig: the deployment, its skill
// directories and its memories block come with the rest of the config, and
// --skills-dirs replaces the file's directories.
func TestParseConfigCarriesDeployment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	body := "eino:\n  default_model: m1\nskills:\n  dirs: [/opt/skills, ./more]\nmemories:\n  enabled: true\n  extract_model: small\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	none := func(string) string { return "" }
	cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", path}, none, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Deploy == nil || cfg.Deploy.DefaultModel != "m1" || cfg.SkillsDirs != "/opt/skills,./more" ||
		!cfg.Memory.Enabled || cfg.Memory.ExtractModel != "small" {
		t.Fatalf("deploy %+v, skills %q, memory %+v", cfg.Deploy, cfg.SkillsDirs, cfg.Memory)
	}
	cfg, err = parseConfig([]string{"--state-dir", dir, "-conf", path, "--skills-dirs", "/x"}, none, io.Discard)
	if err != nil || cfg.SkillsDirs != "/x" {
		t.Fatalf("--skills-dirs: %q %v", cfg.SkillsDirs, err)
	}
	if err := os.WriteFile(path, []byte("memories: [1]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseConfig([]string{"--state-dir", dir, "-conf", path}, none, io.Discard); err == nil {
		t.Fatal("a malformed memories block parsed")
	}
}

func TestParseConfigTitles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	if err := os.WriteFile(path, []byte("titles:\n  enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	none := func(string) string { return "" }
	cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", path}, none, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Titles.Enabled {
		t.Fatalf("deploy file titles.enabled=false: got Enabled=true")
	}
	cfg, err = parseConfig([]string{"--state-dir", dir, "-conf", path, "--title-summary=on"}, none, io.Discard)
	if err != nil || !cfg.Titles.Enabled {
		t.Fatalf("--title-summary=on override: %+v %v", cfg.Titles, err)
	}
	envOff := func(k string) string {
		if k == "MOCHY_TITLE_SUMMARY" {
			return "off"
		}
		return ""
	}
	cfg, err = parseConfig([]string{"--state-dir", dir}, envOff, io.Discard)
	if err != nil || cfg.Titles.Enabled {
		t.Fatalf("MOCHY_TITLE_SUMMARY=off: %+v %v", cfg.Titles, err)
	}
	if _, err := parseConfig([]string{"--state-dir", dir, "--title-summary=maybe"}, none, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("invalid --title-summary: err = %v, want ErrInvalidConfig", err)
	}
}

func TestParseConfigModelEdgeAndCheckDelivery(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "edge.key")
	if err := os.WriteFile(keyPath, []byte("file-edge-secret-0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	confPath := filepath.Join(dir, "deploy.yaml")
	if err := os.WriteFile(confPath, []byte(`storage:
  blob_url: s3://my-bucket?prefix=prod
  model_edge_mode: cloudfront_rsa
  model_edge_origin: https://cdn.example.com
  model_edge_key_id: K123
  model_edge_time_bucket: 86400
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// YAML fields + MOCHY_MODEL_EDGE_KEY_FILE + --check-delivery.
	envFile := func(k string) string {
		if k == "MOCHY_MODEL_EDGE_KEY_FILE" {
			return keyPath
		}
		return ""
	}
	cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", confPath, "--check-delivery"}, envFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.CheckDelivery {
		t.Fatal("CheckDelivery = false, want true")
	}
	if cfg.ModelEdge.Mode != "cloudfront_rsa" || cfg.ModelEdge.Origin != "https://cdn.example.com" ||
		cfg.ModelEdge.KeyID != "K123" || cfg.ModelEdge.TimeBucket != 24*time.Hour ||
		cfg.ModelEdge.Secret.Reveal() != "file-edge-secret-0123456789abcdef" {
		t.Fatalf("YAML + key file ModelEdge = %+v", cfg.ModelEdge)
	}

	// Env vars override YAML, and MOCHY_MODEL_EDGE_KEY takes precedence over MOCHY_MODEL_EDGE_KEY_FILE.
	envDirect := func(k string) string {
		switch k {
		case "MOCHY_MODEL_EDGE_MODE":
			return "hmac"
		case "MOCHY_MODEL_EDGE_ORIGIN":
			return "https://oss.example.com"
		case "MOCHY_MODEL_EDGE_KEY_ID":
			return "k2"
		case "MOCHY_MODEL_EDGE_TIME_BUCKET":
			return "2h"
		case "MOCHY_MODEL_EDGE_KEY":
			return "env-edge-secret-0123456789abcdef"
		case "MOCHY_MODEL_EDGE_KEY_FILE":
			return filepath.Join(dir, "missing.key")
		}
		return ""
	}
	cfg, err = parseConfig([]string{"--state-dir", dir, "-conf", confPath}, envDirect, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModelEdge.Mode != "hmac" || cfg.ModelEdge.Origin != "https://oss.example.com" ||
		cfg.ModelEdge.KeyID != "k2" || cfg.ModelEdge.TimeBucket != 2*time.Hour ||
		cfg.ModelEdge.Secret.Reveal() != "env-edge-secret-0123456789abcdef" {
		t.Fatalf("env override ModelEdge = %+v", cfg.ModelEdge)
	}

	// MOCHY_MODEL_EDGE_MODE=off/none disables YAML model_edge_mode and never reads MOCHY_MODEL_EDGE_KEY_FILE.
	for _, offVal := range []string{"off", "NONE"} {
		envOff := func(k string) string {
			switch k {
			case "MOCHY_MODEL_EDGE_MODE":
				return offVal
			case "MOCHY_MODEL_EDGE_KEY_FILE":
				return filepath.Join(dir, "missing.key")
			}
			return ""
		}
		gotOff, err := parseConfig([]string{"--state-dir", dir, "-conf", confPath}, envOff, io.Discard)
		if err != nil {
			t.Fatalf("MOCHY_MODEL_EDGE_MODE=%s: %v", offVal, err)
		}
		if gotOff.ModelEdge != (filesapp.ModelEdgeConfig{}) {
			t.Fatalf("MOCHY_MODEL_EDGE_MODE=%s: ModelEdge = %+v, want zero", offVal, gotOff.ModelEdge)
		}
	}

	// Missing MOCHY_MODEL_EDGE_KEY_FILE when edge is enabled fails with ErrInvalidConfig.
	envMissingFile := func(k string) string {
		if k == "MOCHY_MODEL_EDGE_KEY_FILE" {
			return filepath.Join(dir, "missing.key")
		}
		return ""
	}
	if _, err := parseConfig([]string{"--state-dir", dir, "-conf", confPath}, envMissingFile, io.Discard); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("missing key file err = %v, want ErrInvalidConfig", err)
	}
	// Disabled mode without YAML also skips reading missing MOCHY_MODEL_EDGE_KEY_FILE.
	if got, err := parseConfig([]string{"--state-dir", dir}, envMissingFile, io.Discard); err != nil || got.ModelEdge != (filesapp.ModelEdgeConfig{}) {
		t.Fatalf("disabled mode with missing key file = (%+v, %v), want zero and nil err", got.ModelEdge, err)
	}

	// Invalid time bucket fails.
	if _, err := parseConfig([]string{"--state-dir", dir, "--model-edge-time-bucket=bogus"}, func(string) string { return "" }, io.Discard); err == nil {
		t.Fatal("invalid time bucket accepted")
	}
}

func TestParseConfigOTLP(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		wantOTLP *otlp.Config
		wantErr  error
	}{
		{
			name: "disabled by default",
			args: []string{"--state-dir", "/s"},
		},
		{
			name: "flag base endpoint appends v1/traces and defaults service",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "http://collector:4318"},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://collector:4318/v1/traces",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "flag endpoint already ending in v1/traces kept as-is",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "https://otlp.example.com/v1/traces"},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://otlp.example.com/v1/traces",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_ENDPOINT appends v1/traces to prefix path",
			args: []string{"--state-dir", "/s"},
			env:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "https://otlp.example.com/ingest/"},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://otlp.example.com/ingest/v1/traces",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT preserves custom path and beats base OTEL env",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/path",
				"OTEL_EXPORTER_OTLP_ENDPOINT":        "https://ignored.example.com:4318",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://traces.example.com/custom/path",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "MOCHY_OTLP_ENDPOINT beats OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"MOCHY_OTLP_ENDPOINT":                "https://mochy.example.com/base",
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/path",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://mochy.example.com/base/v1/traces",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "flag otlp-endpoint beats OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "https://flag.example.com/prefix"},
			env: map[string]string{
				"MOCHY_OTLP_ENDPOINT":                "https://mochy.example.com/base",
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/path",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://flag.example.com/prefix/v1/traces",
				ServiceName: "mochy-server",
			},
		},
		{
			name: "explicit empty flag disables OTLP even when env is set",
			args: []string{"--state-dir", "/s", "--otlp-endpoint="},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/path",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_HEADERS and OTEL_SERVICE_NAME",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:4318",
				"OTEL_EXPORTER_OTLP_HEADERS":  "Authorization=Bearer%20tok-1, x-tenant=acme+corp",
				"OTEL_SERVICE_NAME":           "mochy-prod",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"Authorization": "Bearer tok-1", "x-tenant": "acme+corp"},
				ServiceName: "mochy-prod",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_TRACES_HEADERS beats OTEL_EXPORTER_OTLP_HEADERS",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT":       "http://127.0.0.1:4318",
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "x-env=traces",
				"OTEL_EXPORTER_OTLP_HEADERS":        "x-env=base",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-env": "traces"},
				ServiceName: "mochy-server",
			},
		},
		{
			name: "MOCHY_OTLP_HEADERS and MOCHY_OTLP_SERVICE_NAME override OTEL vars",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"MOCHY_OTLP_ENDPOINT":               "http://127.0.0.1:4318",
				"MOCHY_OTLP_HEADERS":                "x-env=mochy",
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "x-env=traces",
				"MOCHY_OTLP_SERVICE_NAME":           "mochy-custom",
				"OTEL_SERVICE_NAME":                 "otel-custom",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-env": "mochy"},
				ServiceName: "mochy-custom",
			},
		},
		{
			name: "flags override OTLP headers and service name env vars",
			args: []string{
				"--state-dir", "/s",
				"--otlp-endpoint", "http://127.0.0.1:4318",
				"--otlp-headers", "x-flag=yes",
				"--otlp-service-name", "flag-svc",
			},
			env: map[string]string{
				"MOCHY_OTLP_HEADERS":      "x-env=no",
				"MOCHY_OTLP_SERVICE_NAME": "env-svc",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-flag": "yes"},
				ServiceName: "flag-svc",
			},
		},
		{
			name:    "credentials in flag endpoint rejected",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "http://user:pass@collector:4318"},
			wantErr: domain.ErrInvalidConfig,
		},
		{
			name:    "credentials in OTEL_EXPORTER_OTLP_TRACES_ENDPOINT rejected",
			args:    []string{"--state-dir", "/s"},
			env:     map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://user:pass@collector:4318/v1/traces"},
			wantErr: domain.ErrInvalidConfig,
		},
		{
			name:    "unsupported scheme rejected",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "grpc://collector:4317"},
			wantErr: domain.ErrInvalidConfig,
		},
		{
			name:    "malformed headers rejected",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "http://collector:4318", "--otlp-headers", "Authorization=Bearer ok,not-a-pair"},
			wantErr: domain.ErrInvalidConfig,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseConfig(tt.args, func(k string) string { return tt.env[k] }, io.Discard)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if !reflect.DeepEqual(got.OTLP, tt.wantOTLP) {
				t.Fatalf("OTLP = %+v, want %+v", got.OTLP, tt.wantOTLP)
			}
		})
	}

	t.Run("deploy.yaml env feeds OTLP and is overridden by process env and flags", func(t *testing.T) {
		deployPath := writeFile(t, `env:
  OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: http://file-otlp.example:4318/custom/traces
  OTEL_EXPORTER_OTLP_HEADERS: x-src=file
  OTEL_SERVICE_NAME: file-svc
`)
		// 1. deploy.yaml env applies when CLI flags and process env are unset.
		gotFile, err := parseConfig([]string{"--state-dir", "/s", "--deploy-config", deployPath}, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatalf("deploy.yaml env parseConfig: %v", err)
		}
		wantFile := &otlp.Config{
			Endpoint:    "http://file-otlp.example:4318/custom/traces",
			Headers:     map[string]string{"x-src": "file"},
			ServiceName: "file-svc",
		}
		if !reflect.DeepEqual(gotFile.OTLP, wantFile) {
			t.Fatalf("deploy.yaml OTLP = %+v, want %+v", gotFile.OTLP, wantFile)
		}

		// 2. Process env overrides deploy.yaml env.
		procEnv := map[string]string{
			"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://env-otlp.example:4318/v1/traces",
			"OTEL_EXPORTER_OTLP_HEADERS":         "x-src=env",
			"OTEL_SERVICE_NAME":                  "env-svc",
		}
		gotEnv, err := parseConfig([]string{"--state-dir", "/s", "--deploy-config", deployPath}, func(k string) string { return procEnv[k] }, io.Discard)
		if err != nil {
			t.Fatalf("process env parseConfig: %v", err)
		}
		wantEnv := &otlp.Config{
			Endpoint:    "http://env-otlp.example:4318/v1/traces",
			Headers:     map[string]string{"x-src": "env"},
			ServiceName: "env-svc",
		}
		if !reflect.DeepEqual(gotEnv.OTLP, wantEnv) {
			t.Fatalf("process env OTLP = %+v, want %+v", gotEnv.OTLP, wantEnv)
		}

		// 3. CLI flags override both process env and deploy.yaml env.
		gotFlag, err := parseConfig([]string{
			"--state-dir", "/s",
			"--deploy-config", deployPath,
			"--otlp-endpoint", "http://flag-otlp.example:4318",
			"--otlp-headers", "x-src=flag",
			"--otlp-service-name", "flag-svc",
		}, func(k string) string { return procEnv[k] }, io.Discard)
		if err != nil {
			t.Fatalf("flag override parseConfig: %v", err)
		}
		wantFlag := &otlp.Config{
			Endpoint:    "http://flag-otlp.example:4318/v1/traces",
			Headers:     map[string]string{"x-src": "flag"},
			ServiceName: "flag-svc",
		}
		if !reflect.DeepEqual(gotFlag.OTLP, wantFlag) {
			t.Fatalf("flag OTLP = %+v, want %+v", gotFlag.OTLP, wantFlag)
		}
	})
}
