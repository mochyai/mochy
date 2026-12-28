package logfile

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// clock is a settable now for rotation names and age pruning.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func openTest(t *testing.T, path string, maxBytes int64, backups, ageDays int, c *clock) *File {
	t.Helper()
	f, err := open(Config{Path: path, MaxBackups: backups, MaxAgeDays: ageDays}, maxBytes, c.now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func write(t *testing.T, f *File, s string) {
	t.Helper()
	if n, err := f.Write([]byte(s)); err != nil || n != len(s) {
		t.Fatalf("Write(%q) = %d, %v", s, n, err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func backups(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "app-") {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

// The file is created with its directory, private to the user, and a
// reopen appends.
func TestCreatesAndAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	f := openTest(t, path, 1<<20, 3, 28, c)
	write(t, f, "one\n")
	_ = f.Close()
	f = openTest(t, path, 1<<20, 3, 28, c)
	write(t, f, "two\n")
	if got := read(t, path); got != "one\ntwo\n" {
		t.Fatalf("content %q", got)
	}
	if fi, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
}

// A write that would pass the size limit first moves the file aside under
// a timestamped name (the old lumberjack layout, name-time.ext) and
// starts a new one; the write itself goes whole into the new file.
func TestRotatesAtSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	f := openTest(t, path, 10, 3, 28, c)
	write(t, f, "12345678\n")
	write(t, f, "abc\n")
	if got := read(t, path); got != "abc\n" {
		t.Fatalf("current %q, want the write that rotated", got)
	}
	bs := backups(t, dir)
	if len(bs) != 1 || bs[0] != "app-2026-11-07T10-00-00.000.log" {
		t.Fatalf("backups %v", bs)
	}
	if got := read(t, filepath.Join(dir, bs[0])); got != "12345678\n" {
		t.Fatalf("backup %q", got)
	}
	// An existing file counts toward the limit after a reopen.
	_ = f.Close()
	c.t = c.t.Add(time.Second)
	f = openTest(t, path, 10, 3, 28, c)
	write(t, f, "1234567\n")
	if got := read(t, path); got != "1234567\n" || len(backups(t, dir)) != 2 {
		t.Fatalf("after reopen: current %q, backups %v", got, backups(t, dir))
	}
}

// Rotation keeps at most MaxBackups backups, the newest ones; 0 or less
// keeps all, as in lumberjack.
func TestKeepsMaxBackups(t *testing.T) {
	for _, tt := range []struct {
		keep, want int
	}{{2, 2}, {0, 4}, {-1, 4}} {
		dir := t.TempDir()
		c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
		f := openTest(t, filepath.Join(dir, "app.log"), 4, tt.keep, 0, c)
		for i := range 5 {
			c.t = c.t.Add(time.Minute)
			write(t, f, "abc"+string(rune('0'+i)))
		}
		bs := backups(t, dir)
		if len(bs) != tt.want {
			t.Fatalf("keep %d: backups %v, want %d", tt.keep, bs, tt.want)
		}
		if tt.keep > 0 && read(t, filepath.Join(dir, bs[len(bs)-1])) != "abc3" {
			t.Fatalf("keep %d: the newest backup was dropped: %v", tt.keep, bs)
		}
	}
}

// A MaxAgeDays of 0 or less drops no backup for its age, as in lumberjack.
func TestNegativeAgeKeepsOldBackups(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "app-2026-10-01T00-00-00.000.log")
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	f := openTest(t, filepath.Join(dir, "app.log"), 4, 0, -1, c)
	write(t, f, "abcd")
	write(t, f, "e")
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("a backup was dropped for its age with max age -1: %v", err)
	}
}

// Rotation drops backups older than MaxAgeDays by the time in their name;
// other files in the directory are left alone.
func TestDropsOldBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	old := filepath.Join(dir, "app-2026-10-01T00-00-00.000.log")
	other := filepath.Join(dir, "app-notes.log")
	for _, p := range []string{old, other} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	f := openTest(t, path, 4, 0, 28, c)
	write(t, f, "abcd")
	write(t, f, "e")
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("a backup 37 days old survived: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("an unrelated file was removed: %v", err)
	}
	if bs := backups(t, dir); len(bs) != 2 {
		t.Fatalf("backups %v, want the new one and app-notes.log", bs)
	}
}

func TestConfigValidate(t *testing.T) {
	for _, tt := range []struct {
		c  Config
		ok bool
	}{
		{Config{Path: "a.log"}, true},
		{Config{Path: "a.log", MaxSizeMB: -1, MaxBackups: -1, MaxAgeDays: -1}, true},
		{Config{}, false},
	} {
		if err := tt.c.Validate(); (err == nil) != tt.ok {
			t.Errorf("%+v: err %v", tt.c, err)
		}
	}
	if got := (Config{Path: "a"}).WithDefaults(); got.MaxSizeMB != 100 || got.MaxBackups != 3 || got.MaxAgeDays != 28 {
		t.Errorf("defaults %+v, want 100MB, 3 backups, 28 days", got)
	}
	// A size of 0 or less is the default (lumberjack rotated on every write
	// then); backups and age below 0 stay: no limit.
	if got := (Config{Path: "a", MaxSizeMB: -1, MaxBackups: -1, MaxAgeDays: -1}).WithDefaults(); got.MaxSizeMB != 100 || got.MaxBackups != -1 || got.MaxAgeDays != -1 {
		t.Errorf("negative %+v, want 100MB and no backup or age limit", got)
	}
}

// A rotation failure (such as Rename failing) must not leave the logger
// permanently broken with os.ErrClosed: once the condition clears, subsequent
// writes recover cleanly.
func TestRecoversAfterRotationFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	c := &clock{time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)}
	f := openTest(t, path, 8, 3, 28, c)
	write(t, f, "123456\n")

	// Pre-create a non-empty directory at the backup path so os.Rename fails.
	blocker := filepath.Join(dir, "app-2026-11-07T10-00-00.000.log")
	if err := os.MkdirAll(filepath.Join(blocker, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("trigger\n")); err == nil {
		t.Fatal("expected rotation failure while backup target is a non-empty directory")
	}

	// Clear the blocker and advance the clock; the next Write must recover
	// cleanly instead of returning os.ErrClosed.
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(time.Second)
	write(t, f, "recovered\n")
	if got := read(t, path); got != "recovered\n" {
		t.Fatalf("after recovery current log = %q, want %q", got, "recovered\n")
	}
	if bs := backups(t, dir); len(bs) != 1 || read(t, filepath.Join(dir, bs[0])) != "123456\n" {
		t.Fatalf("backups after recovery = %v", bs)
	}
}
