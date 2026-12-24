//go:build darwin || linux || windows

package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/mochyai/mochy/internal/host/data/logfile"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/obs"
)

func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%w: log level %q (debug, info, warn or error)", domain.ErrInvalidConfig, s)
}

func validateLogFormat(s string) error {
	switch strings.ToLower(s) {
	case "", "text", "json":
		return nil
	}
	return fmt.Errorf("%w: log format %q (text or json)", domain.ErrInvalidConfig, s)
}

func parseLogOptions(level, format string) (slog.Level, bool, error) {
	lvl, err := parseLogLevel(level)
	if err != nil {
		return 0, false, err
	}
	if err := validateLogFormat(format); err != nil {
		return 0, false, err
	}
	return lvl, strings.EqualFold(format, "json"), nil
}

func newLogHandler(w io.Writer, lvl slog.Level, asJSON bool) slog.Handler {
	opts := &slog.HandlerOptions{Level: lvl}
	if asJSON {
		return obs.NewLogHandler(slog.NewJSONHandler(w, opts))
	}
	return obs.NewLogHandler(slog.NewTextHandler(w, opts))
}

// logTee writes every record to the rotated log file first and mirrors it
// best-effort to stderr. Under the Windows GUI subsystem (-H=windowsgui),
// os.Stderr has no valid console handle when launched from Explorer or the
// Start Menu, which would make io.MultiWriter abort before reaching the file.
type logTee struct {
	file    io.Writer
	console io.Writer
}

func (t logTee) Write(p []byte) (int, error) {
	n, err := t.file.Write(p)
	if t.console != nil {
		_, _ = t.console.Write(p) // best-effort: GUI subsystem may have no stderr handle
	}
	return n, err
}

// openLog adds the rotated file logs/desktop.log of the state directory to
// stderr and makes it the default slog output, with the server's rotation
// defaults. A second launch that hands off appends its report there too.
func openLog(stateDir, level, format string) (close func() error, err error) {
	lvl, asJSON, err := parseLogOptions(level, format)
	if err != nil {
		return nil, err
	}
	path := logFile(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := logfile.Open(logfile.Config{Path: path}.WithDefaults(), wallclock.Clock{})
	if err != nil {
		return nil, err
	}
	stderr = logTee{file: f, console: os.Stderr}
	slog.SetDefault(slog.New(newLogHandler(stderr, lvl, asJSON)))
	return f.Close, nil
}

// logFile is the state directory's log, absolute when the directory is.
func logFile(stateDir string) string {
	return filepath.Join(stateDir, "logs", "desktop.log")
}
