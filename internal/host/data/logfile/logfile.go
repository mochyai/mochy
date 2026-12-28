// Package logfile is the server's log file: appended to, and moved aside
// under a timestamped name when it would pass its size, keeping a bounded
// number of backups for a bounded age. It keeps the old server's
// lumberjack layout and defaults (cmd/server/main.go:89-117, conf.go Log).
package logfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Config is the file and its rotation. A zero size, count or age takes the
// default through WithDefaults, as the old loader did; a negative count or
// age is no limit, as in lumberjack.
type Config struct {
	Path       string
	MaxSizeMB  int
	MaxBackups int
	MaxAgeDays int
}

// The old server's rotation defaults.
const (
	DefaultMaxSizeMB  = 100
	DefaultMaxBackups = 3
	DefaultMaxAgeDays = 28
)

// WithDefaults is c with its unset limits at their defaults. A size of 0
// or less is the default too: lumberjack rotated on every write below 0,
// a fault not kept.
func (c Config) WithDefaults() Config {
	if c.MaxSizeMB <= 0 {
		c.MaxSizeMB = DefaultMaxSizeMB
	}
	if c.MaxBackups == 0 {
		c.MaxBackups = DefaultMaxBackups
	}
	if c.MaxAgeDays == 0 {
		c.MaxAgeDays = DefaultMaxAgeDays
	}
	return c
}

// Validate refuses an empty path.
func (c Config) Validate() error {
	if c.Path == "" {
		return errors.New("logfile: path is empty")
	}
	return nil
}

// stamp is the backup name's time, UTC as lumberjack wrote it.
const stamp = "2006-01-02T15-04-05.000"

// File is an io.WriteCloser safe for concurrent writes.
type File struct {
	cfg      Config
	maxBytes int64
	now      func() time.Time

	mu     sync.Mutex
	f      *os.File
	size   int64
	closed bool
}

// Open opens c.Path for appending, creating it and its directory private
// to the user. c is used as given: call WithDefaults first. MaxBackups or
// MaxAgeDays 0 or less keeps every backup. clk names and ages the backups.
func Open(c Config, clk kernel.Clock) (*File, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return open(c, int64(c.MaxSizeMB)<<20, clk.Now)
}

func open(c Config, maxBytes int64, now func() time.Time) (*File, error) {
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return nil, fmt.Errorf("logfile: %w", err)
	}
	l := &File{cfg: c, maxBytes: maxBytes, now: now}
	if err := l.openFile(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *File) openFile() error {
	f, err := os.OpenFile(l.cfg.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("logfile: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("logfile: %w", err)
	}
	l.f, l.size = f, fi.Size()
	return nil
}

// Write rotates first when p would take a non-empty file past the size
// limit; p itself is never split. If a prior rotation failed and left l.f nil,
// Write reopens the log file automatically instead of failing permanently.
func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, os.ErrClosed
	}
	if l.f == nil {
		if err := l.openFile(); err != nil {
			return 0, err
		}
	}
	if l.size > 0 && l.size+int64(len(p)) > l.maxBytes {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// Close is safe to call more than once.
func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

func (l *File) rotate() error {
	closeErr := l.f.Close()
	l.f = nil
	if closeErr != nil {
		_ = l.openFile() // best-effort recovery; Write retries if reopen also fails
		return fmt.Errorf("logfile: %w", closeErr)
	}
	dir, prefix, ext := l.parts()
	backup := filepath.Join(dir, prefix+l.now().UTC().Format(stamp)+ext)
	if err := os.Rename(l.cfg.Path, backup); err != nil {
		_ = l.openFile() // best-effort recovery so logging resumes if the original file is still writable
		return fmt.Errorf("logfile: %w", err)
	}
	if err := l.openFile(); err != nil {
		return err
	}
	l.prune(dir, prefix, ext)
	return nil
}

// parts splits the path into its directory, the backup prefix
// ("name-") and the extension.
func (l *File) parts() (dir, prefix, ext string) {
	dir = filepath.Dir(l.cfg.Path)
	base := filepath.Base(l.cfg.Path)
	ext = filepath.Ext(base)
	return dir, strings.TrimSuffix(base, ext) + "-", ext
}

// prune removes the backups past MaxBackups (oldest first) and those older
// than MaxAgeDays. A failure leaves the files for the next rotation.
func (l *File) prune(dir, prefix, ext string) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type backup struct {
		name string
		at   time.Time
	}
	var bs []backup
	for _, e := range es {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ext) {
			continue
		}
		at, err := time.Parse(stamp, strings.TrimSuffix(strings.TrimPrefix(name, prefix), ext))
		if err != nil {
			continue
		}
		bs = append(bs, backup{name, at})
	}
	slices.SortFunc(bs, func(a, b backup) int { return b.at.Compare(a.at) })
	cutoff := l.now().Add(-time.Duration(l.cfg.MaxAgeDays) * 24 * time.Hour)
	for i, b := range bs {
		if (l.cfg.MaxBackups > 0 && i >= l.cfg.MaxBackups) || (l.cfg.MaxAgeDays > 0 && b.at.Before(cutoff)) {
			_ = os.Remove(filepath.Join(dir, b.name))
		}
	}
}
