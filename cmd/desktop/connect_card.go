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

// cardMode selects which variant of the built-in host page is shown.
type cardMode string

const (
	cardModeSetup  cardMode = "setup"
	cardModeSignIn cardMode = "signin"
	cardModeEdit   cardMode = "edit"
	cardModeError  cardMode = "error"
	cardModeAuth   cardMode = "auth"
	cardModeLaunch cardMode = "launch"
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

// cardAction is a validated action posted from the built-in host page.
type cardAction struct {
	Type   string  `json:"type"`
	Nonce  string  `json:"nonce"`
	Action string  `json:"action"`
	URL    string  `json:"url,omitempty"`
	Locale string  `json:"locale,omitempty"`
	Draft  *string `json:"draft,omitempty"`
}

// connectCardData drives rendering of the built-in host pages.
type connectCardData struct {
	Mode         cardMode
	Locale       desktopLocale
	Theme        string
	CurrentURL   string
	DefaultURL   string
	ErrorMessage string
	Nonce        string
}

// newCardNonce generates a per-render 16-byte random hex token.
func newCardNonce() string {
	return kernel.RandomHex(16)
}

const cardOnlyCSS = `
  .glass-surface {
    position: relative;
    background: var(--plate);
    box-shadow: var(--elev-1);
    backdrop-filter: blur(20px) saturate(1.08);
    -webkit-backdrop-filter: blur(20px) saturate(1.08);
  }
  .glass-surface::after {
    content: "";
    position: absolute;
    inset: 0;
    padding: 1px;
    border-radius: inherit;
    pointer-events: none;
    background: var(--rim);
    -webkit-mask: linear-gradient(#fff 0 0) content-box, linear-gradient(#fff 0 0);
    mask: linear-gradient(#fff 0 0) content-box, linear-gradient(#fff 0 0);
    -webkit-mask-composite: xor;
    mask-composite: exclude;
  }
  .card {
    width: 100%;
    max-width: 360px;
    border-radius: 20px;
    padding: 24px;
  }
  @media (min-width: 640px) {
    .card { padding: 32px; }
  }
  .card-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 12px;
  }
  .lang-switch {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-size: 12px;
    color: var(--ink-3);
  }
  .lang-btn {
    width: auto;
    min-height: 0;
    padding: 4px 6px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--ink-3);
    font-size: 12px;
    font-weight: 400;
    cursor: pointer;
    transition: color 140ms ease, background-color 140ms ease;
  }
  .lang-btn:hover { color: var(--ink-2); background: var(--fill-1); }
  .lang-btn[aria-pressed="true"] { color: var(--ink); font-weight: 500; }
  h1 { font-size: 16px; font-weight: 500; margin: 16px 0 0; line-height: 1.4; color: var(--ink); }
  h1.brand-heading { margin: 22px 0 0; line-height: 0; color: var(--ink); }
  .brand-wordmark { display: block; width: calc(27px * 3159 / 977); height: 27px; max-width: 100%; overflow: visible; }
  .desc { font-size: 13.5px; color: var(--ink-2); margin: 6px 0 0; line-height: 1.55; }
  .server-badge {
    display: inline-flex;
    align-items: center;
    margin-top: 12px;
    padding: 4px 10px;
    border-radius: 999px;
    background: var(--fill-1);
    color: var(--ink-2);
    font-size: 12px;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .error-box {
    background: var(--err-bg);
    color: var(--err-fg);
    border-radius: 8px;
    padding: 10px 12px;
    font-size: 12.5px;
    line-height: 1.45;
    margin-top: 16px;
    word-break: break-word;
  }
  form { margin-top: 20px; }
  label { display: block; font-size: 12.5px; font-weight: 500; color: var(--ink-2); margin-bottom: 6px; }
  input[type="url"], input[type="text"] {
    width: 100%;
    height: 40px;
    padding: 0 12px;
    font-size: 13.5px;
    border-radius: 8px;
    border: 1px solid transparent;
    background: var(--fill-1);
    color: var(--ink);
    outline: none;
    transition: background-color 140ms ease, box-shadow 140ms ease;
  }
  input:focus {
    background: var(--fill-2);
    box-shadow: inset 0 0 0 0.5px var(--line-strong);
  }
  .hint { font-size: 12px; color: var(--err-fg); min-height: 16px; margin: 6px 0 12px; }
  .actions { display: flex; flex-direction: column; gap: 10px; margin-top: 24px; }
  .brand-heading + .actions { margin-top: 28px; }
  .server-badge + .actions { margin-top: 22px; }
  form .actions { margin-top: 0; }
  button.btn {
    width: 100%;
    min-height: 40px;
    padding: 0 16px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
    font-size: 14px;
    font-weight: 500;
    border-radius: 8px;
    border: 0;
    cursor: pointer;
    transition: background-color 140ms ease, color 140ms ease, opacity 140ms ease;
  }
  button.btn:focus-visible, .lang-btn:focus-visible {
    outline: 2px solid var(--mark);
    outline-offset: 2px;
  }
  button.primary { background: var(--btn-primary-bg); color: var(--btn-primary-fg); }
  button.primary:hover:not(:disabled) { background: var(--btn-primary-hover); }
  button.primary:disabled { background: var(--fill-2); color: var(--ink-3); cursor: not-allowed; }
  button.secondary { background: var(--fill-1); color: var(--ink); }
  button.secondary:hover:not(:disabled) { background: var(--fill-2); }
  button.ghost { background: transparent; color: var(--ink-2); }
  button.ghost:hover:not(:disabled) { color: var(--ink); background: var(--fill-1); }
  .card-foot { margin-top: 16px; text-align: center; }
  .link-btn {
    width: auto;
    padding: 2px 6px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--ink-2);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    transition: background-color 140ms ease, color 140ms ease;
  }
  .link-btn:hover:not(:disabled) { background: var(--fill-1); color: var(--ink); }
  .link-btn:disabled { opacity: 0.45; cursor: not-allowed; }
  .link-btn:focus-visible { outline: 2px solid var(--mark); outline-offset: 2px; }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    padding: 0;
    margin: -1px;
    overflow: hidden;
    clip: rect(0, 0, 0, 0);
    white-space: nowrap;
    border: 0;
  }
  .spin {
    width: 15px;
    height: 15px;
    border: 2px solid currentColor;
    border-right-color: transparent;
    border-radius: 50%;
    display: inline-block;
    animation: btnSpin 0.8s linear infinite;
  }
  @keyframes btnSpin { to { transform: rotate(360deg); } }
`

var connectCardTmpl = template.Must(template.New("connect-card").Parse(`<!doctype html>
<html lang="{{.Lang}}"{{if .Theme}} data-theme="{{.Theme}}"{{end}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>` + hostPageBaseCSS + cardOnlyCSS + `</style>
</head>
<body>
  <main class="card glass-surface">
    <div class="card-head">
      <div class="brand-tile">{{.BrandMarkSVG}}</div>
      <div class="lang-switch" role="group" aria-label="Language">
        <button type="button" class="lang-btn" id="btn-lang-zh" aria-pressed="{{if .IsZhCN}}true{{else}}false{{end}}">中文</button>
        <span aria-hidden="true">/</span>
        <button type="button" class="lang-btn" id="btn-lang-en" aria-pressed="{{if .IsZhCN}}false{{else}}true{{end}}">EN</button>
      </div>
    </div>
    {{if .BrandWordmarkSVG}}
    <h1 class="brand-heading">{{.BrandWordmarkSVG}}<span class="sr-only">{{.Heading}}</span></h1>
    {{else}}
    <h1>{{.Heading}}</h1>
    {{if .Subtitle}}<p class="desc">{{.Subtitle}}</p>{{end}}
    {{end}}
    {{if .ServerBadge}}<div class="server-badge">{{.ServerBadge}}</div>{{end}}
    {{if .ErrorMessage}}<div class="error-box" id="err-box">{{.ErrorMessage}}</div>{{end}}
    {{if .ShowSignInActions}}
    <div class="actions">
      <button type="button" class="btn primary" id="btn-start-auth">{{.StartAuthLabel}}</button>
    </div>
    <div class="card-foot">
      <button type="button" class="link-btn" id="btn-edit-server">{{.ChangeServerLinkLabel}}</button>
    </div>
    {{else if .ShowAuthActions}}
    <div class="actions">
      <button type="button" class="btn primary" id="btn-reopen-auth">{{.ReopenBrowserLabel}}</button>
      <button type="button" class="btn secondary" id="btn-in-window-auth">{{.InWindowAuthLabel}}</button>
      <button type="button" class="btn ghost" id="btn-cancel-auth">{{.BackLabel}}</button>
    </div>
    {{else}}
    <form id="connect-form" novalidate>
      <label for="server-url">{{.ServerLabel}}</label>
      <input id="server-url" name="url" type="url" autocomplete="off" spellcheck="false"
             placeholder="https://mochy.example.com" value="{{.CurrentURL}}" autofocus>
      <div class="hint" id="hint"></div>
      <div class="actions">
        <button type="submit" class="btn primary">{{.PrimaryLabel}}</button>
        {{if .ShowRestore}}<button type="button" class="btn secondary" id="btn-restore">{{.RestoreDefaultLabel}}</button>{{end}}
        {{if .ShowCancel}}<button type="button" class="btn secondary" id="btn-cancel">{{.CancelLabel}}</button>{{end}}
        {{if .ShowLocal}}<button type="button" class="btn ghost" id="btn-local">{{.SwitchLocalLabel}}</button>{{end}}
      </div>
    </form>
    {{end}}
  </main>
  <script>{{.InitScript}}</script>
</body>
</html>`))

type connectCardView struct {
	Lang                  string
	Theme                 string
	IsZhCN                bool
	Title                 string
	BrandMarkSVG          template.HTML
	BrandWordmarkSVG      template.HTML
	Heading               string
	Subtitle              string
	ServerBadge           string
	CurrentURL            string
	ErrorMessage          string
	ServerLabel           string
	PrimaryLabel          string
	StartAuthLabel        string
	ChangeServerLinkLabel string
	ReopenBrowserLabel    string
	InWindowAuthLabel     string
	SwitchLocalLabel      string
	RestoreDefaultLabel   string
	CancelLabel           string
	BackLabel             string
	ShowSignInActions     bool
	ShowAuthActions       bool
	ShowRestore           bool
	ShowCancel            bool
	ShowLocal             bool
	InitScript            template.JS
}

// connectCardScript builds the initialization script embedded in the built-in
// host page HTML served via Wails' in-memory asset handler.
func connectCardScript(nonce, emptyHint, openingLabel string) (string, error) {
	nonceJSON, err := json.Marshal(nonce)
	if err != nil {
		return "", err
	}
	hintJSON, err := json.Marshal(emptyHint)
	if err != nil {
		return "", err
	}
	openingJSON, err := json.Marshal(openingLabel)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(NONCE, EMPTY_HINT, OPENING_LABEL) {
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
  var startBtn = document.getElementById('btn-start-auth');
  if (startBtn) {
    startBtn.addEventListener('click', function() {
      if (startBtn.disabled) return;
      startBtn.disabled = true;
      var editBtn = document.getElementById('btn-edit-server');
      if (editBtn) editBtn.disabled = true;
      startBtn.innerHTML = '<span class="spin" aria-hidden="true"></span><span></span>';
      startBtn.lastChild.textContent = OPENING_LABEL;
      post({ type: 'mochy:card-action', nonce: NONCE, action: 'start-auth' });
    });
  }
  function bind(id, action, extra) {
    var el = document.getElementById(id);
    if (el) el.addEventListener('click', function() {
      var payload = { type: 'mochy:card-action', nonce: NONCE, action: action };
      if (extra) {
        for (var k in extra) payload[k] = extra[k];
      }
      if (action === 'set-locale') {
        var urlInput = document.getElementById('server-url');
        if (urlInput) payload.draft = urlInput.value;
      }
      post(payload);
    });
  }
  bind('btn-restore', 'restore_default');
  bind('btn-cancel', 'cancel');
  bind('btn-local', 'switch_local');
  bind('btn-reopen-auth', 'reopen-auth');
  bind('btn-in-window-auth', 'in-window-auth');
  bind('btn-cancel-auth', 'cancel-auth');
  bind('btn-edit-server', 'edit-server');
  bind('btn-lang-zh', 'set-locale', { locale: 'zh-CN' });
  bind('btn-lang-en', 'set-locale', { locale: 'en' });
})(%s, %s, %s);`, nonceJSON, hintJSON, openingJSON), nil
}

// renderConnectCard renders the self-contained HTML for the built-in host page.
func renderConnectCard(d connectCardData) (string, error) {
	cp := copyForLocale(d.Locale)
	theme := normalizeStoredTheme(d.Theme)
	if d.Mode == cardModeLaunch {
		return renderLaunchPageHTML(launchPageView{Lang: cp.Lang, Theme: theme})
	}
	script, err := connectCardScript(d.Nonce, cp.CardServerHint, cp.CardOpeningBrowser)
	if err != nil {
		return "", err
	}
	canRestore := d.DefaultURL != "" && d.DefaultURL != d.CurrentURL
	v := connectCardView{
		Lang:                cp.Lang,
		Theme:               theme,
		IsZhCN:              d.Locale == localeZhCN,
		Title:               "Mochy",
		BrandMarkSVG:        template.HTML(mochyBrandMarkSVG),
		CurrentURL:          d.CurrentURL,
		ErrorMessage:        d.ErrorMessage,
		ServerLabel:         cp.CardServerLabel,
		StartAuthLabel:      cp.CardStartAuth,
		ReopenBrowserLabel:  cp.CardReopenBrowser,
		InWindowAuthLabel:   cp.CardInWindowAuth,
		SwitchLocalLabel:    cp.CardSwitchLocal,
		RestoreDefaultLabel: cp.CardRestoreDefault,
		CancelLabel:         cp.Cancel,
		BackLabel:           cp.CardBack,
		InitScript:          template.JS(script),
	}
	switch d.Mode {
	case cardModeSignIn:
		v.Heading = "Mochy"
		v.BrandWordmarkSVG = template.HTML(mochyBrandWordmarkSVG)
		if d.CurrentURL != "" && (d.DefaultURL == "" || d.CurrentURL != d.DefaultURL) {
			v.ServerBadge = hostOf(d.CurrentURL)
		}
		v.ChangeServerLinkLabel = cp.CardChangeServerLink
		v.ShowSignInActions = true
	case cardModeEdit:
		v.Heading = cp.CardEditHeading
		v.PrimaryLabel = cp.CardEditPrimary
		v.ShowRestore = canRestore
		v.ShowCancel = true
	case cardModeError:
		v.Heading = cp.CardErrorHeading
		v.Subtitle = cp.CardErrorSubtitle
		v.PrimaryLabel = cp.CardErrorPrimary
		v.ShowRestore = canRestore
		v.ShowLocal = true
	case cardModeAuth:
		v.Heading = cp.CardAuthHeading
		v.Subtitle = cp.CardAuthSubtitle
		v.ShowAuthActions = true
	default:
		v.Heading = cp.CardSetupHeading
		v.Subtitle = cp.CardSetupSubtitle
		v.PrimaryLabel = cp.CardSetupPrimary
		v.ShowRestore = canRestore
		v.ShowLocal = true
	}
	var b strings.Builder
	if err := connectCardTmpl.Execute(&b, v); err != nil {
		return "", fmt.Errorf("render connect card: %w", err)
	}
	return b.String(), nil
}

// parseCardAction parses and validates a host-page message against the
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
	case "connect", "cancel", "switch_local", "restore_default", "start-auth", "reopen-auth", "in-window-auth", "cancel-auth", "edit-server":
		return act, true
	case "set-locale":
		if act.Locale == string(localeZhCN) || act.Locale == string(localeEn) {
			return act, true
		}
		return cardAction{}, false
	default:
		return cardAction{}, false
	}
}
