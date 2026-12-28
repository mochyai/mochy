// Package hostui is the seam to the screen of the server's own host: what
// the server can do for the person sitting at it that a page in a window
// without browser chrome cannot do for itself, such as opening a link in
// the default browser, keeping a file in the downloads folder, posting a
// notification and showing a file in the file manager. Only a deployment
// whose pages are shown on its own host has a UI; elsewhere the browsers do
// these things themselves. Screen is a UI behind the rules every caller
// keeps.
package hostui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
)

// Access is whether the host lets the server post notifications.
type Access string

const (
	AccessDefault Access = "default" // not asked yet
	AccessGranted Access = "granted"
	AccessDenied  Access = "denied"
	// AccessUnsupported: the host cannot post notifications at all.
	AccessUnsupported Access = "unsupported"
)

// Notice is one notification. Path is the page a click opens; Tag replaces
// an earlier notice with the same tag.
type Notice struct {
	Title, Body, Tag, Path string
}

// UI acts on the host's screen. It only does what it is asked; Screen
// checks the request first.
type UI interface {
	// OpenURL opens an absolute http(s) URL in the default browser.
	OpenURL(ctx context.Context, url string) error
	// SaveDownload keeps r in the downloads folder as a file named like
	// name.
	SaveDownload(ctx context.Context, name string, r io.Reader) error
	// Notify posts n. Clicking it brings a window forward and opens n.Path.
	Notify(ctx context.Context, n Notice) error
	NotificationAccess(ctx context.Context) (Access, error)
	// RequestNotificationAccess asks the person once; later calls answer
	// what they chose.
	RequestNotificationAccess(ctx context.Context) (Access, error)
	// Reveal shows the absolute path in the file manager.
	Reveal(ctx context.Context, path string) error
	// OpenPath opens the absolute path with its default application.
	OpenPath(ctx context.Context, path string) error
}

// ErrRequest is a request the screen refuses as given.
var ErrRequest = errors.New("hostui: invalid request")

// Screen is ui behind the rules: only web URLs open, so nothing launches
// an app or a file through a link; a notification has a title and opens a
// page of this server, never another site; files are named by absolute
// paths on the host.
type Screen struct{ ui UI }

func NewScreen(ui UI) *Screen { return &Screen{ui: ui} }

func (s *Screen) OpenURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: only an absolute http or https URL opens", ErrRequest)
	}
	return s.ui.OpenURL(ctx, u.String())
}

func (s *Screen) SaveDownload(ctx context.Context, name string, r io.Reader) error {
	return s.ui.SaveDownload(ctx, name, r)
}

func (s *Screen) Notify(ctx context.Context, n Notice) error {
	if strings.TrimSpace(n.Title) == "" {
		return fmt.Errorf("%w: a notification needs a title", ErrRequest)
	}
	if !strings.HasPrefix(n.Path, "/") || strings.HasPrefix(n.Path, "//") || strings.Contains(n.Path, `\`) {
		return fmt.Errorf("%w: a notification opens a page of this server", ErrRequest)
	}
	return s.ui.Notify(ctx, n)
}

func (s *Screen) NotificationAccess(ctx context.Context) (Access, error) {
	return s.ui.NotificationAccess(ctx)
}

func (s *Screen) RequestNotificationAccess(ctx context.Context) (Access, error) {
	return s.ui.RequestNotificationAccess(ctx)
}

func (s *Screen) Reveal(ctx context.Context, path string) error {
	p, err := hostPath(path)
	if err != nil {
		return err
	}
	return s.ui.Reveal(ctx, p)
}

func (s *Screen) OpenPath(ctx context.Context, path string) error {
	p, err := hostPath(path)
	if err != nil {
		return err
	}
	return s.ui.OpenPath(ctx, p)
}

// hostPath is path cleaned, when it is absolute.
func hostPath(path string) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("%w: a file is named by its absolute path", ErrRequest)
	}
	return filepath.Clean(path), nil
}
