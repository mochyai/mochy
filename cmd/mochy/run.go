package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

// client runs the calls of one paired machine. Calls and commands outlive
// connections: a dropped connection stops nothing, and the Executor sends
// what is not acked on the next one.
type client struct {
	cfg      *config
	key      ed25519.PrivateKey
	exec     *hostexec.Executor
	logger   *slog.Logger
	hostname string
	shell    string
	workDir  string // the root of the commands' world, reported in the hello
}

func newClient(ctx context.Context, cfg *config, key ed25519.PrivateKey, workDir string, logger *slog.Logger) (*client, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	sh := hostexec.DiscoverShell()
	env, err := hostexec.LoginEnv(ctx, sh, os.Environ())
	if err != nil {
		logger.Warn("login shell environment unavailable; commands get this process's environment", "err", err)
	}
	x, err := hostexec.New(hostexec.Config{Dir: filepath.Join(dir, stateDir), Root: workDir, Shell: sh, Env: env, Log: logger, LogCalls: true, Clock: wallclock.Clock{}})
	if err != nil {
		return nil, err
	}
	hostname, _ := os.Hostname()
	return &client{
		cfg: cfg, key: key, exec: x, logger: logger, hostname: hostname, shell: x.Shell(), workDir: workDir,
	}, nil
}

// stateDir holds the commands' records and output under the config dir.
const stateDir = "exec"

// run keeps a connection open, reconnecting with jittered exponential
// backoff, until ctx ends or the server closes for a reason reconnecting
// cannot fix. Either way every command is stopped before it returns.
func (c *client) run(ctx context.Context) error {
	return mapRunError(wsclient.Run(ctx, wsclient.Config{
		Server:        c.cfg.Server,
		MachineID:     c.cfg.MachineID,
		Key:           c.key,
		Exec:          c.exec,
		WorkDir:       c.workDir,
		Hostname:      c.hostname,
		ClientVersion: version,
		Logger:        c.logger,
		Clock:         wallclock.Clock{},
	}))
}

func mapRunError(err error) error {
	switch {
	case errors.Is(err, wsclient.ErrRevoked):
		return errRevoked
	case errors.Is(err, wsclient.ErrReplaced):
		return errReplaced
	case errors.Is(err, wsclient.ErrProtocol):
		return errProtocol
	default:
		return err
	}
}
