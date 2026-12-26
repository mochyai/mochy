package hostui_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/hostui"
)

// screen is a hostui.UI that records what reached it.
type screen struct {
	opened, revealed, launched []string
	saved                      map[string]string
	notices                    []hostui.Notice
	access                     hostui.Access
	asked                      int
}

func (s *screen) OpenURL(_ context.Context, u string) error {
	s.opened = append(s.opened, u)
	return nil
}

func (s *screen) SaveDownload(_ context.Context, name string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if s.saved == nil {
		s.saved = map[string]string{}
	}
	s.saved[name] = string(b)
	return nil
}

func (s *screen) Notify(_ context.Context, n hostui.Notice) error {
	s.notices = append(s.notices, n)
	return nil
}

func (s *screen) NotificationAccess(context.Context) (hostui.Access, error) { return s.access, nil }

func (s *screen) RequestNotificationAccess(context.Context) (hostui.Access, error) {
	s.asked++
	s.access = hostui.AccessGranted
	return s.access, nil
}

func (s *screen) Reveal(_ context.Context, p string) error {
	s.revealed = append(s.revealed, p)
	return nil
}

func (s *screen) OpenPath(_ context.Context, p string) error {
	s.launched = append(s.launched, p)
	return nil
}

func newScreen() (*hostui.Screen, *screen) {
	sc := &screen{access: hostui.AccessDefault}
	return hostui.NewScreen(sc), sc
}

// Only an absolute http or https URL opens; anything else could launch an
// app or a file.
func TestScreenOpensOnlyWebURLs(t *testing.T) {
	ctx := context.Background()
	s, sc := newScreen()
	for _, ok := range []string{"https://example.com/a?b=c#d", "http://127.0.0.1:2000/blob/x?sig=1"} {
		if err := s.OpenURL(ctx, ok); err != nil {
			t.Fatalf("OpenURL(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "vscode://x", "/relative", "https://", "mailto:a@b.c", "%zz"} {
		if err := s.OpenURL(ctx, bad); !errors.Is(err, hostui.ErrRequest) {
			t.Fatalf("OpenURL(%q) = %v; want ErrRequest", bad, err)
		}
	}
	if len(sc.opened) != 2 {
		t.Fatalf("opened %v; want the two web URLs", sc.opened)
	}
}

// A notification has a title and opens a page of this server.
func TestScreenNotifiesWithAPageOfThisServer(t *testing.T) {
	ctx := context.Background()
	s, sc := newScreen()
	n := hostui.Notice{Title: "Done", Body: "b", Tag: "run-1", Path: "/chat/s1"}
	if err := s.Notify(ctx, n); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []hostui.Notice{
		{Title: " ", Path: "/chat"},
		{Title: "t", Path: ""},
		{Title: "t", Path: "https://evil.example"},
		{Title: "t", Path: "//evil.example/x"},
		{Title: "t", Path: `/\evil.example`},
		{Title: "t", Path: "chat"},
	} {
		if err := s.Notify(ctx, bad); !errors.Is(err, hostui.ErrRequest) {
			t.Fatalf("Notify(%+v) = %v; want ErrRequest", bad, err)
		}
	}
	if len(sc.notices) != 1 || sc.notices[0] != n {
		t.Fatalf("notices %+v; want only %+v", sc.notices, n)
	}
}

// A file on the host is named by its absolute path, cleaned; a relative
// one has no meaning on the host and reaches nothing.
func TestScreenNamesFilesByAbsolutePath(t *testing.T) {
	ctx := context.Background()
	s, sc := newScreen()
	base := t.TempDir()
	sep := string(filepath.Separator)
	notes := base + sep + "project" + sep + ".." + sep + "notes.md"
	report := filepath.Join(base, "report.pdf")
	if err := s.Reveal(ctx, notes); err != nil {
		t.Fatal(err)
	}
	if err := s.OpenPath(ctx, report); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "notes.md", "./a", "~/a", filepath.Join(base, "a\x00b")} {
		if err := s.Reveal(ctx, bad); !errors.Is(err, hostui.ErrRequest) {
			t.Fatalf("Reveal(%q) = %v; want ErrRequest", bad, err)
		}
		if err := s.OpenPath(ctx, bad); !errors.Is(err, hostui.ErrRequest) {
			t.Fatalf("OpenPath(%q) = %v; want ErrRequest", bad, err)
		}
	}
	wantNotes := filepath.Join(base, "notes.md")
	if len(sc.revealed) != 1 || sc.revealed[0] != wantNotes || len(sc.launched) != 1 || sc.launched[0] != report {
		t.Fatalf("revealed %v, launched %v", sc.revealed, sc.launched)
	}
}

// Saving and notification access pass through.
func TestScreenPassesThrough(t *testing.T) {
	ctx := context.Background()
	s, sc := newScreen()
	if err := s.SaveDownload(ctx, "chat.png", strings.NewReader("png")); err != nil || sc.saved["chat.png"] != "png" {
		t.Fatalf("SaveDownload = %v; saved %v", err, sc.saved)
	}
	if a, err := s.NotificationAccess(ctx); err != nil || a != hostui.AccessDefault {
		t.Fatalf("access = %q, %v", a, err)
	}
	if a, err := s.RequestNotificationAccess(ctx); err != nil || a != hostui.AccessGranted || sc.asked != 1 {
		t.Fatalf("request = %q, %v, asked %d", a, err, sc.asked)
	}
}
