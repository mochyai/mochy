//go:build darwin || linux || windows

// Package wails is the hostui.UI of the desktop's own windows: the default
// browser, the file manager and default applications through the Wails
// application, downloads into the downloads folder, notifications through
// its notification service, and a click on one brought to the page as the
// same message its service worker posts.
package wails

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/kernel"
)

// openMessage is the message type a click on a notification sends the
// page; the frontend's systemNotification handles the same one from its
// service worker.
const openMessage = "mochy:notification-open"

// pathKey carries a notice's page in the notification's data.
const pathKey = "path"

var (
	errNoDownloads     = errors.New("hostui: no downloads folder")
	errNoNotifications = errors.New("hostui: notifications are not available on this host")
)

// UI is a hostui.UI over one Wails application.
type UI struct {
	app   *application.App
	notes *notifications.NotificationService
	// downloads is the downloads folder, empty when there is none.
	downloads string
	// front brings a window forward, opening one when there is none, and
	// returns it; the windows are the shell's.
	front func() application.Window
	log   *slog.Logger
	// started is set once the notification service is up; without it
	// (no bundle identifier, no session bus) notifications are
	// unsupported and the rest still works.
	started atomic.Bool
	// asked is set once the person was asked for notification access in
	// this process: the system reports only granted or not, and not
	// granted after asking is a refusal.
	asked atomic.Bool
}

var _ hostui.UI = (*UI)(nil)

// New is the UI of app, keeping downloads in the folder downloads and
// bringing windows forward with front. It registers on app the service
// that starts notifications, so it is called before app runs.
func New(app *application.App, downloads string, front func() application.Window, log *slog.Logger) *UI {
	u := &UI{app: app, notes: notifications.New(), downloads: downloads, front: front, log: log}
	u.notes.OnNotificationResponse(u.clicked)
	app.RegisterService(application.NewService(&starter{u: u}))
	return u
}

// starter starts the notification service with the application. It is a
// type of its own so the application binds none of UI's methods for
// scripts.
type starter struct{ u *UI }

// ServiceStartup never fails the application: a host that cannot post
// notifications still opens links and keeps downloads.
func (s *starter) ServiceStartup(ctx context.Context, opts application.ServiceOptions) error {
	if err := s.u.notes.ServiceStartup(ctx, opts); err != nil {
		s.u.log.Warn("hostui: notifications unavailable", "err", err)
		return nil
	}
	s.u.started.Store(true)
	return nil
}

func (s *starter) ServiceShutdown() error {
	if !s.u.started.Load() {
		return nil
	}
	return s.u.notes.ServiceShutdown()
}

func (u *UI) OpenURL(_ context.Context, url string) error {
	return u.app.Browser.OpenURL(url)
}

func (u *UI) SaveDownload(_ context.Context, name string, r io.Reader) error {
	if u.downloads == "" {
		return errNoDownloads
	}
	return saveIn(u.downloads, name, r)
}

func (u *UI) Reveal(_ context.Context, path string) error {
	return u.app.Env.OpenFileManager(path, true)
}

func (u *UI) OpenPath(_ context.Context, path string) error {
	return u.app.Browser.OpenFile(path)
}

func (u *UI) Notify(_ context.Context, n hostui.Notice) error {
	if !u.started.Load() {
		return errNoNotifications
	}
	id := n.Tag
	if id == "" {
		id = kernel.RandomHex(8)
	}
	return u.notes.SendNotification(notifications.NotificationOptions{
		ID: id, Title: n.Title, Body: n.Body, Data: map[string]any{pathKey: n.Path},
	})
}

func (u *UI) NotificationAccess(context.Context) (hostui.Access, error) {
	if !u.started.Load() {
		return hostui.AccessUnsupported, nil
	}
	ok, err := u.notes.CheckNotificationAuthorization()
	return u.access(ok), err
}

func (u *UI) RequestNotificationAccess(context.Context) (hostui.Access, error) {
	if !u.started.Load() {
		return hostui.AccessUnsupported, nil
	}
	ok, err := u.notes.RequestNotificationAuthorization()
	if err == nil {
		u.asked.Store(true)
	}
	return u.access(ok), err
}

func (u *UI) access(granted bool) hostui.Access {
	switch {
	case granted:
		return hostui.AccessGranted
	case u.asked.Load():
		return hostui.AccessDenied
	default:
		return hostui.AccessDefault
	}
}

// clicked brings a window forward and has its page open the notice's
// path.
func (u *UI) clicked(r notifications.NotificationResult) {
	if r.Error != nil {
		u.log.Warn("hostui: notification response", "err", r.Error)
		return
	}
	w := u.front()
	path, ok := r.Response.UserInfo[pathKey].(string)
	if w == nil || !ok || path == "" {
		return // no page yet, or a notice that opens none
	}
	script, err := openScript(path)
	if err != nil {
		u.log.Warn("hostui: notification path", "err", err)
		return
	}
	w.ExecJS(script)
}

// openScript dispatches openMessage for path to the page as a message of
// its own origin.
func openScript(path string) (string, error) {
	data, err := json.Marshal(map[string]string{"type": openMessage, "path": path})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("window.dispatchEvent(new MessageEvent('message',{origin:location.origin,data:%s}))", data), nil
}
