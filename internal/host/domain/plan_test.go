package domain

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestPlanFormAndDSN(t *testing.T) {
	base := RawConfig{BlobDir: "/var/blob", Listen: "127.0.0.1:8080", Timings: DefaultTimings()}
	with := func(f Form, dsn string) RawConfig { c := base; c.Form, c.DSN = f, dsn; return c }
	tests := []struct {
		name    string
		bin     Binary
		cfg     RawConfig
		wantErr error
		engine  EngineKind
		hints   HintTransport
	}{
		{"desktop sqlite", BinaryDesktop, with(FormDesktop, "sqlite:///s/db"), nil, EngineSQLite, HintInproc},
		{"desktop empty form", BinaryDesktop, with("", "sqlite:/s/db"), nil, EngineSQLite, HintInproc},
		{"desktop pg", BinaryDesktop, with(FormDesktop, "postgres://h/db"), ErrFormEngineMismatch, "", ""},
		{"single sqlite", BinaryServer, with(FormSingle, "sqlite:///s/db"), nil, EngineSQLite, HintInproc},
		{"single postgres", BinaryServer, with(FormSingle, "postgres://h/db"), nil, EnginePG, HintPGNotify},
		{"single postgresql upper", BinaryServer, with(FormSingle, "PostgreSQL://h/db"), nil, EnginePG, HintPGNotify},
		{"server desktop form", BinaryServer, with(FormDesktop, "sqlite:/s/db"), ErrFormNotInBinary, "", ""},
		{"desktop single form", BinaryDesktop, with(FormSingle, "sqlite:/s/db"), ErrFormNotInBinary, "", ""},
		{"server empty form", BinaryServer, with("", "sqlite:/s/db"), ErrFormNotInBinary, "", ""},
		{"desktop cloud form", BinaryDesktop, with(FormCloud, "postgres://h/db"), ErrFormNotInBinary, "", ""},
		{"unknown scheme", BinaryServer, with(FormSingle, "mysql://h/db"), ErrUnknownDSNScheme, "", ""},
		{"no scheme", BinaryServer, with(FormSingle, "/s/db"), ErrUnknownDSNScheme, "", ""},
		{"empty dsn", BinaryServer, with(FormSingle, ""), ErrMissingConfig, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Plan(tt.bin, tt.cfg)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if p.Built() {
					t.Fatal("failed Plan returned a built plan")
				}
				return
			}
			if !p.Built() || p.Engine != tt.engine || p.Hints != tt.hints {
				t.Fatalf("plan = %+v, want engine %s hints %s", p, tt.engine, tt.hints)
			}
			if p.Blob != BlobLocalFS || p.Identity != IdentityLocal || p.Listen != ListenLoopback {
				t.Fatalf("axes = %+v", p)
			}
			if !p.SingleProcess || p.Egress.BlockPrivateNetworks {
				t.Fatalf("single process %v, egress %+v", p.SingleProcess, p.Egress)
			}
			if p.Cfg.DSN != tt.cfg.DSN {
				t.Fatalf("plan cfg dsn = %q", p.Cfg.DSN)
			}
		})
	}
}

func TestPlanBlobAndListen(t *testing.T) {
	tests := []struct {
		name    string
		blobDir string
		listen  string
		wantErr error
	}{
		{"ipv4 loopback", "/b", "127.0.0.1:0", nil},
		{"ipv6 loopback", "/b", "[::1]:9000", nil},
		{"localhost", "/b", "localhost:9000", nil},
		{"any address", "/b", "0.0.0.0:9000", ErrAxisProviderNotAllowed},
		{"empty host", "/b", ":9000", ErrAxisProviderNotAllowed},
		{"lan address", "/b", "192.168.1.5:9000", ErrAxisProviderNotAllowed},
		{"no port", "/b", "127.0.0.1", ErrMissingConfig},
		{"empty listen", "/b", "", ErrMissingConfig},
		{"empty blob dir", "", "127.0.0.1:0", ErrMissingConfig},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: tt.blobDir, Listen: tt.listen,
				Timings: DefaultTimings()}
			_, err := Plan(BinaryServer, cfg)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestParseEngine(t *testing.T) {
	tests := []struct {
		dsn     string
		want    EngineKind
		wantErr error
	}{
		{"sqlite:///a/b.db", EngineSQLite, nil},
		{"sqlite:a.db", EngineSQLite, nil},
		{"postgres://u@h/d", EnginePG, nil},
		{"postgresql://u@h/d", EnginePG, nil},
		{"mysql://h", "", ErrUnknownDSNScheme},
		{"", "", ErrUnknownDSNScheme},
	}
	for _, tt := range tests {
		got, err := ParseEngine(tt.dsn)
		if got != tt.want || !errors.Is(err, tt.wantErr) {
			t.Errorf("ParseEngine(%q) = %q, %v; want %q, %v", tt.dsn, got, err, tt.want, tt.wantErr)
		}
	}
}

// The store gets the configured liveness TTL in its DSN (D-r2-12); a DSN
// that sets its own keeps it.
func TestStoreDSN(t *testing.T) {
	tm := DefaultTimings()
	tm.LivenessTTL = 3e9
	tests := []struct{ dsn, want string }{
		{"sqlite:/s/db", "sqlite:/s/db?liveness_ttl=3s"},
		{"postgres://u@h/db?sslmode=disable", "postgres://u@h/db?sslmode=disable&liveness_ttl=3s"},
		{"postgres://u@h/db?liveness_ttl=9s", "postgres://u@h/db?liveness_ttl=9s"},
	}
	for _, tt := range tests {
		p := DeploymentPlan{Cfg: RawConfig{DSN: tt.dsn, Timings: tm}}
		if got := p.StoreDSN(); got != tt.want {
			t.Errorf("StoreDSN(%q) = %q, want %q", tt.dsn, got, tt.want)
		}
	}
	if def := DefaultTimings().LivenessTTL; def.String() != "45s" {
		t.Errorf("default liveness TTL %v, want the old 45s lease", def)
	}
}

// TestPlanStreamFlush: a run stream is written only at its cuts where the
// store admits one process (SQLite's state-directory lock), and every
// period on PG, where nothing keeps a second process off the same
// database, so its readers see the text as they do today.
func TestPlanStreamFlush(t *testing.T) {
	base := RawConfig{BlobDir: "/var/blob", Listen: "127.0.0.1:8080", Timings: DefaultTimings()}
	for _, tc := range []struct {
		bin  Binary
		form Form
		dsn  string
		want StreamFlush
	}{
		{BinaryDesktop, FormDesktop, "sqlite:/s/db", FlushAtCut},
		{BinaryServer, FormSingle, "sqlite:/s/db", FlushAtCut},
		{BinaryServer, FormSingle, "postgres://h/db", FlushPeriodic},
	} {
		c := base
		c.Form, c.DSN = tc.form, tc.dsn
		p, err := Plan(tc.bin, c)
		if err != nil {
			t.Fatal(err)
		}
		if p.Flush != tc.want {
			t.Errorf("%s %s: flush %q, want %q", tc.form, tc.dsn, p.Flush, tc.want)
		}
	}
}

// TestPlanBlobProvider: an s3:// blob URL picks blob/s3 on single, which
// then needs no blob dir and admits more than one process; desktop keeps
// localfs. The file limits default to the old storage defaults.
func TestPlanBlobProvider(t *testing.T) {
	tests := []struct {
		name    string
		bin     Binary
		cfg     RawConfig
		wantErr error
		blob    BlobKind
		single  bool
	}{
		{"single localfs", BinaryServer, RawConfig{Form: FormSingle, DSN: "postgres://h/db", BlobDir: "/b"}, nil, BlobLocalFS, true},
		{"single s3 on pg", BinaryServer, RawConfig{Form: FormSingle, DSN: "postgres://h/db", BlobURL: "s3://bkt?region=r"}, nil, BlobS3, false},
		{"single s3 on sqlite", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobURL: "s3://bkt"}, nil, BlobS3, true},
		{"s3 ignores the blob dir", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", BlobURL: "s3://bkt"}, nil, BlobS3, true},
		{"desktop refuses s3", BinaryDesktop, RawConfig{DSN: "sqlite:/s/db", BlobURL: "s3://bkt"}, ErrAxisProviderNotAllowed, "", false},
		{"other blob URL scheme", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobURL: "file:///b"}, ErrInvalidConfig, "", false},
		{"localfs with a public origin", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", PresignPublicOrigin: "https://files.example.com"}, ErrInvalidConfig, "", false},
		{"negative file size", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", MaxFileSize: -1}, ErrInvalidConfig, "", false},
		{"negative presign expiry", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", PresignExpiry: -time.Second}, ErrInvalidConfig, "", false},
		{"presign expiry past the signing limit", BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", PresignExpiry: 7*24*time.Hour + time.Second}, ErrInvalidConfig, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.Listen, tt.cfg.Timings = "127.0.0.1:0", DefaultTimings()
			p, err := Plan(tt.bin, tt.cfg)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if p.Blob != tt.blob || p.SingleProcess != tt.single {
				t.Fatalf("blob %s single %v, want %s %v", p.Blob, p.SingleProcess, tt.blob, tt.single)
			}
			if p.Cfg.MaxFileSize != DefaultMaxFileSize || p.Cfg.PresignExpiry != DefaultPresignExpiry {
				t.Fatalf("limits %d %v, want the defaults", p.Cfg.MaxFileSize, p.Cfg.PresignExpiry)
			}
		})
	}
	p, err := Plan(BinaryServer, RawConfig{Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
		Timings: DefaultTimings(), MaxFileSize: 1 << 10, PresignExpiry: time.Minute})
	if err != nil || p.Cfg.MaxFileSize != 1<<10 || p.Cfg.PresignExpiry != time.Minute {
		t.Fatalf("configured limits: %+v, %v", p.Cfg, err)
	}
}

// Only S3 can declare signed URLs reachable, directly or via a proxy, and
// capabilities derive the exact public origin clients will reach.
func TestBlobPublicURL(t *testing.T) {
	for _, tt := range []struct {
		name       string
		cfg        RawConfig
		optOrigin  string
		wantPublic bool
		wantOrigin string
	}{
		{
			name:       "localfs ignores supplied origin",
			cfg:        RawConfig{BlobDir: "/b", PresignEndpoint: "https://ignored.example.com"},
			optOrigin:  "https://ignored.example.com",
			wantPublic: false,
			wantOrigin: "",
		},
		{
			name:       "s3 without presign suppresses origin",
			cfg:        RawConfig{BlobURL: "s3://bkt"},
			optOrigin:  "https://ignored.example.com",
			wantPublic: false,
			wantOrigin: "",
		},
		{
			name:       "s3 with presign endpoint passes through store origin",
			cfg:        RawConfig{BlobURL: "s3://bkt", PresignEndpoint: "https://s3.example.com"},
			optOrigin:  "https://bkt.s3.example.com",
			wantPublic: true,
			wantOrigin: "https://bkt.s3.example.com",
		},
		{
			name:       "s3 with presign public origin passes through store origin",
			cfg:        RawConfig{BlobURL: "s3://bkt", PresignPublicOrigin: "https://files.example.com:8443/"},
			optOrigin:  "https://files.example.com:8443",
			wantPublic: true,
			wantOrigin: "https://files.example.com:8443",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.Form, tt.cfg.DSN, tt.cfg.Listen, tt.cfg.Timings = FormSingle, "sqlite:/s/db", "127.0.0.1:0", DefaultTimings()
			p, err := Plan(BinaryServer, tt.cfg)
			if err != nil {
				t.Fatal(err)
			}
			caps := DeriveCapabilities(p, Optional{BlobPublicOrigin: tt.optOrigin})
			if caps.BlobPublicURL != tt.wantPublic {
				t.Fatalf("BlobPublicURL = %v, want %v", caps.BlobPublicURL, tt.wantPublic)
			}
			if caps.BlobPublicOrigin != tt.wantOrigin {
				t.Fatalf("BlobPublicOrigin = %q, want %q", caps.BlobPublicOrigin, tt.wantOrigin)
			}
		})
	}
}

// TestPlanIdentity: the identity axis is local unless set; single may take
// oidc (the old auth.enabled), desktop only local.
func TestPlanIdentity(t *testing.T) {
	for _, tt := range []struct {
		name    string
		bin     Binary
		form    Form
		id      IdentityKind
		want    IdentityKind
		wantErr error
	}{
		{"single default", BinaryServer, FormSingle, "", IdentityLocal, nil},
		{"single local", BinaryServer, FormSingle, IdentityLocal, IdentityLocal, nil},
		{"single builtin", BinaryServer, FormSingle, IdentityBuiltin, IdentityBuiltin, nil},
		{"single oidc", BinaryServer, FormSingle, IdentityOIDC, IdentityOIDC, nil},
		{"desktop default", BinaryDesktop, FormDesktop, "", IdentityLocal, nil},
		{"desktop builtin", BinaryDesktop, FormDesktop, IdentityBuiltin, "", ErrAxisProviderNotAllowed},
		{"desktop oidc", BinaryDesktop, FormDesktop, IdentityOIDC, "", ErrAxisProviderNotAllowed},
		{"single unknown", BinaryServer, FormSingle, "ldap", "", ErrAxisProviderNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := RawConfig{Form: tt.form, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
				Identity: tt.id, Timings: DefaultTimings()}
			p, err := Plan(tt.bin, cfg)
			if !errors.Is(err, tt.wantErr) || err == nil && p.Identity != tt.want {
				t.Fatalf("Plan = %q, %v; want %q, %v", p.Identity, err, tt.want, tt.wantErr)
			}
			if err == nil && DeriveCapabilities(p, Optional{}).Identity != string(tt.want) {
				t.Fatal("capabilities do not report the plan's identity")
			}
		})
	}
}

// A local memory directory holds one user's memory, so only the local
// identity may have one; without it any identity plans.
func TestPlanMemoryDir(t *testing.T) {
	for _, tt := range []struct {
		name, dir string
		bin       Binary
		form      Form
		id        IdentityKind
		wantErr   error
	}{
		{"desktop", "/m", BinaryDesktop, FormDesktop, "", nil},
		{"single local", "/m", BinaryServer, FormSingle, IdentityLocal, nil},
		{"single oidc", "/m", BinaryServer, FormSingle, IdentityOIDC, ErrAxisProviderNotAllowed},
		{"single oidc without", "", BinaryServer, FormSingle, IdentityOIDC, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := RawConfig{Form: tt.form, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
				Identity: tt.id, MemoryDir: tt.dir, Timings: DefaultTimings()}
			p, err := Plan(tt.bin, cfg)
			if !errors.Is(err, tt.wantErr) || err == nil && p.Cfg.MemoryDir != tt.dir {
				t.Fatalf("Plan = %q, %v; want dir %q, %v", p.Cfg.MemoryDir, err, tt.dir, tt.wantErr)
			}
		})
	}
}

// TestPlanSandbox: single may run its environments in Docker; desktop has
// no sandbox, and an unknown provider is refused.
func TestPlanSandbox(t *testing.T) {
	for _, tt := range []struct {
		name    string
		bin     Binary
		form    Form
		sandbox SandboxProviderID
		wantErr error
	}{
		{"single none", BinaryServer, FormSingle, "", nil},
		{"single docker", BinaryServer, FormSingle, SandboxDocker, nil},
		{"single e2b", BinaryServer, FormSingle, SandboxE2B, nil},
		{"desktop none", BinaryDesktop, FormDesktop, "", nil},
		{"desktop docker", BinaryDesktop, FormDesktop, SandboxDocker, ErrAxisProviderNotAllowed},
		{"desktop e2b", BinaryDesktop, FormDesktop, SandboxE2B, ErrAxisProviderNotAllowed},
		{"single unknown", BinaryServer, FormSingle, "vm", ErrAxisProviderNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := RawConfig{Form: tt.form, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
				Sandbox: tt.sandbox, Timings: DefaultTimings()}
			p, err := Plan(tt.bin, cfg)
			if !errors.Is(err, tt.wantErr) || err == nil && p.Sandbox != tt.sandbox {
				t.Fatalf("Plan = %q, %v; want %q, %v", p.Sandbox, err, tt.sandbox, tt.wantErr)
			}
		})
	}
}

// TestPlanHints: the hint transport is the engine's own unless a hint bus
// URL names Redis; Redis is allowed only where another process can open
// the store, single on PG, and never on SQLite or desktop.
func TestPlanHints(t *testing.T) {
	for _, tt := range []struct {
		name    string
		bin     Binary
		form    Form
		dsn     string
		url     string
		want    HintTransport
		wantErr error
	}{
		{"single sqlite default", BinaryServer, FormSingle, "sqlite:/s/db", "", HintInproc, nil},
		{"single pg default", BinaryServer, FormSingle, "postgres://h/db", "", HintPGNotify, nil},
		{"desktop default", BinaryDesktop, FormDesktop, "sqlite:/s/db", "", HintInproc, nil},
		{"single pg redis", BinaryServer, FormSingle, "postgres://h/db", "redis://r:6379/0", HintRedis, nil},
		{"single pg rediss", BinaryServer, FormSingle, "postgres://h/db", "rediss://u:p@r:6380", HintRedis, nil},
		{"single pg scheme case", BinaryServer, FormSingle, "postgres://h/db", "REDIS://r", HintRedis, nil},
		{"single sqlite redis", BinaryServer, FormSingle, "sqlite:/s/db", "redis://r", "", ErrAxisProviderNotAllowed},
		{"desktop redis", BinaryDesktop, FormDesktop, "sqlite:/s/db", "redis://r", "", ErrAxisProviderNotAllowed},
		{"other scheme", BinaryServer, FormSingle, "postgres://h/db", "nats://r", "", ErrInvalidConfig},
		{"no scheme", BinaryServer, FormSingle, "postgres://h/db", "r:6379", "", ErrInvalidConfig},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := RawConfig{Form: tt.form, DSN: tt.dsn, BlobDir: "/b", Listen: "127.0.0.1:0",
				HintBusURL: tt.url, Timings: DefaultTimings()}
			p, err := Plan(tt.bin, cfg)
			if !errors.Is(err, tt.wantErr) || err == nil && p.Hints != tt.want {
				t.Fatalf("Plan = %q, %v; want %q, %v", p.Hints, err, tt.want, tt.wantErr)
			}
			if err == nil && p.Hints.Builtin() != (tt.url == "") {
				t.Fatalf("%s builtin = %v", p.Hints, p.Hints.Builtin())
			}
		})
	}
}

// TestPlanCloud: the cloud form is the multi-process server: PostgreSQL,
// S3 and OIDC only, any listen address, private networks blocked for
// model requests, and no root key kept in a state dir. Its recordings may
// stay in a localfs root, whose lock admits one process.
func TestPlanCloud(t *testing.T) {
	ok := RawConfig{Form: FormCloud, DSN: "postgres://h/db", BlobURL: "s3://bkt", Identity: IdentityOIDC,
		Listen: "0.0.0.0:52538", Timings: DefaultTimings()}
	edit := func(f func(*RawConfig)) RawConfig { c := ok; f(&c); return c }
	for _, tt := range []struct {
		name    string
		cfg     RawConfig
		wantErr error
	}{
		{"pg s3 oidc on any address", ok, nil},
		{"loopback still allowed", edit(func(c *RawConfig) { c.Listen = "127.0.0.1:0" }), nil},
		{"docker sandbox", edit(func(c *RawConfig) { c.Sandbox = SandboxDocker }), nil},
		{"e2b sandbox", edit(func(c *RawConfig) { c.Sandbox = SandboxE2B }), nil},
		{"redis hint bus", edit(func(c *RawConfig) { c.HintBusURL = "redis://r:6379" }), nil},
		{"sqlite", edit(func(c *RawConfig) { c.DSN = "sqlite:/s/db" }), ErrFormEngineMismatch},
		{"localfs blobs", edit(func(c *RawConfig) { c.BlobURL, c.BlobDir = "", "/b" }), ErrAxisProviderNotAllowed},
		{"local identity", edit(func(c *RawConfig) { c.Identity = "" }), ErrAxisProviderNotAllowed},
		{"builtin identity", edit(func(c *RawConfig) { c.Identity = IdentityBuiltin }), ErrAxisProviderNotAllowed},
		{"no port", edit(func(c *RawConfig) { c.Listen = "0.0.0.0" }), ErrMissingConfig},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Plan(BinaryServer, tt.cfg)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if p.Engine != EnginePG || p.Blob != BlobS3 || p.Identity != IdentityOIDC || p.Listen != ListenAny {
				t.Fatalf("axes = %+v", p)
			}
			if !p.Egress.BlockPrivateNetworks || p.SingleProcess || p.Flush != FlushPeriodic {
				t.Fatalf("egress %+v, single process %v, flush %s", p.Egress, p.SingleProcess, p.Flush)
			}
			if c := DeriveCapabilities(p, Optional{}); c.Form != FormCloud || c.Identity != string(IdentityOIDC) {
				t.Fatalf("capabilities %+v", c)
			}
		})
	}
	if _, err := Plan(BinaryServer, edit(func(c *RawConfig) { c.Form = FormSingle; c.Identity = IdentityLocal })); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("single local on 0.0.0.0: %v, want the loopback refusal", err)
	}
	for _, id := range []IdentityKind{IdentityBuiltin, IdentityOIDC} {
		p, err := Plan(BinaryServer, RawConfig{
			Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Identity: id,
			Listen: ":52538", Timings: DefaultTimings(),
		})
		if err != nil || p.Listen != ListenAny {
			t.Fatalf("single %s on :52538: plan=%+v, err=%v; want ListenAny", id, p, err)
		}
		if _, err := Plan(BinaryServer, RawConfig{
			Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Identity: id,
			Listen: ":52538", MetricsAddr: ":9090", Timings: DefaultTimings(),
		}); !errors.Is(err, ErrAxisProviderNotAllowed) {
			t.Fatalf("single %s metrics on :9090: err=%v, want loopback refusal", id, err)
		}
	}
}

func TestPlanSandboxPolicyAndCapabilities(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }

	// Desktop: no sandbox tiers/profiles, loopback preview enabled, elevated refused.
	deskPlan, err := Plan(BinaryDesktop, RawConfig{
		Form: FormDesktop, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0", Timings: DefaultTimings(),
	})
	if err != nil {
		t.Fatalf("desktop Plan: %v", err)
	}
	if len(deskPlan.SandboxPolicy.AllowedTiers) != 0 || len(deskPlan.SandboxPolicy.AllowedProfiles) != 0 ||
		deskPlan.SandboxPolicy.RequireFirewall || deskPlan.SandboxPolicy.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("desktop SandboxPolicy = %+v", deskPlan.SandboxPolicy)
	}
	deskCaps := DeriveCapabilities(deskPlan, Optional{IsolationAvailable: true, StrongIsolation: true})
	if deskCaps.IsolationAvailable || deskCaps.StrongIsolation || deskCaps.PreviewMode != PreviewModeIsolatedProxy || len(deskCaps.SandboxTiers) != 0 {
		t.Fatalf("desktop Caps = %+v", deskCaps)
	}
	if _, err := Plan(BinaryDesktop, RawConfig{
		Form: FormDesktop, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
		SandboxAllowElevated: true, Timings: DefaultTimings(),
	}); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("desktop elevated err = %v, want ErrAxisProviderNotAllowed", err)
	}

	// Single: standard + opt-in elevated, configurable firewall, default 10m/10m/7d.
	singlePlan, err := Plan(BinaryServer, RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
		Sandbox: SandboxDocker, SandboxAllowElevated: true, SandboxRequireFirewall: boolPtr(false),
		Timings: DefaultTimings(),
	})
	if err != nil {
		t.Fatalf("single Plan: %v", err)
	}
	sp := singlePlan.SandboxPolicy
	if sp.IdleSleepAfter != 10*time.Minute || sp.IsolatedIdleSleepAfter != 10*time.Minute {
		t.Fatalf("default idle sleeps = (%v, %v), want (10m, 10m)", sp.IdleSleepAfter, sp.IsolatedIdleSleepAfter)
	}
	if !slices.Equal(sp.AllowedTiers, []string{"standard", "elevated"}) ||
		!slices.Equal(sp.AllowedProfiles, []string{"default", "heavy"}) ||
		sp.RequireFirewall ||
		sp.IdleSleepAfter != DefaultPrimaryIdleSleep ||
		sp.IsolatedIdleSleepAfter != DefaultIsolatedIdleSleep ||
		sp.IsolatedReclaimAfter != DefaultIsolatedReclaimWait ||
		sp.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("single SandboxPolicy = %+v", sp)
	}
	singleCaps := DeriveCapabilities(singlePlan, Optional{IsolationAvailable: true, StrongIsolation: true})
	if !slices.Equal(singleCaps.SandboxTiers, []string{"standard", "elevated"}) ||
		!slices.Equal(singleCaps.SandboxProfiles, []string{"default", "heavy"}) ||
		!singleCaps.IsolationAvailable || !singleCaps.StrongIsolation ||
		singleCaps.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("single Caps = %+v", singleCaps)
	}

	// Cloud: standard only, non-overridable RequireFirewall=true, PreviewMode gated on PreviewDomain.
	cloudBase := RawConfig{
		Form: FormCloud, DSN: "postgres://h/db", BlobURL: "s3://bkt", Identity: IdentityOIDC,
		Sandbox: SandboxDocker, Listen: "0.0.0.0:52538", Timings: DefaultTimings(),
	}
	cloudPlan, err := Plan(BinaryServer, cloudBase)
	if err != nil {
		t.Fatalf("cloud Plan: %v", err)
	}
	if !slices.Equal(cloudPlan.SandboxPolicy.AllowedTiers, []string{"standard"}) ||
		!cloudPlan.SandboxPolicy.RequireFirewall ||
		cloudPlan.SandboxPolicy.PreviewMode != PreviewModeDisabled {
		t.Fatalf("cloud SandboxPolicy without preview domain = %+v", cloudPlan.SandboxPolicy)
	}
	cloudWithPreview := cloudBase
	cloudWithPreview.PreviewDomain = "preview.example.net"
	cloudWithPreview.SandboxIdleSleep = 45 * time.Minute
	cloudWithPreview.SandboxReclaimAfter = 48 * time.Hour
	cloudPlan2, err := Plan(BinaryServer, cloudWithPreview)
	if err != nil {
		t.Fatalf("cloud Plan with preview domain: %v", err)
	}
	if cloudPlan2.SandboxPolicy.PreviewMode != PreviewModeIsolatedProxy ||
		cloudPlan2.SandboxPolicy.PreviewDomain != "preview.example.net" ||
		cloudPlan2.SandboxPolicy.IdleSleepAfter != 45*time.Minute ||
		cloudPlan2.SandboxPolicy.IsolatedReclaimAfter != 48*time.Hour {
		t.Fatalf("cloud SandboxPolicy with preview domain = %+v", cloudPlan2.SandboxPolicy)
	}

	cloudNoFW := cloudBase
	cloudNoFW.SandboxRequireFirewall = boolPtr(false)
	if _, err := Plan(BinaryServer, cloudNoFW); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("cloud disabling firewall err = %v, want ErrAxisProviderNotAllowed", err)
	}
	cloudElev := cloudBase
	cloudElev.SandboxAllowElevated = true
	if _, err := Plan(BinaryServer, cloudElev); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("cloud elevated err = %v, want ErrAxisProviderNotAllowed", err)
	}
	cloudNeg := cloudBase
	cloudNeg.SandboxIdleSleep = -time.Second
	if _, err := Plan(BinaryServer, cloudNeg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative idle sleep err = %v, want ErrInvalidConfig", err)
	}

	// E2B: standard tier only (elevated refused even on single), default + heavy profiles allowed.
	e2bSingle, err := Plan(BinaryServer, RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
		Sandbox: SandboxE2B, Timings: DefaultTimings(),
	})
	if err != nil {
		t.Fatalf("single e2b Plan: %v", err)
	}
	if !slices.Equal(e2bSingle.SandboxPolicy.AllowedTiers, []string{"standard"}) ||
		!slices.Equal(e2bSingle.SandboxPolicy.AllowedProfiles, []string{"default", "heavy"}) {
		t.Fatalf("single e2b SandboxPolicy = %+v", e2bSingle.SandboxPolicy)
	}
	if _, err := Plan(BinaryServer, RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
		Sandbox: SandboxE2B, SandboxAllowElevated: true, Timings: DefaultTimings(),
	}); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("single e2b elevated err = %v, want ErrAxisProviderNotAllowed", err)
	}
}

func TestPlanMetricsAddr(t *testing.T) {
	desktopBase := RawConfig{
		Form: FormDesktop, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:8080", Timings: DefaultTimings(),
	}
	singleBase := RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:8080", Timings: DefaultTimings(),
	}
	cloudBase := RawConfig{
		Form: FormCloud, DSN: "postgres://h/db", BlobURL: "s3://bkt", Identity: IdentityOIDC,
		Listen: "0.0.0.0:8080", Timings: DefaultTimings(),
	}

	tests := []struct {
		name    string
		bin     Binary
		base    RawConfig
		addr    string
		wantErr error
	}{
		// Desktop: loopback only.
		{"desktop empty", BinaryDesktop, desktopBase, "", nil},
		{"desktop ipv4 loopback", BinaryDesktop, desktopBase, "127.0.0.1:9090", nil},
		{"desktop ipv6 loopback", BinaryDesktop, desktopBase, "[::1]:9090", nil},
		{"desktop localhost", BinaryDesktop, desktopBase, "localhost:9090", nil},
		{"desktop any rejected", BinaryDesktop, desktopBase, "0.0.0.0:9090", ErrAxisProviderNotAllowed},
		{"desktop empty host rejected", BinaryDesktop, desktopBase, ":9090", ErrAxisProviderNotAllowed},
		{"desktop lan rejected", BinaryDesktop, desktopBase, "192.168.1.5:9090", ErrAxisProviderNotAllowed},
		{"desktop bad syntax", BinaryDesktop, desktopBase, "127.0.0.1", ErrInvalidConfig},
		{"desktop missing port", BinaryDesktop, desktopBase, "127.0.0.1:", ErrInvalidConfig},
		{"desktop same as listen", BinaryDesktop, desktopBase, desktopBase.Listen, ErrInvalidConfig},

		// Single: loopback only.
		{"single empty", BinaryServer, singleBase, "", nil},
		{"single ipv4 loopback", BinaryServer, singleBase, "127.0.0.1:9090", nil},
		{"single ipv6 loopback", BinaryServer, singleBase, "[::1]:9090", nil},
		{"single localhost", BinaryServer, singleBase, "localhost:9090", nil},
		{"single any rejected", BinaryServer, singleBase, "0.0.0.0:9090", ErrAxisProviderNotAllowed},
		{"single empty host rejected", BinaryServer, singleBase, ":9090", ErrAxisProviderNotAllowed},
		{"single lan rejected", BinaryServer, singleBase, "10.0.0.2:9090", ErrAxisProviderNotAllowed},
		{"single bad syntax", BinaryServer, singleBase, "9090", ErrInvalidConfig},
		{"single missing port", BinaryServer, singleBase, "localhost:", ErrInvalidConfig},
		{"single same as listen", BinaryServer, singleBase, singleBase.Listen, ErrInvalidConfig},
		{"single ephemeral both port zero", BinaryServer, RawConfig{
			Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0", Timings: DefaultTimings(),
		}, "127.0.0.1:0", nil},

		// Cloud: any valid host:port.
		{"cloud empty", BinaryServer, cloudBase, "", nil},
		{"cloud loopback", BinaryServer, cloudBase, "127.0.0.1:9090", nil},
		{"cloud any ipv4", BinaryServer, cloudBase, "0.0.0.0:9090", nil},
		{"cloud empty host", BinaryServer, cloudBase, ":9090", nil},
		{"cloud any ipv6", BinaryServer, cloudBase, "[::]:9090", nil},
		{"cloud bad syntax", BinaryServer, cloudBase, "0.0.0.0", ErrInvalidConfig},
		{"cloud missing port", BinaryServer, cloudBase, "0.0.0.0:", ErrInvalidConfig},
		{"cloud same as listen", BinaryServer, cloudBase, cloudBase.Listen, ErrInvalidConfig},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.base
			cfg.MetricsAddr = tt.addr
			p, err := Plan(tt.bin, cfg)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && p.Cfg.MetricsAddr != tt.addr {
				t.Fatalf("plan MetricsAddr = %q, want %q", p.Cfg.MetricsAddr, tt.addr)
			}
		})
	}
}

func TestPlanPreviewTiers(t *testing.T) {
	singleLoopback := RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:52538",
		Identity: IdentityBuiltin, Timings: DefaultTimings(),
	}
	singleRemote := RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "0.0.0.0:52538",
		Identity: IdentityBuiltin, Timings: DefaultTimings(),
	}
	cloudBase := RawConfig{
		Form: FormCloud, DSN: "postgres://h/db", BlobURL: "s3://bkt", Identity: IdentityOIDC,
		Listen: "0.0.0.0:52538", Timings: DefaultTimings(),
	}

	// Tier 4: loopback single (even with builtin password auth) enables *.localhost previews.
	pLoop, err := Plan(BinaryServer, singleLoopback)
	if err != nil {
		t.Fatalf("single loopback Plan: %v", err)
	}
	if pLoop.SandboxPolicy.PreviewOrigin != PreviewOriginLoopback || pLoop.SandboxPolicy.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("single loopback policy = %+v", pLoop.SandboxPolicy)
	}

	// Remote single (non-loopback listen OR non-loopback SiteURL/BaseURL) without preview config fails closed.
	pRemote, err := Plan(BinaryServer, singleRemote)
	if err != nil {
		t.Fatalf("single remote Plan: %v", err)
	}
	if pRemote.SandboxPolicy.PreviewOrigin != PreviewOriginDisabled || pRemote.SandboxPolicy.PreviewMode != PreviewModeDisabled {
		t.Fatalf("single remote without preview config = %+v, want disabled", pRemote.SandboxPolicy)
	}
	proxied := singleLoopback
	proxied.SiteURL = "https://mochy.example.com"
	pProxied, err := Plan(BinaryServer, proxied)
	if err != nil {
		t.Fatalf("single proxied Plan: %v", err)
	}
	if pProxied.SandboxPolicy.PreviewOrigin != PreviewOriginDisabled || pProxied.SandboxPolicy.PreviewMode != PreviewModeDisabled {
		t.Fatalf("single with public SiteURL and no preview config = %+v, want disabled", pProxied.SandboxPolicy)
	}
	proxiedBase := singleLoopback
	proxiedBase.BaseURL = "https://api.example.com"
	pProxiedBase, err := Plan(BinaryServer, proxiedBase)
	if err != nil {
		t.Fatalf("single proxied BaseURL Plan: %v", err)
	}
	if pProxiedBase.SandboxPolicy.PreviewOrigin != PreviewOriginDisabled || pProxiedBase.SandboxPolicy.PreviewMode != PreviewModeDisabled {
		t.Fatalf("single with public BaseURL and no preview config = %+v, want disabled", pProxiedBase.SandboxPolicy)
	}

	// Tier 2: single with PreviewDomain uses PreviewOriginDomain and allows same-eTLD+1.
	tier2 := proxied
	tier2.PreviewDomain = "preview.example.com"
	pTier2, err := Plan(BinaryServer, tier2)
	if err != nil {
		t.Fatalf("single tier 2 Plan: %v", err)
	}
	if pTier2.SandboxPolicy.PreviewOrigin != PreviewOriginDomain ||
		!pTier2.SandboxPolicy.PreviewAllowSameSiteDomain ||
		!slices.Equal(pTier2.SandboxPolicy.PreviewSiteURLs, []string{"https://mochy.example.com"}) ||
		pTier2.SandboxPolicy.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("single tier 2 policy = %+v", pTier2.SandboxPolicy)
	}

	// Tier 1: cloud with PreviewDomain never allows same-eTLD+1.
	tier1 := cloudBase
	tier1.PreviewDomain = "mochyai.app"
	pTier1, err := Plan(BinaryServer, tier1)
	if err != nil {
		t.Fatalf("cloud tier 1 Plan: %v", err)
	}
	if pTier1.SandboxPolicy.PreviewOrigin != PreviewOriginDomain || pTier1.SandboxPolicy.PreviewAllowSameSiteDomain {
		t.Fatalf("cloud tier 1 policy = %+v", pTier1.SandboxPolicy)
	}

	// Tier 3: remote single with PreviewListen enables dedicated-port previews (single port & range).
	tier3 := singleRemote
	tier3.PreviewListen = "0.0.0.0:52539"
	pTier3, err := Plan(BinaryServer, tier3)
	if err != nil {
		t.Fatalf("single tier 3 Plan: %v", err)
	}
	if pTier3.SandboxPolicy.PreviewListen != "0.0.0.0:52539" || pTier3.SandboxPolicy.PreviewOrigin != PreviewOriginDedicatedPort ||
		!slices.Equal(pTier3.SandboxPolicy.PreviewListenAddrs, []string{"0.0.0.0:52539"}) ||
		!slices.Equal(pTier3.SandboxPolicy.PreviewPorts, []uint16{52539}) ||
		pTier3.SandboxPolicy.PreviewMode != PreviewModeIsolatedProxy {
		t.Fatalf("single tier 3 policy = %+v", pTier3.SandboxPolicy)
	}

	tier3Range := singleRemote
	tier3Range.PreviewListen = "0.0.0.0:52540-52549"
	pTier3Range, err := Plan(BinaryServer, tier3Range)
	if err != nil {
		t.Fatalf("single tier 3 range Plan: %v", err)
	}
	if len(pTier3Range.SandboxPolicy.PreviewListenAddrs) != 10 || len(pTier3Range.SandboxPolicy.PreviewPorts) != 10 ||
		pTier3Range.SandboxPolicy.PreviewListenAddrs[0] != "0.0.0.0:52540" ||
		pTier3Range.SandboxPolicy.PreviewListenAddrs[9] != "0.0.0.0:52549" ||
		pTier3Range.SandboxPolicy.PreviewPorts[0] != 52540 ||
		pTier3Range.SandboxPolicy.PreviewPorts[9] != 52549 {
		t.Fatalf("single tier 3 range policy = %+v", pTier3Range.SandboxPolicy)
	}

	tier3Ephemeral := singleLoopback
	tier3Ephemeral.PreviewListen = "127.0.0.1:0"
	pTier3Eph, err := Plan(BinaryServer, tier3Ephemeral)
	if err != nil {
		t.Fatalf("single tier 3 ephemeral Plan: %v", err)
	}
	if !slices.Equal(pTier3Eph.SandboxPolicy.PreviewListenAddrs, []string{"127.0.0.1:0"}) ||
		len(pTier3Eph.SandboxPolicy.PreviewPorts) != 0 {
		t.Fatalf("single tier 3 ephemeral policy = %+v", pTier3Eph.SandboxPolicy)
	}

	// Unauthenticated single local enforces loopback-only PreviewListen.
	localNoAuth := RawConfig{
		Form: FormSingle, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:52538",
		PreviewListen: "0.0.0.0:52539", Timings: DefaultTimings(),
	}
	if _, err := Plan(BinaryServer, localNoAuth); !errors.Is(err, ErrAxisProviderNotAllowed) {
		t.Fatalf("unauth single non-loopback preview listen err = %v, want ErrAxisProviderNotAllowed", err)
	}

	// Mutual exclusion, port collisions, invalid ranges, and form restrictions.
	for _, tc := range []struct {
		name    string
		bin     Binary
		cfg     RawConfig
		wantErr error
	}{
		{
			name: "domain and listen mutually exclusive",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewDomain = "preview.example.com"
				c.PreviewListen = "0.0.0.0:52539"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen collides with listen",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewListen = c.Listen
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen range collides with listen",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewListen = "0.0.0.0:52535-52540"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen collides with metrics",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleLoopback
				c.MetricsAddr = "127.0.0.1:9090"
				c.PreviewListen = "127.0.0.1:9090"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen range collides with metrics",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleLoopback
				c.MetricsAddr = "127.0.0.1:9090"
				c.PreviewListen = "127.0.0.1:9085-9095"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen range end before start",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewListen = "0.0.0.0:52550-52540"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen range starting at zero",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewListen = "0.0.0.0:0-5"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "preview listen range exceeds max ports",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := singleRemote
				c.PreviewListen = "0.0.0.0:52500-52600"
				return c
			}(),
			wantErr: ErrInvalidConfig,
		},
		{
			name: "cloud rejects preview listen",
			bin:  BinaryServer,
			cfg: func() RawConfig {
				c := cloudBase
				c.PreviewListen = "0.0.0.0:52539"
				return c
			}(),
			wantErr: ErrAxisProviderNotAllowed,
		},
		{
			name: "desktop rejects preview domain",
			bin:  BinaryDesktop,
			cfg: RawConfig{
				Form: FormDesktop, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
				PreviewDomain: "preview.example.com", Timings: DefaultTimings(),
			},
			wantErr: ErrAxisProviderNotAllowed,
		},
		{
			name: "desktop rejects preview listen",
			bin:  BinaryDesktop,
			cfg: RawConfig{
				Form: FormDesktop, DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0",
				PreviewListen: "127.0.0.1:52539", Timings: DefaultTimings(),
			},
			wantErr: ErrAxisProviderNotAllowed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Plan(tc.bin, tc.cfg); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Plan err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
