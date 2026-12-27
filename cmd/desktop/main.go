//go:build darwin || linux || windows

// Command desktop is the desktop form: one process over a locked state
// directory supporting both online web-shell mode and local standalone mode.
// --headless serves local mode without windows (or remote executor when
// combined with --mode=web).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
	// A cron monitor's zone resolves the same whether or not the host has
	// a time zone database.
	_ "time/tzdata"

	"github.com/mochyai/mochy/internal/host/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/host/signal"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/model/data/catalogsync"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
	"github.com/mochyai/mochy/internal/store"
)

// version is the build version, set by scripts/desktop/build.sh.
var version = "dev"

// defaultWebURL is the optional build-time default online server URL, injected
// via -X main.defaultWebURL=... by scripts/desktop/build.sh.
var defaultWebURL = ""

// stderr is where the process reports; main adds the log file to it, so a
// launch from the desktop, whose standard error goes nowhere, still leaves
// its report.
var stderr io.Writer = os.Stderr

func main() {
	cfg, err := parseConfig(os.Args[1:], os.Getenv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	cfg.ModelCatalogURL = catalogsync.ResolveURL(cfg.ModelCatalogURL)
	if err := migrateLegacyCLIDir(cfg.StateDir, os.Getenv); err != nil {
		fmt.Fprintf(os.Stderr, "desktop: migrate legacy cli dir: %v\n", err)
	}
	closeLog, err := openLog(cfg.StateDir, cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "desktop: log: %v\n", err)
		os.Exit(1)
	}
	switch {
	case cfg.Headless && cfg.Mode == string(modeWeb):
		err = runHeadlessWeb(context.Background(), cfg, os.Args[1:], app.LogOpenWindow(slog.Default()))
		if exitCode(err) != 0 {
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		}
	case cfg.Headless:
		err = run(context.Background(), cfg, os.Args[1:], app.LogOpenWindow(slog.Default()))
		if exitCode(err) != 0 {
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		}
	default:
		err = runWindowed(cfg, os.Args[1:])
	}
	if cerr := closeLog(); cerr != nil {
		fmt.Fprintf(os.Stderr, "desktop: close log: %v\n", cerr)
	}
	os.Exit(exitCode(err))
}

// exitCode maps err to the process's exit status.
func exitCode(err error) int {
	if err == nil || errors.Is(err, app.ErrHandedOff) {
		return 0
	}
	return 1
}

// reason says why a launch ended with err, for the log and the dialog.
func reason(cfg config, err error) string {
	switch {
	case errors.Is(err, app.ErrNotResponding):
		return fmt.Sprintf("Mochy is not responding (state directory %s)", cfg.StateDir)
	case errors.Is(err, store.ErrLocked):
		return fmt.Sprintf("another instance is already running on %s", cfg.StateDir)
	default:
		return err.Error()
	}
}

// startControlChannel serves the single-instance control channel until the
// returned stop function is called and waits for it to exit cleanly.
func startControlChannel(inst *app.Instance, open func(app.OpenWindow) error) func() {
	ctrlCtx, stopCtrl := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := inst.ServeControl(ctrlCtx, open); err != nil {
			fmt.Fprintf(stderr, "desktop: control channel: %v\n", err)
		}
	}()
	return func() {
		stopCtrl()
		<-done
	}
}

// startPprof starts the optional loopback pprof listener when addr is non-empty.
func startPprof(addr string) (func(http.Handler), func(), error) {
	if addr == "" {
		return nil, func() {}, nil
	}
	pprofSrv, err := obspprof.Start(addr)
	if err != nil {
		return nil, nil, fmt.Errorf("desktop: pprof: %w", err)
	}
	slog.Info("desktop: pprof", "addr", pprofSrv.Addr())
	return pprofSrv.SetMetrics, func() {
		if err := pprofSrv.Close(); err != nil {
			slog.Warn("desktop: close pprof", "err", err)
		}
	}, nil
}

// runWindowed claims the instance before any window exists, loads shell.json,
// runs the Wails application on the main thread, and coordinates runtime mode
// switching and shutdown on a background controller goroutine.
func runWindowed(cfg config, args []string) error {
	stateDir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return err
	}
	logs := logFile(stateDir)
	inst, err := claim(context.Background(), cfg, args)
	if err != nil {
		if code := exitCode(err); code != 0 {
			loc := resolveDesktopLocale("", os.Getenv, osPreferredLanguage)
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
			failAlone(dialogReason(loc, cfg, err), logs, code, loc)
		}
		return err
	}
	st, cliDir, defURL, err := bootstrapShell(stateDir, cfg, os.Getenv)
	if err != nil {
		inst.Release()
		loc := resolveDesktopLocale("", os.Getenv, osPreferredLanguage)
		fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		failAlone(dialogReason(loc, cfg, err), logs, 1, loc)
		return err
	}
	loc := resolveDesktopLocale(st.Locale, os.Getenv, osPreferredLanguage)
	onMetrics, stopPprof, err := startPprof(cfg.PprofAddr)
	if err != nil {
		inst.Release()
		fmt.Fprintln(stderr, err)
		failAlone(err.Error(), logs, 1, loc)
		return err
	}
	defer stopPprof()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newWindows(ctx, cancel, stateDir, logs, loc, st.Locale)
	ctrl := newController(ctx, cfg, stateDir, cliDir, defURL, st, loginEnv(ctx), w, onMetrics)
	var serveErr error
	served := make(chan struct{})
	go func() {
		stopReason, err := ctrl.run(inst)
		inst.Release()
		if err != nil {
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		}
		showDialog, exitErr := w.stopOutcome(stopReason, err)
		code := exitCode(exitErr)
		serveErr = exitErr
		if showDialog {
			close(w.stopped)
			w.fail(dialogReason(w.currentLocale(), cfg, err))
			os.Exit(code)
		}
		if exitErr != nil && !w.over() && runtime.GOOS == "darwin" {
			os.Exit(code)
		}
		close(w.stopped)
		close(served)
		if !w.over() {
			w.quit()
		}
	}()
	err = w.run()
	cancel()
	<-served
	if err != nil {
		err = fmt.Errorf("window: %w (--headless serves without one, the API only, to a bearer of %s)", err, LaunchTokenEnv)
		fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		return err
	}
	return serveErr
}

// run is a headless local launch: it claims the desktop instance, handing args
// to the process holding it (open is that process's handler) and returning
// app.ErrHandedOff or app.ErrNotResponding without loading anything, then
// serves until ctx ends or a signal arrives.
func run(ctx context.Context, cfg config, args []string, open func(app.OpenWindow) error) error {
	inst, err := claim(ctx, cfg, args)
	if err != nil {
		return err
	}
	defer inst.Release()
	_, err = serve(ctx, cfg, inst, shell{open: open}, loginEnv(ctx))
	return err
}

// claim takes the desktop instance of cfg's state directory.
func claim(ctx context.Context, cfg config, args []string) (*app.Instance, error) {
	stateDir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	sd, err := hostdata.Open(stateDir)
	if err != nil {
		return nil, err
	}
	return app.ClaimInstance(ctx, sd, sd, args)
}

type shell struct {
	open       func(app.OpenWindow) error
	serving    func(base string, ticket func() string, runs func(context.Context) (int, error))
	draining   func()
	drainGrace func() time.Duration
	ui         hostui.UI
}

func activeRuns(r *app.Running) func(context.Context) (int, error) {
	return r.RT.(*wire.Runtime).ActiveRuns
}

func serve(ctx context.Context, cfg config, inst *app.Instance, sh shell, env func() localExecEnv) (domain.StopReason, error) {
	onMetrics, stopPprof, err := startPprof(cfg.PprofAddr)
	if err != nil {
		return "", err
	}
	defer stopPprof()

	d, err := newDesktop(cfg, env, sh.ui, onMetrics)
	if err != nil {
		return "", err
	}
	if sh.drainGrace != nil {
		prev := sh.draining
		sh.draining = func() {
			if g := sh.drainGrace(); g > 0 {
				d.drain.CapGrace(g)
			}
			if prev != nil {
				prev()
			}
		}
	}
	return serveInstance(ctx, inst, sh, d.boot, d.drain, d.in, d.ticket)
}

func serveInstance(ctx context.Context, inst *app.Instance, sh shell,
	boot signal.Booter, drain signal.Drainer, in app.BootInput, ticket func() string) (domain.StopReason, error) {
	defer startControlChannel(inst, sh.open)()
	r, err := signal.Serve(ctx, boot, drain, in, func(r *app.Running) {
		fmt.Fprintf(stderr, "desktop: listening on %s\n", r.RT.Addr())
		if rt, ok := r.RT.(*wire.Runtime); ok && rt.MetricsAddr() != "" {
			slog.Info("desktop: metrics", "addr", rt.MetricsAddr())
		}
		if sh.serving != nil {
			sh.serving("http://"+r.RT.Addr(), ticket, activeRuns(r))
		}
	}, sh.draining)
	if r != nil {
		stopReason := r.Proc.Reason()
		fmt.Fprintf(stderr, "desktop: stopped (%s)\n", stopReason)
		return stopReason, err
	}
	return "", err
}
