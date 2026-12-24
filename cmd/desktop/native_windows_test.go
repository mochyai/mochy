//go:build windows

package main

import (
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestAwakeHoldsSystemRequiredWhileOn(t *testing.T) {
	var a awake
	t.Cleanup(func() { _ = a.set(false) }) // ensure power request is released even if an assertion fails

	if err := a.set(true); err != nil {
		t.Fatalf("awake set(true): %v", err)
	}
	if a.handle == 0 {
		t.Fatal("awake handle is zero while held")
	}
	first := a.handle
	if err := a.set(true); err != nil {
		t.Fatalf("repeated awake set(true): %v", err)
	}
	if a.handle != first {
		t.Fatalf("repeated set(true) replaced handle: got %v, want %v", a.handle, first)
	}
	if err := a.set(false); err != nil {
		t.Fatalf("awake set(false): %v", err)
	}
	if a.handle != 0 {
		t.Fatalf("awake handle = %v after set(false), want 0", a.handle)
	}
	if err := a.set(false); err != nil {
		t.Fatalf("repeated awake set(false): %v", err)
	}
}

func TestWndProcSessionEndingTransitions(t *testing.T) {
	prev := endingSession.Swap(false)
	t.Cleanup(func() { endingSession.Store(prev) })

	if ret, handled := interceptWndProc(0, wmQueryEndSession, 0, 0); ret != 0 || handled {
		t.Fatalf("WM_QUERYENDSESSION = (%d, %v), want (0, false)", ret, handled)
	}
	if !endingSession.Load() {
		t.Fatal("endingSession = false after WM_QUERYENDSESSION, want true")
	}

	if ret, handled := interceptWndProc(0, wmEndSession, 0, 0); ret != 0 || !handled {
		t.Fatalf("WM_ENDSESSION(0) = (%d, %v), want (0, true)", ret, handled)
	}
	if endingSession.Load() {
		t.Fatal("endingSession = true after cancelled WM_ENDSESSION(0), want false")
	}

	if ret, handled := interceptWndProc(0, wmEndSession, 1, 0); ret != 0 || handled {
		t.Fatalf("WM_ENDSESSION(1) = (%d, %v), want (0, false)", ret, handled)
	}
	if !endingSession.Load() {
		t.Fatal("endingSession = false after WM_ENDSESSION(1), want true")
	}
	if grace, ok := sessionEnding(); !ok || grace != windowsSessionDrainGrace {
		t.Fatalf("sessionEnding() = (%v, %v), want (%v, true)", grace, ok, windowsSessionDrainGrace)
	}
}

func TestWindowPlacementRoundTrip(t *testing.T) {
	want := w32.WINDOWPLACEMENT{
		Length:  uint32(unsafe.Sizeof(w32.WINDOWPLACEMENT{})),
		Flags:   2,
		ShowCmd: w32.SW_SHOWMAXIMIZED,
		PtMinPosition: w32.POINT{
			X: -1,
			Y: -1,
		},
		PtMaxPosition: w32.POINT{
			X: -8,
			Y: -8,
		},
		RcNormalPosition: w32.RECT{
			Left:   100,
			Top:    120,
			Right:  1300,
			Bottom: 920,
		},
	}
	got, ok := decodePlacement(encodePlacement(want))
	if !ok {
		t.Fatal("decodePlacement returned ok=false")
	}
	if got != want {
		t.Fatalf("round-trip placement = %+v, want %+v", got, want)
	}

	minimized := want
	minimized.ShowCmd = w32.SW_SHOWMINIMIZED
	got, ok = decodePlacement(encodePlacement(minimized))
	if !ok {
		t.Fatal("decodePlacement(minimized) returned ok=false")
	}
	if got.ShowCmd != w32.SW_SHOWNORMAL {
		t.Fatalf("minimized ShowCmd = %d, want SW_SHOWNORMAL (%d)", got.ShowCmd, w32.SW_SHOWNORMAL)
	}

	if _, ok := decodePlacement([]byte{1, 2, 3}); ok {
		t.Fatal("decodePlacement accepted truncated bytes")
	}
	degenerate := want
	degenerate.RcNormalPosition.Right = degenerate.RcNormalPosition.Left
	if _, ok := decodePlacement(encodePlacement(degenerate)); ok {
		t.Fatal("decodePlacement accepted zero-width rect")
	}
}
