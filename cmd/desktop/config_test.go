//go:build darwin || linux || windows

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/obs/otlp"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
)

func TestParseConfig(t *testing.T) {
	def := domain.DesktopTimings()
	short := domain.Timings{LivenessTTL: 3 * time.Second, DrainGrace: 4 * time.Second, DrainProbeDelay: 0}
	tests := []struct {
		name      string
		args      []string
		env       map[string]string
		want      config
		titlesOff bool
		wantErr   error
		anyErr    bool
	}{
		{name: "flags", args: []string{"--state-dir", "/s", "--listen", "127.0.0.1:9"},
			want: config{StateDir: "/s", Listen: "127.0.0.1:9", Timings: def}},
		{name: "state dir env", env: map[string]string{"MOCHY_STATE_DIR": "/e"},
			want: config{StateDir: "/e", Listen: "", Timings: def}},
		{name: "timing flags", args: []string{"--state-dir", "/s", "--lease-ttl=3s", "--drain-grace=4s", "--drain-probe-delay=0s"},
			want: config{StateDir: "/s", Listen: "", Timings: short}},
		{name: "timing env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_LEASE_TTL": "3s",
			"MOCHY_DRAIN_GRACE": "4s", "MOCHY_DRAIN_PROBE_DELAY": "0s"},
			want: config{StateDir: "/s", Listen: "", Timings: short}},
		{name: "timing flag overrides env", args: []string{"--state-dir", "/s", "--drain-grace=10s"},
			env: map[string]string{"MOCHY_DRAIN_GRACE": "9s"},
			want: config{StateDir: "/s", Listen: "",
				Timings: domain.Timings{LivenessTTL: def.LivenessTTL, DrainGrace: 10 * time.Second, DrainProbeDelay: def.DrainProbeDelay}}},
		{name: "probe delay given", args: []string{"--state-dir", "/s", "--drain-probe-delay=2s"},
			want: config{StateDir: "/s", Timings: domain.Timings{LivenessTTL: def.LivenessTTL, DrainGrace: def.DrainGrace, DrainProbeDelay: 2 * time.Second}}},
		{name: "probe delay env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_DRAIN_PROBE_DELAY": "3s"},
			want: config{StateDir: "/s", Timings: domain.Timings{LivenessTTL: def.LivenessTTL, DrainGrace: def.DrainGrace, DrainProbeDelay: 3 * time.Second}}},
		{name: "launch token env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_LAUNCH_TOKEN": "tok"},
			want: config{StateDir: "/s", Listen: "", Timings: def, LaunchToken: "tok"}},
		{name: "bad duration env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_LEASE_TTL": "later"}, anyErr: true},
		{name: "probe delay not below grace", args: []string{"--state-dir", "/s", "--drain-probe-delay=30s"},
			wantErr: domain.ErrInvalidConfig},
		{name: "lease ttl below minimum", args: []string{"--state-dir", "/s", "--lease-ttl=1ms"},
			wantErr: domain.ErrInvalidConfig},
		{name: "headless", args: []string{"--state-dir", "/s", "--headless"},
			want: config{StateDir: "/s", Timings: def, Headless: true}},
		{name: "memories dir env", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_MEMORIES_DIR": "/m"},
			want: config{StateDir: "/s", Timings: def, MemoriesDir: "/m"}},
		{name: "memories dir flag overrides env", args: []string{"--state-dir", "/s", "--memories-dir", "/m2"},
			env:  map[string]string{"MOCHY_MEMORIES_DIR": "/m1"},
			want: config{StateDir: "/s", Timings: def, MemoriesDir: "/m2"}},
		{name: "title summary env off", env: map[string]string{"MOCHY_STATE_DIR": "/s", "MOCHY_TITLE_SUMMARY": "off"},
			want: config{StateDir: "/s", Timings: def}, titlesOff: true},
		{name: "title summary flag overrides env", args: []string{"--state-dir", "/s", "--title-summary=on"},
			env:  map[string]string{"MOCHY_TITLE_SUMMARY": "off"},
			want: config{StateDir: "/s", Timings: def}},
		{name: "title summary invalid rejected", args: []string{"--state-dir", "/s", "--title-summary=maybe"},
			wantErr: domain.ErrInvalidConfig},
		{name: "pprof flag loopback", args: []string{"--state-dir", "/s", "--pprof-addr", "127.0.0.1:6060"},
			want: config{StateDir: "/s", Timings: def, PprofAddr: "127.0.0.1:6060"}},
		{name: "pprof env localhost", env: map[string]string{"MOCHY_STATE_DIR": "/s", PprofAddrEnv: "localhost:6060"},
			want: config{StateDir: "/s", Timings: def, PprofAddr: "localhost:6060"}},
		{name: "pprof non-loopback rejected", args: []string{"--state-dir", "/s", "--pprof-addr", "0.0.0.0:6060"},
			wantErr: obspprof.ErrNotLoopback},
		{name: "pprof all interfaces rejected", args: []string{"--state-dir", "/s", "--pprof-addr", ":6060"},
			wantErr: obspprof.ErrNotLoopback},
		{name: "metrics addr flag", args: []string{"--state-dir", "/s", "--metrics-addr", "127.0.0.1:9090"},
			want: config{StateDir: "/s", Timings: def, MetricsAddr: "127.0.0.1:9090"}},
		{name: "metrics addr env", env: map[string]string{"MOCHY_STATE_DIR": "/s", MetricsAddrEnv: "127.0.0.1:9091"},
			want: config{StateDir: "/s", Timings: def, MetricsAddr: "127.0.0.1:9091"}},
		{name: "log flags", args: []string{"--state-dir", "/s", "--log-level", "debug", "--log-format", "json"},
			want: config{StateDir: "/s", Timings: def, LogLevel: "debug", LogFormat: "json"}},
		{name: "log env", env: map[string]string{"MOCHY_STATE_DIR": "/s", LogLevelEnv: "warn", LogFormatEnv: "json"},
			want: config{StateDir: "/s", Timings: def, LogLevel: "warn", LogFormat: "json"}},
		{name: "log flag overrides env", args: []string{"--state-dir", "/s", "--log-level", "error", "--log-format", "text"},
			env:  map[string]string{LogLevelEnv: "debug", LogFormatEnv: "json"},
			want: config{StateDir: "/s", Timings: def, LogLevel: "error", LogFormat: "text"}},
		{name: "invalid log level rejected", args: []string{"--state-dir", "/s", "--log-level", "trace"},
			wantErr: domain.ErrInvalidConfig},
		{name: "invalid log format rejected", args: []string{"--state-dir", "/s", "--log-format", "xml"},
			wantErr: domain.ErrInvalidConfig},
		{name: "mode flag web", args: []string{"--state-dir", "/s", "--mode", "web"},
			want: config{StateDir: "/s", Timings: def, Mode: "web"}},
		{name: "mode flag local", args: []string{"--state-dir", "/s", "--mode", "local"},
			want: config{StateDir: "/s", Timings: def, Mode: "local"}},
		{name: "mode env", env: map[string]string{"MOCHY_STATE_DIR": "/s", ModeEnv: "web"},
			want: config{StateDir: "/s", Timings: def, Mode: "web"}},
		{name: "mode flag overrides env", args: []string{"--state-dir", "/s", "--mode", "local"},
			env:  map[string]string{ModeEnv: "web"},
			want: config{StateDir: "/s", Timings: def, Mode: "local"}},
		{name: "invalid mode rejected", args: []string{"--state-dir", "/s", "--mode", "hybrid"},
			wantErr: domain.ErrInvalidConfig},
		{name: "web url normalized from flag", args: []string{"--state-dir", "/s", "--web-url", "https://mochy.example.com/api/"},
			want: config{StateDir: "/s", Timings: def, WebURL: "https://mochy.example.com"}},
		{name: "web url loopback http allowed", env: map[string]string{"MOCHY_STATE_DIR": "/s", WebURLEnv: "http://127.0.0.1:8080/"},
			want: config{StateDir: "/s", Timings: def, WebURL: "http://127.0.0.1:8080"}},
		{name: "web url non-loopback http rejected", args: []string{"--state-dir", "/s", "--web-url", "http://example.com"},
			wantErr: domain.ErrInvalidConfig},
		{name: "web url with query rejected", args: []string{"--state-dir", "/s", "--web-url", "https://example.com?a=1"},
			wantErr: domain.ErrInvalidConfig},
		{name: "positional argument", args: []string{"--state-dir", "/s", "extra"}, anyErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseConfig(tt.args, func(k string) string { return tt.env[k] }, io.Discard)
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
			if !tt.titlesOff {
				tt.want.Titles = titlesdomain.DefaultConfig()
			}
			if tt.want.LogLevel == "" {
				tt.want.LogLevel = "info"
			}
			if tt.want.LogFormat == "" {
				tt.want.LogFormat = "text"
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// The desktop boots with the configured timings in its plan.
func TestNewDesktopCarriesTimings(t *testing.T) {
	tm := domain.Timings{LivenessTTL: 2 * time.Second, DrainGrace: 3 * time.Second, DrainProbeDelay: time.Second}
	d, err := newDesktop(config{StateDir: t.TempDir(), Listen: "127.0.0.1:0", Timings: tm}, procEnv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.in.Cfg.Timings != tm {
		t.Fatalf("boot timings = %+v, want %+v", d.in.Cfg.Timings, tm)
	}
}

func TestNewDesktopCarriesMetricsAddr(t *testing.T) {
	d, err := newDesktop(config{
		StateDir:    t.TempDir(),
		Listen:      "127.0.0.1:0",
		MetricsAddr: "127.0.0.1:9090",
		Timings:     domain.DesktopTimings(),
	}, procEnv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.in.Cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Fatalf("boot MetricsAddr = %q, want 127.0.0.1:9090", d.in.Cfg.MetricsAddr)
	}
}

// MOCHY_LAUNCH_TOKEN replaces the random launch token; a short one is refused.
func TestNewDesktopLaunchToken(t *testing.T) {
	given := strings.Repeat("t", local.MinTokenLen)
	tests := []struct {
		name, tok string
		wantErr   error
	}{
		{"random when unset", "", nil},
		{"given", given, nil},
		{"too short", "short", local.ErrWeakToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config{StateDir: t.TempDir(), Listen: "127.0.0.1:0", Timings: domain.DefaultTimings(), LaunchToken: tt.tok}
			d, err := newDesktop(cfg, procEnv, nil, nil)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("newDesktop = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			got := d.in.LaunchToken.Reveal()
			if got == "" || (tt.tok != "" && got != tt.tok) {
				t.Fatalf("launch token = %q, want %q", got, tt.tok)
			}
		})
	}
}

func TestDefaultStateDirLeavesTheClientsDirectory(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Skip("no user config dir:", err)
	}
	none := func(string) string { return "" }
	if got, want := defaultStateDir(none), filepath.Join(base, "mochy", "desktop"); got != want {
		t.Fatalf("default state dir %q, want %q", got, want)
	}
	env := func(k string) string {
		if k == StateDirEnv {
			return "/x/state"
		}
		return ""
	}
	if got := defaultStateDir(env); got != "/x/state" {
		t.Fatalf("with %s set: %q", StateDirEnv, got)
	}
}

func TestFilterPlatformArgsStripsWindowsEmbedding(t *testing.T) {
	args := []string{"-Embedding", "--state-dir", "/s", "/embedding", "--headless"}
	gotWin := filterPlatformArgs(args, "windows")
	if len(gotWin) != 3 || gotWin[0] != "--state-dir" || gotWin[1] != "/s" || gotWin[2] != "--headless" {
		t.Fatalf("windows filterPlatformArgs = %v, want [--state-dir /s --headless]", gotWin)
	}
	gotMac := filterPlatformArgs(args, "darwin")
	if len(gotMac) != len(args) {
		t.Fatalf("darwin filterPlatformArgs = %v, want unchanged %v", gotMac, args)
	}
}

func TestParseConfigOTLP(t *testing.T) {
	const secret = "desktop-otlp-secret-never-leak"
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		wantOTLP *otlp.Config
		wantErr  error
		anyErr   bool
		wantMsg  string
	}{
		{
			name: "disabled by default",
			args: []string{"--state-dir", "/s"},
		},
		{
			name: "flag base endpoint defaults service to mochy-desktop",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "http://127.0.0.1:4318"},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_ENDPOINT appends v1/traces",
			args: []string{"--state-dir", "/s"},
			env:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "https://otlp.example.com/collector"},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://otlp.example.com/collector/v1/traces",
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT preserves custom path and beats base OTEL env",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/ingest",
				"OTEL_EXPORTER_OTLP_ENDPOINT":        "https://ignored.example.com:4318",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://traces.example.com/custom/ingest",
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "MOCHY_OTLP_ENDPOINT beats OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				OTLPEndpointEnv:                      "https://mochy.example.com/base",
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/ingest",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://mochy.example.com/base/v1/traces",
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "flag beats MOCHY and OTEL endpoint env vars",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "https://flag.example.com/v1/traces"},
			env: map[string]string{
				OTLPEndpointEnv:                      "https://mochy.example.com/base",
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example.com/custom/ingest",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "https://flag.example.com/v1/traces",
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "explicit empty flag disables OTLP despite env",
			args: []string{"--state-dir", "/s", "--otlp-endpoint="},
			env:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:4318"},
		},
		{
			name: "OTEL headers and service name",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:4318",
				"OTEL_EXPORTER_OTLP_HEADERS":  "Authorization=Bearer%20tok-1, x-team=core",
				"OTEL_SERVICE_NAME":           "desktop-custom",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"Authorization": "Bearer tok-1", "x-team": "core"},
				ServiceName: "desktop-custom",
			},
		},
		{
			name: "traces headers beat base headers and MOCHY overrides OTEL",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				OTLPEndpointEnv:                     "http://127.0.0.1:4318",
				OTLPHeadersEnv:                      "x-src=mochy",
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "x-src=traces",
				"OTEL_EXPORTER_OTLP_HEADERS":        "x-src=base",
				OTLPServiceNameEnv:                  "mochy-desk",
				"OTEL_SERVICE_NAME":                 "otel-desk",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-src": "mochy"},
				ServiceName: "mochy-desk",
			},
		},
		{
			name: "OTEL traces headers beat OTEL base headers",
			args: []string{"--state-dir", "/s"},
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT":       "http://127.0.0.1:4318",
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "x-src=traces",
				"OTEL_EXPORTER_OTLP_HEADERS":        "x-src=base",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-src": "traces"},
				ServiceName: "mochy-desktop",
			},
		},
		{
			name: "flags override headers and service name env",
			args: []string{"--state-dir", "/s", "--otlp-endpoint", "http://127.0.0.1:4318", "--otlp-headers", "x-src=flag", "--otlp-service-name", "flag-desk"},
			env: map[string]string{
				OTLPHeadersEnv:     "x-src=env",
				OTLPServiceNameEnv: "env-desk",
			},
			wantOTLP: &otlp.Config{
				Endpoint:    "http://127.0.0.1:4318/v1/traces",
				Headers:     map[string]string{"x-src": "flag"},
				ServiceName: "flag-desk",
			},
		},
		{
			name:    "credential-bearing endpoint rejected without leak",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "http://u:" + secret + "@collector:4318"},
			wantErr: domain.ErrInvalidConfig,
			wantMsg: "otlp endpoint must not contain credentials",
		},
		{
			name:    "unsupported scheme rejected",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "grpc://collector:4317"},
			wantErr: domain.ErrInvalidConfig,
			wantMsg: "endpoint scheme must be http or https",
		},
		{
			name:    "malformed headers rejected without leak",
			args:    []string{"--state-dir", "/s", "--otlp-endpoint", "http://127.0.0.1:4318", "--otlp-headers", "Authorization=Bearer " + secret + ",badpair"},
			wantErr: domain.ErrInvalidConfig,
			wantMsg: "invalid header entry",
		},
		{
			name:   "unknown flag does not leak OTLP header env in usage",
			args:   []string{"--state-dir", "/s", "--unknown-flag"},
			env:    map[string]string{OTLPHeadersEnv: "Authorization=Bearer " + secret},
			anyErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			got, err := parseConfig(tt.args, func(k string) string { return tt.env[k] }, &stderr)
			if tt.wantErr != nil || tt.anyErr {
				if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if tt.anyErr && err == nil {
					t.Fatalf("err = nil, want an error")
				}
				if tt.wantMsg != "" && !strings.Contains(err.Error(), tt.wantMsg) {
					t.Fatalf("err = %v, want substring %q", err, tt.wantMsg)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaked secret: %v", err)
				}
				if strings.Contains(stderr.String(), secret) {
					t.Errorf("stderr leaked secret: %s", stderr.String())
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
}
