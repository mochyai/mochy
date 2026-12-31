//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
)

const (
	// runsEvery is how often the windows read how many runs are going, to
	// keep the system awake while there are any.
	runsEvery = 5 * time.Second
	// runsWait bounds one read of it.
	runsWait = 2 * time.Second
)

func (w *windows) quitting() bool {
	return w.ctx.Err() != nil
}

func (w *windows) drainGrace() time.Duration {
	return time.Duration(w.sessionGrace.Load())
}

// quit ends the windows after the server stopped; on macOS it ends the
// process.
func (w *windows) quit() {
	w.drained.Store(true)
	w.app.Quit()
}

// shouldQuit answers a quit from the menu, the Dock or the system. The
// first one the person starts is cancelled: it starts the drain, once they
// agreed, and the windows end when it is done. One the system starts to
// end the session is not, since cancelling it cancels the logout, restart
// or shutdown: the server drains here, within its own (or OS-capped) deadline,
// while the main thread waits, and the windows end with it.
func (w *windows) shouldQuit() bool {
	if w.drained.Load() {
		return true
	}
	if grace, ok := sessionEnding(); ok {
		if grace > 0 {
			w.sessionGrace.Store(int64(grace))
		}
		w.stop()
		<-w.stopped
		return true
	}
	w.requestQuit()
	return false
}

// requestQuit drains at once when no run is going, and otherwise asks the
// person first, since a drain interrupts the runs.
func (w *windows) requestQuit() {
	if w.quitting() {
		return // already draining
	}
	cp := copyForLocale(w.currentLocale())
	w.confirmIfBusy(
		cp.QuitConfirmTitle,
		cp.Quit,
		cp.QuitConfirmOne,
		cp.QuitConfirmMany,
		cp.QuitConfirmUnknown,
		w.drain,
	)
}

// confirmIfBusy runs onConfirm when no task is active. Otherwise it prompts
// with a Question dialog (Cancel default); cancelling or dismissing reverts
// any toggled menu items via syncMenus. Running-task probing executes off the
// UI thread so a slow local or remote probe never stalls the GUI event loop.
func (w *windows) confirmIfBusy(title, actionLabel, msgOne, msgMany, msgUnknown string, onConfirm func()) {
	if !w.asking.CompareAndSwap(false, true) {
		w.resyncMenus()
		return
	}
	go func() {
		n, err := w.running()
		if err != nil {
			fmt.Fprintf(stderr, "desktop: count running tasks: %v\n", err)
		}
		if err == nil && n == 0 {
			w.asking.Store(false)
			onConfirm()
			return
		}
		if w.quitting() {
			w.asking.Store(false)
			return
		}
		what := msgUnknown
		switch {
		case err != nil:
		case n == 1:
			what = msgOne
		default:
			what = fmt.Sprintf(msgMany, n)
		}
		cancelLabel := copyForLocale(w.currentLocale()).Cancel
		show := func() {
			w.resyncMenus()
			var answered atomic.Bool
			confirm := func() {
				if answered.CompareAndSwap(false, true) {
					go onConfirm()
				}
			}
			cancel := func() {
				if answered.CompareAndSwap(false, true) {
					w.resyncMenus()
				}
			}
			if w.showConfirm != nil {
				w.showConfirm(title, what, actionLabel, confirm, cancel)
			} else {
				d := w.app.Dialog.Question().SetTitle(title).SetMessage(what)
				d.AddButton(actionLabel).OnClick(confirm)
				stay := d.AddButton(cancelLabel).OnClick(cancel)
				d.SetDefaultButton(stay)
				d.SetCancelButton(stay)
				d.Show()
			}
			// Release asking once the modal has been dispatched: Wails v3 returns
			// asynchronously on macOS/Linux and drops Esc/window-close dismissals
			// without invoking any button callback, so holding asking past Show
			// would permanently block subsequent quit attempts.
			w.asking.Store(false)
		}
		w.post(show)
	}()
}

func (w *windows) resyncMenus() {
	w.mu.Lock()
	snap := w.lastMenu
	has := w.hasMenu
	w.mu.Unlock()
	if has {
		w.syncMenus(snap)
	}
}

// drain marks the process draining and schedules hiding all open windows on
// the main thread once. Safe from any goroutine (menu click, signal handler,
// or main thread): stopping first turns ready and pageURL false before the
// hide runs, so nothing queued afterward can show or open a window.
func (w *windows) drain() {
	w.stop()
	w.hideOnce.Do(func() { w.post(w.hideAll) })
}

func (w *windows) hideAll() {
	if w.app == nil {
		return
	}
	w.mu.Lock()
	save := w.saveFrame
	w.mu.Unlock()
	if save != nil {
		save()
	}
	for _, win := range w.app.Window.GetAll() {
		win.Hide()
	}
}

// keepAwake holds the system awake while runs go on, until the drain.
func (w *windows) keepAwake() {
	t := time.NewTicker(runsEvery)
	defer t.Stop()
	defer w.awake.hold(false)
	failing := false
	for {
		n, err := w.running()
		if err != nil {
			if !failing && !w.quitting() {
				fmt.Fprintf(stderr, "desktop: count running tasks: %v\n", err)
			}
			failing = true
		} else {
			failing = false
			w.awake.hold(n > 0)
		}
		select {
		case <-w.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// running is how many of the person's runs have not ended; zero before the
// server listens or when the remote executor has no active commands.
func (w *windows) running() (int, error) {
	w.mu.Lock()
	runs := w.runs
	w.mu.Unlock()
	if runs == nil {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(w.ctx, runsWait)
	defer cancel()
	return runs(ctx)
}
