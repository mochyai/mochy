//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestRenderConnectCardModes(t *testing.T) {
	t.Parallel()

	t.Run("setup", func(t *testing.T) {
		html, script, err := renderConnectCard(connectCardData{
			Mode:  cardModeSetup,
			Nonce: "0123456789abcdef0123456789abcdef",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"连接到 Mochy 服务端", "切换到本地独立模式", "0123456789abcdef0123456789abcdef", "prefers-color-scheme: dark"} {
			if !strings.Contains(html, want) {
				t.Errorf("setup card missing %q", want)
			}
		}
		for _, want := range []string{"if (window.__mochyCardInit === NONCE) return;", "window.__mochyCardInit = NONCE;", "0123456789abcdef0123456789abcdef"} {
			if !strings.Contains(script, want) {
				t.Errorf("card init script missing %q", want)
			}
		}
		if strings.Contains(html, `id="btn-cancel"`) || strings.Contains(html, `id="btn-restore"`) {
			t.Errorf("setup card should not render cancel or restore button")
		}
	})

	t.Run("edit with restore default", func(t *testing.T) {
		html, _, err := renderConnectCard(connectCardData{
			Mode:       cardModeEdit,
			CurrentURL: "https://custom.example.com",
			DefaultURL: "https://default.example.com",
			Nonce:      "nonce-edit",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"修改服务端地址", "https://custom.example.com", `id="btn-restore"`, `id="btn-cancel"`} {
			if !strings.Contains(html, want) {
				t.Errorf("edit card missing %q", want)
			}
		}
		if strings.Contains(html, `id="btn-local"`) {
			t.Errorf("edit card should not render switch-local button")
		}
	})

	t.Run("edit hides restore when already default", func(t *testing.T) {
		html, _, err := renderConnectCard(connectCardData{
			Mode:       cardModeEdit,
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

	t.Run("auth waiting card", func(t *testing.T) {
		html, script, err := renderConnectCard(connectCardData{
			Mode:       cardModeAuth,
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
			`id="btn-edit-server"`,
			`id="btn-local"`,
		} {
			if !strings.Contains(html, want) {
				t.Errorf("auth card missing %q", want)
			}
		}
		for _, want := range []string{"reopen-auth", "in-window-auth", "edit-server", "switch_local"} {
			if !strings.Contains(script, want) {
				t.Errorf("auth card script missing %q", want)
			}
		}
		if strings.Contains(html, `id="connect-form"`) {
			t.Error("auth card should not render URL input form")
		}
	})

	t.Run("error escapes html", func(t *testing.T) {
		html, _, err := renderConnectCard(connectCardData{
			Mode:         cardModeError,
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
	if act, ok := parseCardActionForOS("darwin", valid, nonce, nil); !ok || act.Action != "connect" || act.URL != "https://example.com" {
		t.Fatalf("darwin nil originInfo should be accepted: got (%+v, %v)", act, ok)
	}
	if act, ok := parseCardActionForOS("darwin", valid, nonce, &application.OriginInfo{IsMainFrame: true, Origin: "null"}); !ok || act.Action != "connect" {
		t.Fatalf("darwin main-frame originInfo should be accepted: got (%+v, %v)", act, ok)
	}
	if _, ok := parseCardActionForOS("darwin", valid, nonce, &application.OriginInfo{IsMainFrame: false, Origin: "https://evil.example"}); ok {
		t.Fatal("darwin subframe originInfo must be rejected")
	}
	// On Windows and Linux Wails v3.1.0 leaves IsMainFrame false; valid 16-byte nonce is authoritative.
	for _, goos := range []string{"windows", "linux"} {
		if act, ok := parseCardActionForOS(goos, valid, nonce, &application.OriginInfo{IsMainFrame: false, Origin: "null"}); !ok || act.Action != "connect" {
			t.Fatalf("%s valid nonce with IsMainFrame=false should be accepted: got (%+v, %v)", goos, act, ok)
		}
		if _, ok := parseCardActionForOS(goos, valid, "wrong-nonce", &application.OriginInfo{IsMainFrame: false, Origin: "null"}); ok {
			t.Fatalf("%s wrong nonce must be rejected", goos)
		}
	}
	if _, ok := parseCardActionForOS("darwin", valid, "wrong-nonce", &application.OriginInfo{IsMainFrame: true}); ok {
		t.Fatal("wrong nonce must be rejected")
	}
	if _, ok := parseCardAction(valid, "", &application.OriginInfo{IsMainFrame: true}); ok {
		t.Fatal("empty expected nonce must be rejected")
	}
	for _, action := range []string{"reopen-auth", "in-window-auth", "edit-server"} {
		msg := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: action})
		if act, ok := parseCardActionForOS("darwin", msg, nonce, &application.OriginInfo{IsMainFrame: true}); !ok || act.Action != action {
			t.Fatalf("auth card action %q rejected: (%+v, %v)", action, act, ok)
		}
	}
	badAction := marshal(cardAction{Type: cardActionMessageType, Nonce: nonce, Action: "exec"})
	if _, ok := parseCardAction(badAction, nonce, nil); ok {
		t.Fatal("unknown action must be rejected")
	}
	wrongType := marshal(cardAction{Type: "mochy:host-open", Nonce: nonce, Action: "connect"})
	if _, ok := parseCardAction(wrongType, nonce, nil); ok {
		t.Fatal("non-card message type must be rejected")
	}
}
