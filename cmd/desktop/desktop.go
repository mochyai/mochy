//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/host/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

// desktop is one boot of the desktop form over a state directory: store,
// blobs, the host's own files and the local machine's exec state all live
// under it, behind the store's directory lock.
type desktop struct {
	boot  *app.Boot
	drain *app.Drain
	in    app.BootInput
	// ticket is a single-use ticket for one window's page load.
	ticket func() string
}

// newDesktop assembles one boot over cfg's state directory; env is the
// local machine's resolved shell and environment and ui the windows' screen
// (nil headless). Only a page load carrying a ticket gets the launch cookie,
// so nothing else on this host gets in by asking for the page.
func newDesktop(cfg config, env func() localExecEnv, ui hostui.UI, onMetrics func(http.Handler)) (*desktop, error) {
	stateDir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	sd, err := hostdata.Open(stateDir)
	if err != nil {
		return nil, err
	}
	p := local.New()
	if cfg.LaunchToken != "" {
		if p, err = local.WithToken(cfg.LaunchToken); err != nil {
			return nil, fmt.Errorf("desktop: %s: %w", LaunchTokenEnv, err)
		}
	}
	p.RequireTickets()
	ext := p.External()
	cat := app.ProviderCatalog{
		Store: map[domain.EngineKind]func(hintbus.New) func(context.Context, string, []store.Migrations) (store.DB, error){
			domain.EngineSQLite: sqlite.OpenWith,
		},
		Blob: map[domain.BlobKind]func(domain.RawConfig) (app.BlobProvider, error){
			domain.BlobLocalFS: openBlob,
		},
		Identity: map[domain.IdentityKind]func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
			domain.IdentityLocal: func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
				return app.IdentityProvider{Provider: p, Local: &ext, BootID: p.BootID()}, nil
			},
		},
	}
	listen := cfg.Listen
	if listen == "" {
		install, err := sd.InstallID()
		if err != nil {
			return nil, err
		}
		listen = freeOr(domain.DesktopListen(install), "127.0.0.1:0")
	}
	skillsDirs := cfg.SkillsDirs
	memoriesDir := cfg.MemoriesDir
	if cfg.MemoriesDirDisabled {
		memoriesDir = ""
	}
	if skillsDirs == "" || (memoriesDir == "" && !cfg.MemoriesDirDisabled) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if skillsDirs == "" {
				skillsDirs = filepath.Join(home, ".agents", "skills")
			}
			if memoriesDir == "" && !cfg.MemoriesDirDisabled {
				memoriesDir = filepath.Join(home, ".agents", "memories")
			}
		}
	}
	memCfg := memorydomain.DefaultConfig()
	memCfg.Enabled = memoriesDir != ""
	memLockDir := memoryLockDir(memoriesDir)
	// The deployment config is the server's without a config file: every
	// owner starts with the built-in model catalog, and no deployment
	// channel serves it. Cloud space stays disabled until sync is wired;
	// memory lives directly in ~/.agents/memories when configured.
	asm := wire.New(cat, sd, sd, wire.Options{
		LocalMachine:      localMachine(filepath.Join(stateDir, "exec"), env),
		HostUI:            ui,
		Deploy:            &wire.DeployConfig{},
		SkillsDirs:        skillsDirs,
		Memory:            memCfg,
		MemoryLockDir:     memLockDir,
		Titles:            cfg.Titles,
		DisableCloudSpace: true,
		ModelCatalogURL:   cfg.ModelCatalogURL,
		Frontend:          frontend(),
		Version:           version,
		OnMetrics:         onMetrics,
		OTLP:              cfg.OTLP,
	})
	clk := wallclock.Clock{}
	boot := app.NewBoot(cat, asm, clk)
	return &desktop{
		boot:  boot,
		drain: app.NewDrain(boot.Process(), clk),
		in: app.BootInput{
			Bin: domain.BinaryDesktop,
			Cfg: domain.RawConfig{
				DSN:               "sqlite:" + stateDir,
				BlobDir:           filepath.Join(stateDir, "blob"),
				ExperienceBlobDir: filepath.Join(stateDir, "experience-blobs"),
				Listen:            listen,
				MetricsAddr:       cfg.MetricsAddr,
				Timings:           cfg.Timings,
				MemoryDir:         memoriesDir,
			},
			LaunchToken: p.LaunchToken(),
		},
		ticket: p.Ticket,
	}, nil
}

// freeOr is addr when nothing listens there now, else fallback. Another
// program holding the port only moves this launch elsewhere; the page then
// has a different origin and starts without what it kept in storage.
func freeOr(addr, fallback string) string {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "desktop: %s is taken (%v); listening on a free port\n", addr, err)
		return fallback
	}
	if err := ln.Close(); err != nil {
		fmt.Fprintf(stderr, "desktop: close probe of %s: %v\n", addr, err)
	}
	return addr
}

func openBlob(cfg domain.RawConfig) (app.BlobProvider, error) {
	s, err := localfs.New(localfs.Config{Root: cfg.BlobDir, BaseURL: app.BlobPath})
	if err != nil {
		return app.BlobProvider{}, err
	}
	return app.BlobProvider{Store: s, Handler: s.Handler(), Closer: s}, nil
}

// hostEnvPrefix names the desktop server's own variables: its root key,
// launch token, DSN, settings and channel keys. The local machine runs in
// this process, so commands get the user's environment without them.
const hostEnvPrefix = "MOCHY_"

// userEnv is env without the server's own variables.
func userEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !isHostEnv(kv) {
			out = append(out, kv)
		}
	}
	return out
}

// isHostEnv reports whether kv sets one of the desktop server's MOCHY_*
// variables. Matching is case-insensitive on Windows, where environment
// variable names are case-insensitive.
func isHostEnv(kv string) bool {
	if runtime.GOOS == "windows" {
		return len(kv) >= len(hostEnvPrefix) && strings.EqualFold(kv[:len(hostEnvPrefix)], hostEnvPrefix)
	}
	return strings.HasPrefix(kv, hostEnvPrefix)
}

// memoryLockDir returns a user-scoped lock directory outside memoriesDir and
// independent of stateDir so multiple desktop state directories pointing at
// the same physical memories directory contend on one lockfile. It never
// creates either directory.
func memoryLockDir(memoriesDir string) string {
	if memoriesDir == "" {
		return ""
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "mochy", "memory-locks")
}

// localMachine registers this host as the owner's local machine and links
// it in-process to hostexec, which keeps its records under dir. A world
// ensured without a root works in the user's home directory. Commands
// start from env, less the server's own variables.
func localMachine(dir string, env func() localExecEnv) func(context.Context, *machineapp.Service, kernel.OwnerID, string, *localroot.Root) (io.Closer, error) {
	return func(ctx context.Context, svc *machineapp.Service, owner kernel.OwnerID, install string, managedRoot *localroot.Root) (io.Closer, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		le := env()
		x, err := hostexec.New(hostexec.Config{Dir: dir, Root: home, Shell: le.shell, Env: userEnv(le.env), ManagedRoot: managedRoot})
		if err != nil {
			return nil, err
		}
		meta := metadata()
		meta.WorkDir = filepath.ToSlash(home)
		meta.Shell = x.Shell()
		l, err := inproc.Start(ctx, svc, x, owner, machinedomain.InstallID(install), meta)
		if err != nil {
			x.Close()
			return nil, err
		}
		return &localLink{link: l, exec: x}, nil
	}
}

func metadata() machinedomain.Metadata {
	host, _ := os.Hostname() // display only; empty when unreadable
	return machinedomain.Metadata{DisplayName: host, Hostname: host, OS: runtime.GOOS}
}

// localLink closes the link before the executor it feeds.
type localLink struct {
	link *inproc.Link
	exec *hostexec.Executor
}

func (l *localLink) Close() error {
	err := l.link.Close(context.Background())
	l.exec.Close()
	return err
}
