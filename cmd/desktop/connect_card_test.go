//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestRenderConnectCardModes(t *testing.T) {
	t.Parallel()

	t.Run("setup", func(t *testing.T) {
		html, err := renderConnectCard(connectCardData{
			Mode:   cardModeSetup,
			Locale: localeZhCN,
			Nonce:  "0123456789abcdef0123456789abcdef",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"连接到 Mochy 服务端", "切换到本地独立模式", "0123456789abcdef0123456789abcdef", "prefers-color-scheme: dark", "mochy:card-action"} {
			if !strings.Contains(html, want) {
				t.Errorf("setup card missing %q", want)
			}
		}
		if strings.Contains(html, `id="btn-cancel"`) || strings.Contains(html, `id="btn-restore"`) {
			t.Errorf("setup card should not render cancel or restore button")
		}
	})

	t.Run("edit with restore default", func(t *testing.T) {
		html, err := renderConnectCard(connectCardData{
			Mode:       cardModeEdit,
			Locale:     localeZhCN,
			CurrentURL: "https://custom.example.com",
			DefaultURL: "https://default.example.com",
			Nonce:      "nonce-edit",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"修改服务端地址", "保存并连接", "https://custom.example.com", `id="btn-restore"`, `id="btn-cancel"`} {
			if !strings.Contains(html, want) {
				t.Errorf("edit card missing %q", want)
			}
		}
		if strings.Contains(html, `class="desc"`) {
			t.Errorf("edit card should not render explanatory subtitle")
		}
		if strings.Contains(html, `id="btn-local"`) {
			t.Errorf("edit card should not render switch-local button")
		}
	})

	t.Run("edit hides restore when already default", func(t *testing.T) {
		html, err := renderConnectCard(connectCardData{
			Mode:       cardModeEdit,
			Locale:     localeZhCN,
			CurrentURL: "https://default.example.com",
			DefaultURL: "https://default.example.com",
			Nonce:      "nonce-edit-same",
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(html, `id="btn-restore"`) {
			t.Errorf("edit card should hide restore when CurrentURL == DefaultURL")
		}
	})

	t.Run("sign in card omits standalone mode and redundant copy", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			curURL string
			defURL string
			want   []string
		}{
			{
				name:   "default server",
				curURL: "https://mochy.example.com",
				defURL: "https://mochy.example.com",
				want:   []string{"glass-surface", "brand-tile", "brand-heading", "brand-wordmark", ">Mochy</span></h1>", "使用浏览器登录", "修改服务端地址…", `id="btn-start-auth"`, `id="btn-edit-server"`, `id="btn-lang-zh"`, `id="btn-lang-en"`, "start-auth", "set-locale"},
			},
			{
				name:   "custom server",
				curURL: "https://selfhost.example.org",
				defURL: "https://mochy.example.com",
				want:   []string{"glass-surface", "brand-tile", "brand-heading", "brand-wordmark", ">Mochy</span></h1>", "selfhost.example.org", "修改服务端地址…", `id="btn-start-auth"`, `id="btn-edit-server"`},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				html, err := renderConnectCard(connectCardData{
					Mode:       cardModeSignIn,
					Locale:     localeZhCN,
					CurrentURL: tc.curURL,
					DefaultURL: tc.defURL,
					Nonce:      "nonce-welcome",
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range tc.want {
					if !strings.Contains(html, want) {
						t.Errorf("sign-in card missing %q", want)
					}
				}
				if strings.Contains(html, `id="btn-local"`) || strings.Contains(html, "切换到本地独立模式") {
					t.Error("sign-in card must not render standalone mode button")
				}
				if strings.Contains(html, `id="connect-form"`) {
					t.Error("sign-in card should not render URL input form")
				}
				if strings.Contains(html, `class="desc"`) || strings.Contains(html, "服务端：") || strings.Contains(html, "连接自建服务端") || strings.Contains(html, "欢迎使用") {
					t.Error("sign-in card should not render explanatory subtitle, server prefix, welcome ceremony, or custom-server wording")
				}
			})
		}
	})

	t.Run("launch screen online and local", func(t *testing.T) {
		onlineHTML, err := renderConnectCard(connectCardData{
			Mode:       cardModeLaunch,
			Locale:     localeZhCN,
			CurrentURL: "https://custom.example.com",
			DefaultURL: "https://default.example.com",
			Nonce:      "nonce-launch-web",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"launch-stage", "launch-core", "launch-mark", "launch-wordmark", "launch-filament"} {
			if !strings.Contains(onlineHTML, want) {
				t.Errorf("online launch page missing %q", want)
			}
		}
		for _, unwanted := range []string{`id="btn-edit-server"`, `id="btn-local"`, "custom.example.com", "launch-slow", "<script>"} {
			if strings.Contains(onlineHTML, unwanted) {
				t.Errorf("online launch page should stay pure brand splash without %q", unwanted)
			}
		}

		localHTML, err := renderConnectCard(connectCardData{
			Mode:   cardModeLaunch,
			Locale: localeZhCN,
			Nonce:  "nonce-launch-local",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"launch-stage", "launch-core", "launch-mark", "launch-wordmark", "launch-filament"} {
			if !strings.Contains(localHTML, want) {
				t.Errorf("local launch page missing %q", want)
			}
		}
		if strings.Contains(localHTML, `id="btn-edit-server"`) || strings.Contains(localHTML, `id="btn-local"`) || strings.Contains(localHTML, "本地独立模式") {
			t.Error("local launch page should stay pure brand splash without subtitle or links")
		}
	})

	t.Run("auth waiting card omits standalone mode and offers back", func(t *testing.T) {
		html, err := renderConnectCard(connectCardData{
			Mode:       cardModeAuth,
			Locale:     localeZhCN,
			CurrentURL: "https://mochy.example.com",
			Nonce:      "nonce-auth",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"在浏览器中完成登录",
			"Touch ID",
			`id="btn-reopen-auth"`,
			`id="btn-in-window-auth"`,
			`id="btn-cancel-auth"`,
			"reopen-auth",
			"in-window-auth",
			"cancel-auth",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("auth card missing %q", want)
			}
		}
		if strings.Contains(html, `id="btn-local"`) || strings.Contains(html, "切换到本地独立模式") {
			t.Error("auth card must not render standalone mode button")
		}
		if strings.Contains(html, `id="connect-form"`) {
			t.Error("auth card should not render URL input form")
		}
	})

	t.Run("error escapes html", func(t *testing.T) {
		html, err := renderConnectCard(connectCardData{
			Mode:         cardModeError,
			Locale:       localeZhCN,
			CurrentURL:   "https://down.example.com",
			ErrorMessage: "<script>alert(1)</script> connection refused",
			Nonce:        "nonce-err",
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(html, "<script>alert(1)</script>") {
			t.Fatalf("error message was not HTML-escaped")
		}
		if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatalf("expected escaped error message in HTML")
		}
		if !strings.Contains(html, `id="btn-local"`) {
			t.Errorf("error card should render switch-local button")
		}
	})
}

func TestParseCardActionValidation(t *testing.T) {
	t.Parallel()
	const nonce = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	valid := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: "connect", URL: "https://example.com"})
	if _, ok := parseCardActionForOS("darwin", valid, nonce, nil); ok {
		t.Fatal("nil originInfo must be rejected (fail-closed)")
	}
	darwinHost := &application.OriginInfo{IsMainFrame: true, Origin: "wails://localhost/_host/card-1"}
	if act, ok := parseCardActionForOS("darwin", valid, nonce, darwinHost); !ok || act.Action != "connect" || act.URL != "https://example.com" {
		t.Fatalf("darwin host-page originInfo should be accepted: got (%+v, %v)", act, ok)
	}
	if _, ok := parseCardActionForOS("darwin", valid, nonce, &application.OriginInfo{IsMainFrame: true, Origin: "https://evil.example"}); ok {
		t.Fatal("darwin remote https origin must be rejected")
	}
	if _, ok := parseCardActionForOS("darwin", valid, nonce, &application.OriginInfo{IsMainFrame: false, Origin: "wails://localhost/_host/card-1"}); ok {
		t.Fatal("darwin subframe originInfo must be rejected")
	}
	winHost := &application.OriginInfo{IsMainFrame: false, Origin: "http://wails.localhost/_host/card-1", TopOrigin: "http://wails.localhost/_host/card-1"}
	if act, ok := parseCardActionForOS("windows", valid, nonce, winHost); !ok || act.Action != "connect" {
		t.Fatalf("windows host-page originInfo should be accepted: got (%+v, %v)", act, ok)
	}
	if _, ok := parseCardActionForOS("windows", valid, nonce, &application.OriginInfo{Origin: "https://evil.example", TopOrigin: "https://evil.example"}); ok {
		t.Fatal("windows remote https origin must be rejected")
	}
	if _, ok := parseCardActionForOS("windows", valid, "wrong-nonce", winHost); ok {
		t.Fatal("windows wrong nonce must be rejected")
	}
	linuxHost := &application.OriginInfo{IsMainFrame: false, Origin: "wails://localhost/_host/card-1"}
	if act, ok := parseCardActionForOS("linux", valid, nonce, linuxHost); !ok || act.Action != "connect" {
		t.Fatalf("linux host-page originInfo should be accepted: got (%+v, %v)", act, ok)
	}
	if _, ok := parseCardActionForOS("linux", valid, nonce, &application.OriginInfo{Origin: "https://evil.example"}); ok {
		t.Fatal("linux remote https origin must be rejected")
	}
	if _, ok := parseCardActionForOS("linux", valid, "wrong-nonce", linuxHost); ok {
		t.Fatal("linux wrong nonce must be rejected")
	}
	if _, ok := parseCardActionForOS("darwin", valid, "wrong-nonce", darwinHost); ok {
		t.Fatal("darwin wrong nonce must be rejected")
	}
	if _, ok := parseCardActionForOS("darwin", valid, "", darwinHost); ok {
		t.Fatal("empty expected nonce must be rejected")
	}
	for _, action := range []string{"start-auth", "reopen-auth", "in-window-auth", "cancel-auth", "edit-server"} {
		msg := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: action})
		if act, ok := parseCardActionForOS("darwin", msg, nonce, darwinHost); !ok || act.Action != action {
			t.Fatalf("auth card action %q rejected: (%+v, %v)", action, act, ok)
		}
	}
	for _, loc := range []string{"zh-CN", "en"} {
		draft := "https://draft.example.com"
		msg := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: "set-locale", Locale: loc, Draft: &draft})
		if act, ok := parseCardActionForOS("darwin", msg, nonce, darwinHost); !ok || act.Action != "set-locale" || act.Locale != loc || act.Draft == nil || *act.Draft != draft {
			t.Fatalf("set-locale %q rejected: (%+v, %v)", loc, act, ok)
		}
	}
	badLocale := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: "set-locale", Locale: "fr-FR"})
	if _, ok := parseCardActionForOS("darwin", badLocale, nonce, darwinHost); ok {
		t.Fatal("unsupported set-locale value must be rejected")
	}
	badAction := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: "exec"})
	if _, ok := parseCardActionForOS("darwin", badAction, nonce, darwinHost); ok {
		t.Fatal("unknown action must be rejected")
	}
	wrongType := marshal(cardAction{Type: "mochy:host-open", Nonce: nonce, Action: "connect"})
	if _, ok := parseCardActionForOS("darwin", wrongType, nonce, darwinHost); ok {
		t.Fatal("non-card message type must be rejected")
	}
}

func TestLaunchSplashMatchesWebIndexBootSplashAndTheme(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "index.html"))
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	webHTML := string(raw)
	for _, want := range []string{
		mochyMarkPath,
		mochyWordmarkPath,
		`--word-w: clamp(84px, calc(66px + 4.5vmin), 104px);`,
		`--mark-w: calc(var(--word-w) * 0.94);`,
	} {
		if !strings.Contains(webHTML, want) {
			t.Errorf("web/index.html boot splash drifted from host_page.go: missing %q", want)
		}
	}

	darkLaunch, err := renderConnectCard(connectCardData{Mode: cardModeLaunch, Locale: localeZhCN, Theme: "dark"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(darkLaunch, `<html lang="zh-CN" data-theme="dark">`) || !strings.Contains(darkLaunch, `:root[data-theme="dark"]`) {
		t.Fatalf("dark launch page missing data-theme=dark: %s", darkLaunch)
	}
	lightSignIn, err := renderConnectCard(connectCardData{Mode: cardModeSignIn, Locale: localeEn, Theme: "light", Nonce: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lightSignIn, `<html lang="en" data-theme="light">`) {
		t.Fatalf("light sign-in card missing data-theme=light: %s", lightSignIn)
	}
}
