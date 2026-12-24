//go:build darwin || linux || windows

// Command desktop is the desktop form: one process over a locked state
// directory, with this host registered as the owner's local machine. It
// shows the page in its own windows; --headless serves without them.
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
	"github.com/mochyai/mochy/internal/host/signal"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/hostui"
	"github.com/mochyai/mochy/internal/model/data/catalogsync"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
	"github.com/mochyai/mochy/internal/store"
)

// version is the build version, set by scripts/desktop/build.sh.
var version = "dev"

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
	closeLog, err := openLog(cfg.StateDir, cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "desktop: log: %v\n", err)
		os.Exit(1)
	}
	if cfg.Headless {
		err = run(context.Background(), cfg, os.Args[1:], app.LogOpenWindow(slog.Default()))
		if exitCode(err) != 0 {
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		}
	} else {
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

// runWindowed claims the instance before any window exists, so a second
// launch hands off without a window flashing up, then runs the windows on
// the main thread while the server boots and serves beside them. Quitting
// from the windows drains the server first; the server stopping on its own
// (a signal, a failed boot) ends the windows too. A launch that fails says
// why in a dialog, since its standard error goes nowhere. On macOS ending
// the windows ends the process, so a failure exits from here with its
// status.
func runWindowed(cfg config, args []string) error {
	logs := logFile(cfg.StateDir)
	if abs, err := filepath.Abs(logs); err == nil {
		logs = abs
	}
	inst, err := claim(context.Background(), cfg, args)
	if err != nil {
		if code := exitCode(err); code != 0 {
			msg := reason(cfg, err)
			fmt.Fprintf(stderr, "desktop: %s\n", msg)
			failAlone(msg, logs, code)
		}
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newWindows(ctx, cancel, cfg.StateDir, logs)
	var serveErr error
	served := make(chan struct{})
	go func() {
		stopReason, err := serve(ctx, cfg, inst, w.shell(), loginEnv(ctx))
		inst.Release()
		// Logged before the stop is announced: a quit for the end of the
		// session ends the process as soon as it is.
		if err != nil {
			fmt.Fprintf(stderr, "desktop: %s\n", reason(cfg, err))
		}
		showDialog, exitErr := w.stopOutcome(stopReason, err)
		code := exitCode(exitErr)
		serveErr = exitErr
		if showDialog {
			close(w.stopped)
			w.fail(reason(cfg, err))
			os.Exit(code)
		}
		if exitErr != nil && !w.over() && runtime.GOOS == "darwin" {
			// On macOS w.quit() terminates the process with status 0; exit
			// directly so a real teardown error keeps its non-zero status
			// without hanging on a modal dialog.
			os.Exit(code)
		}
		close(w.stopped)
		// Closed before quit: when the windows never ran, quit may wait on
		// a main loop that does not exist.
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

// run is a headless launch: it claims the desktop instance, handing args to
// the process holding it (open is that process's handler) and returning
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

// shell is what serve tells the window layer: open serves a second launch's
// request; serving, when set, is called once the server listens, with the
// page's address, a source of single-use page tickets and a count of the
// runs going on; draining, when set, runs synchronously as soon as a signal
// or ctx cancellation begins a drain; drainGrace, when set, returns any
// OS-bounded grace cap to apply before draining starts.
type shell struct {
	open       func(app.OpenWindow) error
	serving    func(base string, ticket func() string, runs func(context.Context) (int, error))
	draining   func()
	drainGrace func() time.Duration
	// ui is the windows' host screen; nil when headless.
	ui hostui.UI
}

// activeRuns counts the runs going on in r, which wire assembled.
func activeRuns(r *app.Running) func(context.Context) (int, error) {
	return r.RT.(*wire.Runtime).ActiveRuns
}

// serve serves the control channel, boots once and serves until the first
// SIGTERM or SIGINT, or until ctx ends, then drains. The control channel stays
// open until draining finishes so a second launch during a slow drain hands
// off silently instead of reporting not responding. A signal during boot
// drains it too. env is the local machine's environment.
func serve(ctx context.Context, cfg config, inst *app.Instance, sh shell, env func() localExecEnv) (domain.StopReason, error) {
	var onMetrics func(http.Handler)
	if cfg.PprofAddr != "" {
		pprofSrv, err := obspprof.Start(cfg.PprofAddr)
		if err != nil {
			return "", fmt.Errorf("desktop: pprof: %w", err)
		}
		defer pprofSrv.Close()
		slog.Info("desktop: pprof", "addr", pprofSrv.Addr())
		onMetrics = pprofSrv.SetMetrics
	}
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
	ctrlCtx, stopCtrl := context.WithCancel(context.WithoutCancel(ctx))
	served := make(chan struct{})
	go func() {
		defer close(served)
		// Without the channel a second launch only reports not responding;
		// the lock alone still keeps it out, so this one keeps running.
		if err := inst.ServeControl(ctrlCtx, sh.open); err != nil {
			fmt.Fprintf(stderr, "desktop: control channel: %v\n", err)
		}
	}()
	defer func() { stopCtrl(); <-served }()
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
