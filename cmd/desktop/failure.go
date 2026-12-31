//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/signal"
)

// stopOutcome decides how a windowed launch ends after serve returns
// stopReason and err. A stop nobody asked for shows the failure dialog and
// exits non-zero. Once shutdown was requested (user quit, session end,
// signal, or windows ending), no modal dialog blocks exit; an overrun drain
// (StopDeadline) or a cleanly interrupted boot ends with status 0 while the
// log keeps the reason, whereas real teardown/storage errors preserve a
// non-zero exit status.
func (w *windows) stopOutcome(stopReason domain.StopReason, err error) (showDialog bool, exitErr error) {
	if err == nil {
		return false, nil
	}
	if !w.over() && !w.quitting() {
		return true, err
	}
	if (stopReason == domain.StopDeadline && onlyErrors(err, isDeadlineError)) || cleanBootInterrupt(err) {
		return false, nil
	}
	return false, err
}

func isDeadlineError(err error) bool {
	return errors.Is(err, signal.ErrPastDeadline) || errors.Is(err, context.DeadlineExceeded)
}

func cleanBootInterrupt(err error) bool {
	return errors.Is(err, app.ErrBootInterrupted) && onlyErrors(err, func(e error) bool {
		return errors.Is(e, app.ErrBootInterrupted) || errors.Is(e, context.Canceled)
	})
}

// onlyErrors reports whether err is non-nil and every leaf error inside it
// satisfies match, recursing through wrapped and joined error trees.
func onlyErrors(err error, match func(error) bool) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		if len(errs) == 0 {
			return false
		}
		for _, e := range errs {
			if !onlyErrors(e, match) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		if inner := wrapped.Unwrap(); inner != nil {
			return onlyErrors(inner, match)
		}
	}
	return match(err)
}

// fail tells the person why Mochy stopped, or could not start when the
// page was never served, offering its log, and returns once they dismissed
// it; a failure before the application started waits for it, and once the
// windows ended there is nothing to show it on. It runs off the main
// thread.
func (w *windows) fail(reason string) {
	loc := w.currentLocale()
	cp := copyForLocale(loc)
	title := cp.FailStoppedTitle
	if !w.ready() {
		title = cp.FailStartTitle
	}
	select {
	case <-w.started:
		showFailure(w.app, title, reason, w.logFile, loc)
	case <-w.ended:
	}
}

// failAlone tells the person why Mochy could not start when no windows
// ran, then exits with code: on macOS the application ends the process
// when it quits.
func failAlone(reason, logFile string, code int, loc desktopLocale) {
	cp := copyForLocale(loc)
	opts := application.Options{
		Name:                        "Mochy",
		DisableDefaultSignalHandler: true,
	}
	configureAppOptions(&opts, "")
	a := application.New(opts)
	a.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go func() {
			showFailure(a, cp.FailStartTitle, reason, logFile, loc)
			os.Exit(code)
		}()
	})
	if err := a.Run(); err != nil {
		fmt.Fprintf(stderr, "desktop: failure dialog: %v\n", err)
	}
	os.Exit(code)
}

// showFailure shows title and reason in a failure dialog on a, with a button
// that shows logFile in the file manager, and waits until it is dismissed.
// On Windows, Wails routes only Question dialogs through TaskDialogIndirect
// (supporting custom "Show Log" and "Quit" buttons), whereas Error dialogs
// fall back to an OK-only MessageBox.
func showFailure(a *application.App, title, reason, logFile string, loc desktopLocale) {
	cp := copyForLocale(loc)
	done := make(chan struct{})
	var once sync.Once
	dismiss := func() { once.Do(func() { close(done) }) }
	var d *application.MessageDialog
	if runtime.GOOS == "windows" {
		d = a.Dialog.Question()
	} else {
		d = a.Dialog.Error()
	}
	d.SetTitle(title).SetMessage(reason)
	d.AddButton(cp.ShowLog).OnClick(func() {
		showLog(a, logFile)
		dismiss()
	})
	quit := d.AddButton(cp.Quit).OnClick(dismiss)
	d.SetDefaultButton(quit)
	d.SetCancelButton(quit)
	d.Show()
	if runtime.GOOS == "windows" {
		// Show runs synchronously on Windows; unblock done even if a fallback
		// dialog returned without matching a button callback.
		dismiss()
	}
	<-done
}

// showLog selects logFile in the file manager.
func showLog(a *application.App, logFile string) {
	if err := a.Env.OpenFileManager(logFile, true); err != nil {
		fmt.Fprintf(stderr, "desktop: show log: %v\n", err)
	}
}
