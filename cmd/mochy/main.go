// Command mochy connects this computer to a Mochy server as an
// environment the agent can use. It only dials out: no port is opened on
// this computer.
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `mochy connects this computer to Mochy as an agent environment.

Usage:
  mochy [--server URL] [--takeover] [run and pair flags]
      Connects. The first time, or after the machine was revoked, it pairs
      first: it opens the confirmation page in your browser.
  mochy pair --server https://your-server [--account ACCOUNT [--yes]] [--takeover]
  mochy run [--workdir DIR] [--allow-root] [--takeover] [-v|--verbose]
  mochy status
  mochy unpair [--takeover]
  mochy version
`

// Swapped by tests.
var (
	isPrivileged = privileged
	serveFunc    = serve
)

type runOptions struct {
	workDir   string
	allowRoot bool
	verbose   bool
	takeover  bool
}

func main() {
	if err := migrateLegacyConfig(); err != nil {
		fmt.Fprintln(os.Stderr, "mochy:", err)
		os.Exit(1)
	}
	ctx, stop := signalContext()
	defer stop()
	if code := runCLI(ctx, os.Args[1:]); code != 0 {
		os.Exit(code)
	}
}

func runCLI(ctx context.Context, args []string) int {
	cmd := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "":
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Print(usage)
			return 0
		}
		fs := flag.NewFlagSet("mochy", flag.ExitOnError)
		server := fs.String("server", "", "server URL; needed only the first time")
		popts, ropts := pairFlags(fs), runFlags(fs)
		_ = fs.Parse(args)
		err = start(ctx, *server, *popts, *ropts)
	case "pair":
		fs := flag.NewFlagSet("pair", flag.ExitOnError)
		server := fs.String("server", "", "server URL, e.g. https://mochy.example.com")
		takeover := fs.Bool("takeover", false, "interrupt active commands in Mochy desktop to take over this machine")
		popts := pairFlags(fs)
		_ = fs.Parse(args)
		if *server == "" {
			err = errors.New("--server is required")
			break
		}
		var lock *os.File
		lock, err = lockConfigWithYield(ctx, *takeover)
		if err != nil {
			break
		}
		defer lock.Close()
		if _, _, err = pair(ctx, *server, *popts); err == nil {
			u := newUI(os.Stdout)
			u.printf("Connect it with: %s\n", u.bold("mochy"))
		}
	case "run":
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		ropts := runFlags(fs)
		_ = fs.Parse(args)
		err = runCmd(ctx, *ropts)
	case "status":
		err = status()
	case "unpair":
		fs := flag.NewFlagSet("unpair", flag.ExitOnError)
		takeover := fs.Bool("takeover", false, "interrupt active commands in Mochy desktop to take over this machine")
		_ = fs.Parse(args) // ExitOnError terminates on parse failure
		err = removeState(ctx, *takeover)
		if err == nil {
			u := newUI(os.Stdout)
			u.printf("%sLocal pairing removed. %s\n", u.okMark(), u.yellow("Also revoke the device in Settings → Devices."))
		}
	case "version":
		fmt.Println(version)
	case "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		newUI(os.Stderr).fail(err)
		return 1
	}
	return 0
}

func startPprofFromEnv(getenv func(string) string) (*obspprof.Server, error) {
	addr := getenv("MOCHY_PPROF_ADDR")
	if addr == "" {
		return nil, nil
	}
	srv, err := obspprof.Start(addr)
	if err != nil {
		return nil, fmt.Errorf("MOCHY_PPROF_ADDR: %w", err)
	}
	return srv, nil
}

func pairFlags(fs *flag.FlagSet) *pairOptions {
	o := &pairOptions{}
	fs.StringVar(&o.account, "account", "", "account the code must be confirmed by (as shown in the web UI)")
	fs.BoolVar(&o.yes, "yes", false, "skip the local confirmation prompt (requires --account)")
	return o
}

func runFlags(fs *flag.FlagSet) *runOptions {
	o := &runOptions{}
	fs.StringVar(&o.workDir, "workdir", "", "default working directory (default: home directory)")
	fs.BoolVar(&o.allowRoot, "allow-root", false, "allow running as root")
	fs.BoolVar(&o.takeover, "takeover", false, "interrupt active commands in Mochy desktop to take over this machine")
	fs.BoolVar(&o.verbose, "v", false, "log protocol-level operations (resolve, stat, readdir, ...)")
	fs.BoolVar(&o.verbose, "verbose", false, "alias for -v")
	return o
}

// signalContext is cancelled by the first SIGINT/SIGTERM, which stops
// commands and reports them back; a second one exits at once, in case that
// shutdown hangs.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigs
		newUI(os.Stderr).interrupted()
		cancel()
		<-sigs
		fmt.Fprintln(os.Stderr, "mochy: forced exit")
		os.Exit(130)
	}()
	return ctx, func() {
		signal.Stop(sigs)
		cancel()
	}
}

// start connects, pairing first when there is no pairing for the server:
// never paired, revoked, or --server names another one. Everything that would
// stop the run is checked before pairing, so a pairing is never left unused.
func start(ctx context.Context, server string, popts pairOptions, ropts runOptions) error {
	if server != "" {
		var err error
		if server, err = normalizeServer(server); err != nil {
			return err
		}
	}
	if err := popts.check(); err != nil {
		return err
	}
	workDir, lock, err := prepareRun(ctx, ropts)
	if err != nil {
		return err
	}
	defer lock.Close()
	pprofSrv, err := startPprofFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	defer pprofSrv.Close()
	cfg, key, err := loadConfig()
	switch {
	case err == nil && (server == "" || server == cfg.Server):
		return serveFunc(ctx, cfg, key, workDir, ropts.verbose)
	case err != nil && !errors.Is(err, errNotPaired):
		return err
	}
	if server == "" {
		server = cfg.Server
	}
	if server == "" {
		return errors.New("not paired yet: copy the install command from Settings → Devices on the web, or run mochy --server <url>")
	}
	if cfg, key, err = pair(ctx, server, popts); err != nil {
		return err
	}
	u := newUI(os.Stdout)
	u.printf("%s\n", u.dim("Next time, just run: ")+u.bold("mochy")) // the banner opens with a blank line
	return serveFunc(ctx, cfg, key, workDir, ropts.verbose)
}

func runCmd(ctx context.Context, opts runOptions) error {
	workDir, lock, err := prepareRun(ctx, opts)
	if err != nil {
		return err
	}
	defer lock.Close()
	pprofSrv, err := startPprofFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	defer pprofSrv.Close()
	cfg, key, err := loadConfig()
	if err != nil {
		return err
	}
	return serveFunc(ctx, cfg, key, workDir, opts.verbose)
}

// prepareRun refuses root, takes the single-instance lock (asking Mochy
// desktop to yield when it holds the shared dir) and resolves the working
// directory.
func prepareRun(ctx context.Context, opts runOptions) (string, *os.File, error) {
	if isPrivileged() && !opts.allowRoot {
		return "", nil, errors.New("refusing to run as root or administrator: agents would get full control of this computer (use --allow-root to override)")
	}
	workDir := opts.workDir
	var err error
	if workDir == "" {
		if workDir, err = os.UserHomeDir(); err != nil {
			return "", nil, err
		}
	}
	if workDir, err = filepath.Abs(workDir); err != nil {
		return "", nil, err
	}
	if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
		return "", nil, fmt.Errorf("workdir %s is not a directory", workDir)
	}
	lock, err := lockConfigWithYield(ctx, opts.takeover)
	if err != nil {
		return "", nil, err
	}
	return workDir, lock, nil
}

// serve keeps this machine connected until ctx ends or the server stops it.
// A revoked machine forgets its pairing, so running again pairs anew; a
// server that speaks another protocol leaves the pairing alone.
func serve(ctx context.Context, cfg *config, key ed25519.PrivateKey, workDir string, verbose bool) error {
	logger := newLogger(os.Stderr, verbose)
	c, err := newClient(ctx, cfg, key, workDir, logger)
	if err != nil {
		return err
	}
	banner(newUI(os.Stderr), logger, cfg, c.shell, workDir)
	err = c.run(ctx)
	if ctx.Err() != nil {
		logger.Info("disconnected")
	}
	if errors.Is(err, errRevoked) {
		if clearErr := clearPairing(cfg.MachineID); clearErr != nil {
			return fmt.Errorf("%w (forgetting the pairing failed: %v)", err, clearErr)
		}
	}
	return err
}

func status() error {
	cfg, _, err := loadConfig()
	if err != nil && !errors.Is(err, errNotPaired) {
		return err
	}
	dir, _ := configDir() // display only; empty dir is shown as blank in status table
	u := newUI(os.Stdout)
	id := cfg.MachineID
	if id == "" {
		id = u.yellow("(not paired)")
	}
	for _, row := range [][2]string{{"server", cfg.Server}, {"device", cfg.Name}, {"id", id}, {"config", dir}, {"version", version}} {
		if row[1] != "" { // unpaired: no device name, maybe no server yet
			u.field(row[0], row[1])
		}
	}
	return nil
}

// banner tells whoever runs this window what it is doing, the warning first:
// a block on a terminal, one log record elsewhere.
func banner(u *ui, logger interface{ Info(string, ...any) }, cfg *config, shell, workDir string) {
	if !u.tty {
		logger.Info("starting", "version", version, "server", cfg.Server, "machine", cfg.MachineID,
			"name", cfg.Name, "shell", shell, "workdir", workDir)
		logger.Info("agents in conversations that mount this machine can run any command as this user; interrupt to disconnect",
			"user", currentUser())
		return
	}
	u.printf("\n%s %s\n\n", u.bold("mochy"), u.dim(version))
	u.field("server", u.cyan(cfg.Server))
	u.field("device", fmt.Sprintf("%s %s", cfg.Name, u.dim("("+cfg.MachineID+")")))
	u.field("shell", shell)
	u.field("workdir", workDir)
	u.printf("\n%s%s%s%s\n", u.warnMark(), u.yellow("Agents in conversations that mount this machine can run any command as "),
		u.style("1;93", currentUser()), u.yellow("."))
	u.printf("  %s\n\n", u.dim("Press Ctrl-C or close this window to disconnect."))
}

func currentUser() string {
	for _, k := range []string{"USER", "USERNAME"} { // USERNAME on Windows
		if u := os.Getenv(k); u != "" {
			return u
		}
	}
	return fmt.Sprintf("uid %d", os.Geteuid())
}
