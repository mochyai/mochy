//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestIsWaylandSession(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("GDK_BACKEND", "")
	if !isWaylandSession() {
		t.Fatal("expected wayland session when WAYLAND_DISPLAY is set")
	}
	t.Setenv("GDK_BACKEND", "x11")
	if isWaylandSession() {
		t.Fatal("GDK_BACKEND=x11 must override WAYLAND_DISPLAY")
	}
	t.Setenv("GDK_BACKEND", "wayland,x11")
	if !isWaylandSession() {
		t.Fatal("GDK_BACKEND=wayland,x11 should report wayland")
	}
}

func TestLinuxAwakeNoAppNoPanic(t *testing.T) {
	var a awake
	a.hold(true)
	a.hold(false)
}

func TestLinuxConfigureAppOptionsSeparatesFailureDialogID(t *testing.T) {
	var mainOpts application.Options
	configureAppOptions(&mainOpts, "/tmp/mochy-state")
	if mainOpts.Linux.ApplicationID != linuxDesktopAppID {
		t.Fatalf("main ApplicationID = %q, want %q", mainOpts.Linux.ApplicationID, linuxDesktopAppID)
	}
	var failOpts application.Options
	configureAppOptions(&failOpts, "")
	if failOpts.Linux.ApplicationID == linuxDesktopAppID || !strings.HasPrefix(failOpts.Linux.ApplicationID, linuxDesktopAppID+".err-") {
		t.Fatalf("failure ApplicationID = %q, want unique %q.err-<pid>", failOpts.Linux.ApplicationID, linuxDesktopAppID)
	}
}

func TestLinuxFrameRoundTripAndScreenClamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mochy", "window.json")
	want := linuxFrame{X: 120, Y: 80, HasPos: true, Width: 1280, Height: 840, Maximised: true}
	if err := saveLinuxFrame(path, want); err != nil {
		t.Fatalf("saveLinuxFrame: %v", err)
	}
	got, ok := loadLinuxFrame(path)
	if !ok || got != want {
		t.Fatalf("loadLinuxFrame = (%+v, %v), want (%+v, true)", got, ok, want)
	}

	badPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badPath, []byte(`{"width":0,"height":500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadLinuxFrame(badPath); ok {
		t.Fatal("loadLinuxFrame accepted zero-width frame")
	}

	screens := []*application.Screen{
		{WorkArea: application.Rect{X: 0, Y: 0, Width: 1920, Height: 1080}},
	}
	if !frameVisibleOnScreens(want, screens) {
		t.Fatal("on-screen frame reported invisible")
	}
	offscreen := linuxFrame{X: 3000, Y: 100, HasPos: true, Width: 1200, Height: 800}
	if frameVisibleOnScreens(offscreen, screens) {
		t.Fatal("off-screen frame reported visible")
	}
}

func TestLinuxIsMainFrameDecision(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		frameName string
		dest      string
		want      bool
	}{
		{"main frame document", "", "document", true},
		{"_self main frame document", "_self", "document", true},
		{"_top main frame document", "_top", "document", true},
		{"iframe sec-fetch-dest rejected", "", "iframe", false},
		{"named target frame rejected", "popup", "document", false},
		{"missing sec-fetch-dest on main frame allowed", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := linuxIsMainFrameDecision(tt.frameName, tt.dest); got != tt.want {
				t.Fatalf("linuxIsMainFrameDecision(%q, %q) = %v, want %v", tt.frameName, tt.dest, got, tt.want)
			}
		})
	}
}
