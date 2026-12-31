//go:build darwin || linux || windows

package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html/template"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/kernel"
)

// cardMode selects which variant of the built-in connection card is shown.
type cardMode string

const (
	cardModeSetup cardMode = "setup"
	cardModeEdit  cardMode = "edit"
	cardModeError cardMode = "error"
	cardModeAuth  cardMode = "auth"
)

const cardActionMessageType = "mochy:card-action"

type cardRenderState struct {
	active bool
	mode   cardMode
	pageID string
	url    string
	html   string
	nonce  string
	single bool
	target application.Window
}

func (c cardRenderState) matchesWindow(win application.Window) bool {
	if !c.active {
		return false
	}
	if !c.single {
		return true
	}
	return c.target == nil || c.target == win
}

// cardAction is a validated action posted from the built-in connection card.
type cardAction struct {
	Type   string `json:"type"`
	Nonce  string `json:"nonce"`
	Action string `json:"action"`
	URL    string `json:"url,omitempty"`
}

// connectCardData drives rendering of the built-in connection card.
type connectCardData struct {
	Mode         cardMode
	Locale       desktopLocale
	CurrentURL   string
	DefaultURL   string
	ErrorMessage string
	Nonce        string
}

// newCardNonce generates a per-render 16-byte random hex token.
func newCardNonce() string {
	return kernel.RandomHex(16)
}

var connectCardTmpl = template.Must(template.New("connect-card").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>
  :root {
    color-scheme: light dark;
    --bg: #ededf1;
    --canvas: var(--bg);
    --card: #ffffff;
    --fg: #111827;
    --muted: #6b7280;
    --border: #e5e7eb;
    --input-bg: #ffffff;
    --primary: #111827;
    --primary-fg: #ffffff;
    --primary-hover: #1f2937;
    --secondary-bg: #f3f4f6;
    --secondary-fg: #111827;
    --secondary-hover: #e5e7eb;
    --err-bg: #fef2f2;
    --err-fg: #b91c1c;
    --err-border: #fecaca;
    --shadow: 0 12px 32px rgba(0,0,0,0.08);
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #0d0d0e;
      --canvas: var(--bg);
      --card: #171a21;
      --fg: #f3f4f6;
      --muted: #9ca3af;
      --border: #2a2f3a;
      --input-bg: #111318;
      --primary: #f3f4f6;
      --primary-fg: #111827;
      --primary-hover: #e5e7eb;
      --secondary-bg: #222631;
      --secondary-fg: #f3f4f6;
      --secondary-hover: #2d3342;
      --err-bg: #2c1618;
      --err-fg: #fca5a5;
      --err-border: #7f1d1d;
      --shadow: 0 14px 36px rgba(0,0,0,0.45);
    }
  }
  * { box-sizing: border-box; }
  html, body {
    height: 100%;
    margin: 0;
    background: var(--bg);
    color: var(--fg);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Microsoft YaHei", sans-serif;
    -webkit-font-smoothing: antialiased;
  }
  body {
    display: flex;
    align-items: center;
    justify-content: center;
    padding: calc(24px + var(--desktop-top-strip, 0px)) 24px 24px;
  }
  .card {
    width: 100%;
    max-width: 360px;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 14px;
    padding: 24px;
    box-shadow: var(--shadow);
  }
  .brand {
    font-size: 13px;
    font-weight: 600;
    letter-spacing: 0.04em;
    color: var(--muted);
    margin-bottom: 6px;
  }
  h1 { font-size: 19px; font-weight: 600; margin: 0 0 8px; line-height: 1.35; }
  .desc { font-size: 13px; color: var(--muted); margin: 0 0 18px; line-height: 1.5; }
  .error-box {
    background: var(--err-bg);
    color: var(--err-fg);
    border: 1px solid var(--err-border);
    border-radius: 8px;
    padding: 10px 12px;
    font-size: 12.5px;
    line-height: 1.45;
    margin-bottom: 16px;
    word-break: break-word;
  }
  label { display: block; font-size: 12.5px; font-weight: 500; margin-bottom: 6px; }
  input[type="url"], input[type="text"] {
    width: 100%;
    padding: 9px 11px;
    font-size: 13.5px;
    border-radius: 8px;
    border: 1px solid var(--border);
    background: var(--input-bg);
    color: var(--fg);
    outline: none;
  }
  input:focus { border-color: var(--primary); }
  .hint { font-size: 12px; color: var(--err-fg); min-height: 16px; margin: 6px 0 12px; }
  .actions { display: flex; flex-direction: column; gap: 8px; }
  button {
    width: 100%;
    padding: 9px 14px;
    font-size: 13.5px;
    font-weight: 500;
    border-radius: 8px;
    border: 1px solid transparent;
    cursor: pointer;
    transition: background 0.12s ease;
  }
  button.primary { background: var(--primary); color: var(--primary-fg); }
  button.primary:hover { background: var(--primary-hover); }
  button.secondary { background: var(--secondary-bg); color: var(--secondary-fg); border-color: var(--border); }
  button.secondary:hover { background: var(--secondary-hover); }
  button.ghost { background: transparent; color: var(--muted); }
  button.ghost:hover { color: var(--fg); background: var(--secondary-bg); }
</style>
</head>
<body>
  <main class="card">
    <div class="brand">MOCHY</div>
    <h1>{{.Heading}}</h1>
    <p class="desc">{{.Subtitle}}</p>
    {{if .ErrorMessage}}<div class="error-box" id="err-box">{{.ErrorMessage}}</div>{{end}}
    {{if .ShowAuthActions}}
    <div class="actions">
      <button type="button" class="primary" id="btn-reopen-auth">{{.ReopenBrowserLabel}}</button>
      <button type="button" class="secondary" id="btn-in-window-auth">{{.InWindowAuthLabel}}</button>
      <button type="button" class="secondary" id="btn-edit-server">{{.EditServerLabel}}</button>
      <button type="button" class="ghost" id="btn-local">{{.SwitchLocalLabel}}</button>
    </div>
    {{else}}
    <form id="connect-form" novalidate>
      <label for="server-url">{{.ServerLabel}}</label>
      <input id="server-url" name="url" type="url" autocomplete="off" spellcheck="false"
             placeholder="https://mochy.example.com" value="{{.CurrentURL}}" autofocus>
      <div class="hint" id="hint"></div>
      <div class="actions">
        <button type="submit" class="primary">{{.PrimaryLabel}}</button>
        {{if .ShowRestore}}<button type="button" class="secondary" id="btn-restore">{{.RestoreDefaultLabel}}</button>{{end}}
        {{if .ShowCancel}}<button type="button" class="secondary" id="btn-cancel">{{.CancelLabel}}</button>{{end}}
        {{if .ShowLocal}}<button type="button" class="ghost" id="btn-local">{{.SwitchLocalLabel}}</button>{{end}}
      </div>
    </form>
    {{end}}
  </main>
  <script>{{.InitScript}}</script>
</body>
</html>`))

type connectCardView struct {
	Lang                string
	Title               string
	Heading             string
	Subtitle            string
	CurrentURL          string
	ErrorMessage        string
	ServerLabel         string
	PrimaryLabel        string
	ReopenBrowserLabel  string
	InWindowAuthLabel   string
	EditServerLabel     string
	SwitchLocalLabel    string
	RestoreDefaultLabel string
	CancelLabel         string
	ShowAuthActions     bool
	ShowRestore         bool
	ShowCancel          bool
	ShowLocal           bool
	InitScript          template.JS
}

// connectCardScript builds the initialization script embedded in the built-in
// connection card HTML served via Wails' in-memory host page handler.
func connectCardScript(nonce, emptyHint string) (string, error) {
	nonceJSON, err := json.Marshal(nonce)
	if err != nil {
		return "", err
	}
	hintJSON, err := json.Marshal(emptyHint)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(NONCE, EMPTY_HINT) {
  `+desktopPostHelperJS+`
  var form = document.getElementById('connect-form');
  if (form) {
    var input = document.getElementById('server-url');
    var hint = document.getElementById('hint');
    form.addEventListener('submit', function(e) {
      e.preventDefault();
      var raw = (input.value || '').trim();
      if (!raw) {
        hint.textContent = EMPTY_HINT;
        input.focus();
        return;
      }
      hint.textContent = '';
      post({ type: 'mochy:card-action', nonce: NONCE, action: 'connect', url: raw });
    });
  }
  function bind(id, action) {
    var el = document.getElementById(id);
    if (el) el.addEventListener('click', function() {
      post({ type: 'mochy:card-action', nonce: NONCE, action: action });
    });
  }
  bind('btn-restore', 'restore_default');
  bind('btn-cancel', 'cancel');
  bind('btn-local', 'switch_local');
  bind('btn-reopen-auth', 'reopen-auth');
  bind('btn-in-window-auth', 'in-window-auth');
  bind('btn-edit-server', 'edit-server');
})(%s, %s);`, nonceJSON, hintJSON), nil
}

// renderConnectCard renders the self-contained HTML for the built-in
// connection card.
func renderConnectCard(d connectCardData) (string, error) {
	cp := copyForLocale(d.Locale)
	script, err := connectCardScript(d.Nonce, cp.CardServerHint)
	if err != nil {
		return "", err
	}
	v := connectCardView{
		Lang:                cp.Lang,
		Title:               "Mochy",
		CurrentURL:          d.CurrentURL,
		ErrorMessage:        d.ErrorMessage,
		ServerLabel:         cp.CardServerLabel,
		ReopenBrowserLabel:  cp.CardReopenBrowser,
		InWindowAuthLabel:   cp.CardInWindowAuth,
		EditServerLabel:     cp.CardEditServer,
		SwitchLocalLabel:    cp.CardSwitchLocal,
		RestoreDefaultLabel: cp.CardRestoreDefault,
		CancelLabel:         cp.Cancel,
		ShowRestore:         d.DefaultURL != "" && d.DefaultURL != d.CurrentURL,
		InitScript:          template.JS(script),
	}
	switch d.Mode {
	case cardModeEdit:
		v.Heading = cp.CardEditHeading
		v.Subtitle = cp.CardEditSubtitle
		v.PrimaryLabel = cp.CardEditPrimary
		v.ShowCancel = true
	case cardModeError:
		v.Heading = cp.CardErrorHeading
		v.Subtitle = cp.CardErrorSubtitle
		v.PrimaryLabel = cp.CardErrorPrimary
		v.ShowLocal = true
	case cardModeAuth:
		v.Heading = cp.CardAuthHeading
		v.Subtitle = cp.CardAuthSubtitle
		v.ShowAuthActions = true
		v.ShowRestore = false
	default:
		v.Heading = cp.CardSetupHeading
		v.Subtitle = cp.CardSetupSubtitle
		v.PrimaryLabel = cp.CardSetupPrimary
		v.ShowLocal = true
	}
	var b strings.Builder
	if err := connectCardTmpl.Execute(&b, v); err != nil {
		return "", fmt.Errorf("render connect card: %w", err)
	}
	return b.String(), nil
}

// parseCardAction parses and validates a connection-card message against the
// isolated host-page origin and active per-render nonce.
func parseCardAction(message, expectedNonce string, originInfo *application.OriginInfo) (cardAction, bool) {
	return parseCardActionForOS(runtime.GOOS, message, expectedNonce, originInfo)
}

func parseCardActionForOS(goos, message, expectedNonce string, originInfo *application.OriginInfo) (cardAction, bool) {
	if expectedNonce == "" {
		return cardAction{}, false
	}
	if !isHostPageOrigin(goos, originInfo) {
		return cardAction{}, false
	}
	var act cardAction
	if err := json.Unmarshal([]byte(message), &act); err != nil {
		return cardAction{}, false
	}
	if act.Type != cardActionMessageType {
		return cardAction{}, false
	}
	if subtle.ConstantTimeCompare([]byte(act.Nonce), []byte(expectedNonce)) != 1 {
		return cardAction{}, false
	}
	switch act.Action {
	case "connect", "cancel", "switch_local", "restore_default", "reopen-auth", "in-window-auth", "edit-server":
		return act, true
	default:
		return cardAction{}, false
	}
}
