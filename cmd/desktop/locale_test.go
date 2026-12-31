//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/store"
)

func TestResolveDesktopLocalePrecedence(t *testing.T) {
	t.Parallel()
	envOf := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	// Explicit saved preference overrides both POSIX env and OS UI language.
	if got := resolveDesktopLocale("en", envOf(map[string]string{"LANG": "zh_CN.UTF-8"}), func() string { return "zh-Hans-CN" }); got != localeEn {
		t.Fatalf("saved en = %q, want %q", got, localeEn)
	}
	if got := resolveDesktopLocale("zh-CN", envOf(map[string]string{"LANG": "en_US.UTF-8"}), func() string { return "en-US" }); got != localeZhCN {
		t.Fatalf("saved zh-CN = %q, want %q", got, localeZhCN)
	}

	// Neutral POSIX "C" / "C.UTF-8" / "POSIX" falls through to OS GUI language.
	if got := resolveDesktopLocale("", envOf(map[string]string{"LANG": "C.UTF-8"}), func() string { return "zh-Hans-CN" }); got != localeZhCN {
		t.Fatalf("C.UTF-8 with zh-Hans-CN OS = %q, want %q", got, localeZhCN)
	}
	if got := resolveDesktopLocale("", envOf(map[string]string{"LC_ALL": "POSIX"}), func() string { return "en-GB" }); got != localeEn {
		t.Fatalf("POSIX with en-GB OS = %q, want %q", got, localeEn)
	}

	// POSIX precedence: LC_ALL > LC_MESSAGES > LANGUAGE > LANG.
	if got := resolveDesktopLocale("", envOf(map[string]string{
		"LC_MESSAGES": "zh_TW.UTF-8",
		"LANG":        "en_US.UTF-8",
	}), nil); got != localeZhCN {
		t.Fatalf("LC_MESSAGES zh_TW = %q, want %q", got, localeZhCN)
	}
	if got := resolveDesktopLocale("", envOf(map[string]string{
		"LANGUAGE": "fr_FR:zh_CN",
	}), nil); got != localeEn {
		t.Fatalf("LANGUAGE fr_FR:zh_CN primary tag = %q, want %q", got, localeEn)
	}
	if got := resolveDesktopLocale("", nil, nil); got != localeEn {
		t.Fatalf("empty fallback = %q, want %q", got, localeEn)
	}
	// Empty / unknown desktopLocale falls back to English copy consistently.
	if got := copyForLocale("").Lang; got != "en" {
		t.Fatalf("copyForLocale empty = %q, want en", got)
	}
}

func TestDesktopEnglishCopyAndTemplates(t *testing.T) {
	t.Parallel()

	// English menu labels and window title
	snap := menuSnapshot{
		Locale:          localeEn,
		Mode:            modeWeb,
		WebURL:          "https://mochy.example.com",
		ExecutorEnabled: true,
		Paired:          true,
		ExecState:       execStateConnected,
		CanOpenBrowser:  true,
	}
	if got := snap.webModeLabel(); got != "Online Mode (mochy.example.com)" {
		t.Fatalf("en webModeLabel = %q", got)
	}
	if got := snap.execToggleLabel(); got != "Local Executor (Connected)" {
		t.Fatalf("en execToggleLabel = %q", got)
	}
	if got := snap.execActionLabel(); got != "Re-pair This Computer…" {
		t.Fatalf("en execActionLabel = %q", got)
	}
	if got := windowTitleForLocale(localeEn, modeLocal, "", "", false, ""); got != "Mochy · Standalone" {
		t.Fatalf("en local windowTitle = %q", got)
	}

	// English connect cards across modes
	setupHTML, err := renderConnectCard(connectCardData{
		Mode:   cardModeSetup,
		Locale: localeEn,
		Nonce:  "nonce-en-setup",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<html lang="en">`, "Connect to Mochy Server", "Switch to Standalone Mode", "Please enter a server URL"} {
		if !strings.Contains(setupHTML, want) {
			t.Errorf("en setup card missing %q", want)
		}
	}

	authCardHTML, err := renderConnectCard(connectCardData{
		Mode:   cardModeAuth,
		Locale: localeEn,
		Nonce:  "nonce-en-auth",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Complete Sign-In in Browser", "Reopen Browser", "Sign In Within Window"} {
		if !strings.Contains(authCardHTML, want) {
			t.Errorf("en auth card missing %q", want)
		}
	}

	// English auth callback & complete form
	cbHTML := authCallbackHTML(localeEn)
	if !strings.Contains(cbHTML, `<html lang="en">`) || !strings.Contains(cbHTML, "Signed in to Mochy") {
		t.Fatalf("en authCallbackHTML unexpected: %s", cbHTML)
	}
	formHTML, err := renderAuthCompleteFormForLocale(localeEn, "", "https://mochy.example.com/api/auth/desktop/complete", "h1", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(formHTML, "Completing sign-in…") || !strings.Contains(formHTML, ">Continue</button>") {
		t.Fatalf("en renderAuthCompleteForm unexpected: %s", formHTML)
	}

	// Dialog failure reasons in both locales
	cfg := config{StateDir: "/tmp/mochy-state"}
	if got := dialogReason(localeEn, cfg, app.ErrNotResponding); !strings.Contains(got, "Mochy is not responding") {
		t.Fatalf("en dialogReason = %q", got)
	}
	if got := dialogReason(localeZhCN, cfg, store.ErrLocked); !strings.Contains(got, "已有另一个实例") {
		t.Fatalf("zh-CN dialogReason = %q", got)
	}
}

func TestDesktopAppMenuBarFullRoleLocalizationAndLiveSwitch(t *testing.T) {
	t.Parallel()
	w := &windows{locale: localeZhCN}
	m := w.menu()
	for _, wantZh := range []string{"文件", "编辑", "视图", "窗口", "帮助", "新建窗口", "关闭窗口", "撤销", "拷贝", "实际大小", "最小化", "查看日志"} {
		if m.FindByLabel(wantZh) == nil {
			t.Errorf("zh-CN app menu missing item %q", wantZh)
		}
	}
	for _, forbidEn := range []string{"File", "Edit", "View", "Window", "Help", "Undo", "Copy"} {
		if m.FindByLabel(forbidEn) != nil {
			t.Errorf("zh-CN app menu still contains English label %q", forbidEn)
		}
	}

	w.appMenu.apply(menuSnapshot{
		Locale: localeEn,
		Mode:   modeLocal,
	})
	for _, wantEn := range []string{"File", "Edit", "View", "Window", "Help", "New Window", "Close Window", "Undo", "Copy", "Actual Size", "Minimize", "Show Log"} {
		if m.FindByLabel(wantEn) == nil {
			t.Errorf("en app menu after live apply missing item %q", wantEn)
		}
	}
	for _, forbidZh := range []string{"文件", "编辑", "视图", "窗口", "帮助"} {
		if m.FindByLabel(forbidZh) != nil {
			t.Errorf("en app menu after live apply still contains Chinese top-level label %q", forbidZh)
		}
	}
}

func TestDesktopLiveLocaleSyncPersistsAndRejectsNonAppOrigins(t *testing.T) {
	t.Parallel()
	st := &shellState{Mode: modeLocal, ExecutorEnabled: true}
	c, w := newTestController(t, st, "")
	c.systemLocale = func() desktopLocale { return localeZhCN }
	w.postMain = func(fn func()) { fn() }
	w.base = "http://127.0.0.1:23456"
	c.activeMode = modeLocal

	win := &fakeAppWindow{id: 77}
	const tok = "frame-tok-77"
	w.registerFrameToken(win, tok)

	msg, err := json.Marshal(frameAction{
		Type:       frameActionMessageType,
		Token:      tok,
		Action:     "sync-locale",
		LocalePref: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	goodOrigin := &application.OriginInfo{
		Origin:      "http://127.0.0.1:23456",
		TopOrigin:   "http://127.0.0.1:23456",
		IsMainFrame: true,
	}
	w.handleRawMessage(win, string(msg), goodOrigin)

	loaded, err := loadOrInitShellState(c.stateDir, "")
	if err != nil || loaded.Locale != "en" || w.currentLocale() != localeEn {
		t.Fatalf("after valid sync-locale: err=%v state.Locale=%q current=%q", err, loaded.Locale, w.currentLocale())
	}

	snap := w.frameSnapshotFor(win, false, false)
	if snap.Locale != localeEn || snap.LocalePref != "en" || snap.ExpectedOrigin != "http://127.0.0.1:23456" {
		t.Fatalf("frameSnapshot = %+v", snap)
	}

	// Untrusted / non-app origins (wails:// host page, external OIDC IdP, or while
	// oneTime auth post / connection card is active) must NEVER overwrite shell.json.
	revertMsg, err := json.Marshal(frameAction{
		Type:       frameActionMessageType,
		Token:      tok,
		Action:     "sync-locale",
		LocalePref: "system",
	})
	if err != nil {
		t.Fatal(err)
	}
	badOrigins := []*application.OriginInfo{
		nil,
		{Origin: "wails://localhost/_host/auth-1", IsMainFrame: true},
		{Origin: "http://wails.localhost/_host/auth-1", TopOrigin: "http://wails.localhost/_host/auth-1", IsMainFrame: true},
		{Origin: "https://idp.example.com", TopOrigin: "https://idp.example.com", IsMainFrame: true},
		{Origin: "https://inner.example.com", TopOrigin: "http://127.0.0.1:23456", IsMainFrame: false},
	}
	if runtime.GOOS == "darwin" {
		badOrigins = append(badOrigins, &application.OriginInfo{
			Origin:      "http://127.0.0.1:23456",
			IsMainFrame: false,
		})
	}
	if runtime.GOOS == "windows" {
		badOrigins = append(badOrigins, &application.OriginInfo{
			Origin:    "http://127.0.0.1:23456",
			TopOrigin: "https://outer.example.com",
		})
	}
	for _, badOrigin := range badOrigins {
		w.handleRawMessage(win, string(revertMsg), badOrigin)
	}
	w.mu.Lock()
	w.oneTime = oneTimeHostPage{id: "auth-pending", html: "<form></form>"}
	w.mu.Unlock()
	w.handleRawMessage(win, string(revertMsg), goodOrigin)

	loaded, err = loadOrInitShellState(c.stateDir, "")
	if err != nil || loaded.Locale != "en" || w.currentLocale() != localeEn {
		t.Fatalf("non-app origin or unconsumed oneTime overwrote saved locale: state.Locale=%q current=%q", loaded.Locale, w.currentLocale())
	}

	// Once the one-time POST page has been consumed (html wiped while id stays
	// for WebView2 crash recovery), ExpectedOrigin and sync-locale/sync-bg must
	// work normally on the app origin.
	w.mu.Lock()
	w.oneTime.html = ""
	w.mu.Unlock()
	postAuthSnap := w.frameSnapshotFor(win, false, false)
	if postAuthSnap.ExpectedOrigin != "http://127.0.0.1:23456" {
		t.Fatalf("consumed oneTime must not block ExpectedOrigin: got %+v", postAuthSnap)
	}
	themeMsg, err := json.Marshal(frameAction{
		Type:      frameActionMessageType,
		Token:     tok,
		Action:    "sync-bg",
		Dark:      true,
		ThemePref: "dark",
	})
	if err != nil {
		t.Fatal(err)
	}
	w.handleRawMessage(win, string(themeMsg), goodOrigin)
	loaded, err = loadOrInitShellState(c.stateDir, "")
	if err != nil || loaded.Theme != "dark" || w.currentThemePref() != "dark" || !w.effectiveDark() {
		t.Fatalf("sync-bg themePref did not persist: err=%v theme=%q pref=%q dark=%v", err, loaded.Theme, w.currentThemePref(), w.effectiveDark())
	}
	w.mu.Lock()
	w.oneTime = oneTimeHostPage{}
	w.mu.Unlock()

	// Verify per-OS main-frame origin checks directly on every platform.
	const appOrigin = "http://127.0.0.1:23456"
	if mainFrameMatchesOrigin("darwin", &application.OriginInfo{Origin: appOrigin, IsMainFrame: false}, appOrigin) {
		t.Fatal("darwin should reject IsMainFrame=false")
	}
	if !mainFrameMatchesOrigin("darwin", goodOrigin, appOrigin) {
		t.Fatal("darwin should accept main-frame app origin")
	}
	if mainFrameMatchesOrigin("windows", &application.OriginInfo{Origin: appOrigin, TopOrigin: "https://outer.example.com"}, appOrigin) {
		t.Fatal("windows should reject mismatched TopOrigin")
	}
	if !mainFrameMatchesOrigin("windows", &application.OriginInfo{Origin: appOrigin, TopOrigin: appOrigin}, appOrigin) {
		t.Fatal("windows should accept matching Origin and TopOrigin")
	}
	if mainFrameMatchesOrigin("linux", &application.OriginInfo{Origin: "https://idp.example.com"}, appOrigin) {
		t.Fatal("linux should reject non-app Origin")
	}
	if !mainFrameMatchesOrigin("linux", &application.OriginInfo{Origin: appOrigin}, appOrigin) {
		t.Fatal("linux should accept matching app Origin")
	}

	// Valid main-frame switch back to "system" clears persisted override in shell.json
	// and resolves the active locale from the OS rather than the WebView guess.
	w.handleRawMessage(win, string(revertMsg), goodOrigin)
	loaded, err = loadOrInitShellState(c.stateDir, "")
	if err != nil || loaded.Locale != "" || w.currentLocale() != localeZhCN {
		t.Fatalf("system reset failed: err=%v state.Locale=%q current=%q", err, loaded.Locale, w.currentLocale())
	}
	snap = w.frameSnapshotFor(win, false, false)
	if snap.Locale != localeZhCN || snap.LocalePref != "system" {
		t.Fatalf("frameSnapshot after system reset = %+v", snap)
	}
}
