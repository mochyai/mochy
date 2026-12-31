//go:build darwin || linux || windows

package main

import (
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const hostPagePathPrefix = "/_host/"

type oneTimeHostPage struct {
	id   string
	html string
}

func hostPageBaseForOS(goos string) string {
	if goos == "windows" {
		return "http://wails.localhost" + hostPagePathPrefix
	}
	return "wails://localhost" + hostPagePathPrefix
}

func hostPageURLForOS(goos, id string) string {
	return hostPageBaseForOS(goos) + id
}

func hostPageURL(id string) string {
	return hostPageURLForOS(runtime.GOOS, id)
}

// isHostPageOrigin validates that a raw message originated from a desktop
// built-in host page served through Wails' in-memory asset scheme.
func isHostPageOrigin(goos string, info *application.OriginInfo) bool {
	if info == nil {
		return false
	}
	prefix := hostPageBaseForOS(goos)
	if !strings.HasPrefix(info.Origin, prefix) {
		return false
	}
	if goos == "windows" && info.TopOrigin != "" && !strings.HasPrefix(info.TopOrigin, prefix) {
		return false
	}
	return isNotSubframeOrigin(goos, info)
}

func newCardRenderState(cm cardMode, html, nonce string, single bool, target application.Window) cardRenderState {
	pageID := newCardNonce()
	return cardRenderState{
		active: true,
		mode:   cm,
		pageID: pageID,
		url:    hostPageURL(pageID),
		html:   html,
		nonce:  nonce,
		single: single,
		target: target,
	}
}

func (w *windows) clearHostPagesLocked() {
	w.card = cardRenderState{}
	w.oneTime = oneTimeHostPage{}
}

func (w *windows) registerOneTimePage(html string) string {
	id := newCardNonce()
	w.mu.Lock()
	w.oneTime = oneTimeHostPage{id: id, html: html}
	w.mu.Unlock()
	return hostPageURL(id)
}

// serveHostPage serves built-in desktop host pages (connection/auth cards and
// the one-time OIDC completion POST form) through Wails' in-memory asset
// handler without opening a local TCP port or calling SetHTML.
//
// The one-time page wipes its credential-bearing HTML immediately on the first
// GET while keeping its ID so a later Windows WebView2 crash recovery restoring
// lastNavigatedURL redirects cleanly to w.webURL instead of landing on a 404.
func (w *windows) serveHostPage(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := strings.CutPrefix(r.URL.Path, hostPagePathPrefix)
	if !ok || id == "" || strings.Contains(id, "/") {
		http.NotFound(rw, r)
		return
	}
	var body, redirectURL string
	var found bool
	w.mu.Lock()
	switch {
	case w.card.active && id == w.card.pageID:
		body = w.card.html
		found = true
	case id == w.oneTime.id && w.oneTime.html != "":
		body = w.oneTime.html
		found = true
		if r.Method == http.MethodGet {
			w.oneTime.html = ""
		}
	case id == w.oneTime.id && w.mode == modeWeb && !w.card.active && w.webURL != "":
		redirectURL = w.webURL
	}
	w.mu.Unlock()
	if redirectURL != "" {
		rw.Header().Set("Cache-Control", "no-store")
		http.Redirect(rw, r, redirectURL, http.StatusSeeOther)
		return
	}
	if !found {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("Referrer-Policy", "no-referrer")
	rw.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.WriteString(rw, body); err != nil {
		slog.Warn("desktop: write host page", "err", err)
	}
}

const mochyMarkPath = `M71.17 41.35C66.35 30.53 52.95 25.84 41.51 30.94C30.07 36.03 24.59 49.12 29.41 59.94C29.63 60.43 29.86 60.91 30.11 61.37Q39.85 58.87 51.62 53.63Q63.39 48.39 71.76 42.83C71.58 42.34 71.38 41.84 71.17 41.35ZM26.02 65.36Q37.79 63.05 52.83 56.35Q67.87 49.66 77.46 42.46Q77.74 42.25 78 42.05Q82.63 38.51 84.49 35.85Q85.16 34.9 85.32 34.27Q84.75 33.98 83.59 33.84Q80.37 33.44 74.65 34.51Q72.88 34.84 71.03 35.27Q68.88 32.45 65.93 30.42Q69.88 29.34 73.55 28.65Q88.21 25.9 90.85 31.81Q93.48 37.72 81.63 46.78Q81.33 47.01 81.03 47.23Q70.9 54.83 55.25 61.8Q39.6 68.77 27.18 71.21Q26.81 71.28 26.45 71.35Q11.79 74.1 9.15 68.19Q6.52 62.28 18.37 53.22Q21.34 50.95 24.79 48.74Q24.33 52.29 24.99 55.77Q23.43 56.86 22 57.95Q17.37 61.49 15.51 64.15Q14.84 65.1 14.68 65.73Q15.25 66.02 16.41 66.16Q19.63 66.56 25.35 65.49Q25.69 65.43 26.02 65.36ZM41.27 53.72L38.56 47.64Q38.51 47.52 38.47 47.4Q38.43 47.28 38.4 47.15Q38.37 47.03 38.36 46.9Q38.34 46.77 38.34 46.64Q38.33 46.51 38.34 46.38Q38.35 46.25 38.37 46.12Q38.4 46 38.43 45.87Q38.46 45.75 38.51 45.63Q38.56 45.51 38.61 45.39Q38.67 45.28 38.74 45.17Q38.81 45.06 38.89 44.95Q38.97 44.85 39.06 44.76Q39.15 44.66 39.25 44.58Q39.34 44.5 39.45 44.42Q39.55 44.35 39.67 44.28Q39.78 44.22 39.9 44.17Q40.02 44.11 40.14 44.07Q40.26 44.03 40.39 44Q40.51 43.97 40.64 43.96Q40.77 43.94 40.9 43.94Q41.03 43.94 41.16 43.94Q41.29 43.95 41.41 43.98Q41.54 44 41.67 44.03Q41.79 44.07 41.91 44.11Q42.03 44.16 42.15 44.22Q42.26 44.27 42.37 44.34Q42.48 44.41 42.59 44.49Q42.69 44.57 42.78 44.66Q42.87 44.75 42.96 44.85Q43.04 44.95 43.12 45.05Q43.19 45.16 43.26 45.27Q43.32 45.38 43.37 45.5L46.08 51.58Q46.13 51.7 46.18 51.82Q46.22 51.95 46.24 52.07Q46.27 52.2 46.29 52.33Q46.31 52.45 46.31 52.58Q46.31 52.71 46.3 52.84Q46.29 52.97 46.27 53.1Q46.25 53.23 46.22 53.35Q46.18 53.48 46.13 53.6Q46.09 53.72 46.03 53.83Q45.97 53.95 45.9 54.06Q45.83 54.17 45.75 54.27Q45.68 54.37 45.59 54.46Q45.5 54.56 45.4 54.64Q45.3 54.73 45.2 54.8Q45.09 54.88 44.98 54.94Q44.87 55.01 44.75 55.06Q44.63 55.11 44.51 55.15Q44.38 55.19 44.26 55.22Q44.13 55.25 44 55.27Q43.87 55.28 43.75 55.28Q43.62 55.29 43.49 55.28Q43.36 55.27 43.23 55.25Q43.1 55.23 42.98 55.19Q42.85 55.16 42.73 55.11Q42.61 55.06 42.5 55.01Q42.38 54.95 42.27 54.88Q42.16 54.81 42.06 54.73Q41.96 54.65 41.86 54.56Q41.77 54.47 41.69 54.38Q41.6 54.28 41.53 54.17Q41.45 54.07 41.39 53.95Q41.32 53.84 41.27 53.72ZM51.09 42.06Q51.04 41.95 51 41.82Q50.96 41.7 50.93 41.57Q50.9 41.45 50.88 41.32Q50.87 41.19 50.86 41.06Q50.86 40.93 50.87 40.8Q50.88 40.68 50.9 40.55Q50.92 40.42 50.96 40.3Q50.99 40.17 51.04 40.05Q51.08 39.93 51.14 39.81Q51.2 39.7 51.27 39.59Q51.34 39.48 51.42 39.38Q51.5 39.28 51.58 39.18Q51.67 39.09 51.77 39Q51.87 38.92 51.98 38.84Q52.08 38.77 52.19 38.7Q52.31 38.64 52.42 38.59Q52.54 38.54 52.66 38.49Q52.79 38.45 52.91 38.43Q53.04 38.4 53.17 38.38Q53.3 38.36 53.43 38.36Q53.56 38.36 53.68 38.37Q53.81 38.38 53.94 38.4Q54.07 38.42 54.19 38.45Q54.32 38.49 54.44 38.54Q54.56 38.58 54.67 38.64Q54.79 38.7 54.9 38.77Q55.01 38.84 55.11 38.92Q55.21 38.99 55.31 39.08Q55.4 39.17 55.49 39.27Q55.57 39.37 55.65 39.47Q55.72 39.58 55.78 39.69Q55.85 39.8 55.9 39.92L58.61 46Q58.66 46.12 58.7 46.25Q58.74 46.37 58.77 46.49Q58.8 46.62 58.82 46.75Q58.83 46.88 58.83 47.01Q58.84 47.14 58.83 47.26Q58.82 47.39 58.8 47.52Q58.78 47.65 58.74 47.77Q58.71 47.9 58.66 48.02Q58.61 48.14 58.56 48.26Q58.5 48.37 58.43 48.48Q58.36 48.59 58.28 48.69Q58.2 48.79 58.11 48.89Q58.02 48.98 57.93 49.07Q57.83 49.15 57.72 49.23Q57.62 49.3 57.5 49.36Q57.39 49.43 57.27 49.48Q57.16 49.53 57.03 49.57Q56.91 49.61 56.78 49.64Q56.66 49.67 56.53 49.69Q56.4 49.7 56.27 49.71Q56.14 49.71 56.01 49.7Q55.88 49.69 55.76 49.67Q55.63 49.65 55.5 49.61Q55.38 49.58 55.26 49.53Q55.14 49.49 55.02 49.43Q54.91 49.37 54.8 49.3Q54.69 49.23 54.59 49.15Q54.48 49.07 54.39 48.99Q54.3 48.9 54.21 48.8Q54.13 48.7 54.05 48.59Q53.98 48.49 53.91 48.38Q53.85 48.26 53.8 48.15L51.09 42.06ZM56.47 64.52Q48.02 68.28 40.44 70.76C45.21 72.63 50.68 72.54 55.77 70.27L61.2 67.85C66.3 65.58 70.02 61.58 71.83 56.79Q64.91 60.76 56.47 64.52Z`

const mochyBrandMarkSVG = `<svg viewBox="0.78 0.78 98.43 98.43" aria-hidden="true"><path fill="currentColor" d="` + mochyMarkPath + `"/></svg>`

const mochyLaunchMarkSVG = `<svg class="launch-mark" viewBox="6 25 88 50" aria-hidden="true"><path fill="currentColor" d="` + mochyMarkPath + `"/></svg>`

const mochyWordmarkPath = `M71.5 0L71.5 -745L201.5 -745L480.75 -366L418.5 -366L691.5 -745L821.5 -745L821.5 0L685.25 0L685.25 -589.75L738.25 -576.75L454.5 -200L438.5 -200L162.5 -576.75L207.75 -589.75L207.75 0L71.5 0ZM1199.5 12Q1119.75 12 1054.38 -24.88Q989 -61.75 950.25 -126Q911.5 -190.25 911.5 -272Q911.5 -354.25 950.13 -418Q988.75 -481.75 1054 -518.63Q1119.25 -555.5 1199.5 -555.5Q1279.75 -555.5 1344.63 -518.75Q1409.5 -482 1448 -418.25Q1486.5 -354.5 1486.5 -272Q1486.5 -190 1447.63 -125.75Q1408.75 -61.5 1343.88 -24.75Q1279 12 1199.5 12ZM1199.5 -108Q1243.75 -108 1277.5 -129Q1311.25 -150 1330.75 -187.25Q1350.25 -224.5 1350.25 -272Q1350.25 -319.5 1330.75 -356.13Q1311.25 -392.75 1277.5 -414.13Q1243.75 -435.5 1199.5 -435.5Q1155.25 -435.5 1121.13 -414.13Q1087 -392.75 1067.38 -356.13Q1047.75 -319.5 1047.75 -272Q1047.75 -224.5 1067.38 -187.25Q1087 -150 1121.13 -129Q1155.25 -108 1199.5 -108ZM1827.75 12Q1746.5 12 1682.38 -25.38Q1618.25 -62.75 1580.88 -127.38Q1543.5 -192 1543.5 -272.75Q1543.5 -353.5 1580.5 -417.63Q1617.5 -481.75 1682 -518.63Q1746.5 -555.5 1827.75 -555.5Q1886 -555.5 1936 -535.25Q1986 -515 2022.25 -479.25Q2058.5 -443.5 2074.75 -395.25L1960.25 -344.5Q1944.75 -386 1909.38 -410.75Q1874 -435.5 1827.75 -435.5Q1785.25 -435.5 1751.75 -414.63Q1718.25 -393.75 1699 -356.63Q1679.75 -319.5 1679.75 -271.75Q1679.75 -224.25 1699 -187.13Q1718.25 -150 1751.75 -129Q1785.25 -108 1827.75 -108Q1874 -108 1909.63 -132.75Q1944.5 -157.5 1960.25 -199.5L2074.75 -147.5Q2059.25 -101.75 2023 -65.5Q1986.75 -29.25 1936.75 -8.63Q1886.75 12 1827.75 12ZM2153.5 0L2153.5 -757L2284.75 -757L2284.75 -436.5L2267 -455.5Q2286.25 -505.25 2329.5 -530.38Q2372.75 -555.5 2430.5 -555.5Q2491.25 -555.5 2537.5 -529.5Q2583.75 -503.5 2609.88 -457.25Q2636 -411 2636 -350.25L2636 0L2504.75 0L2504.75 -319Q2504.75 -355.25 2490.88 -381Q2477 -406.75 2452.25 -421.13Q2427.5 -435.5 2395 -435.5Q2363.25 -435.5 2338 -421.13Q2312.75 -406.75 2298.75 -380.88Q2284.75 -355 2284.75 -319L2284.75 0L2153.5 0ZM2783 220Q2761 220 2740 216.38Q2719 212.75 2702.25 204.5L2702.25 94.75Q2715.25 98 2733.38 100.88Q2751.5 103.75 2767.5 103.75Q2812.75 103.75 2833.5 83.25Q2854.25 62.75 2869.5 28.75L2905.75 -55L2903.75 55.25L2667 -543.5L2808 -543.5L2973.75 -101.5L2923.5 -101.5L3089 -543.5L3230.5 -543.5L2993.75 55.25Q2973.25 107 2943.13 144.25Q2913 181.5 2873.38 200.75Q2833.75 220 2783 220Z`

const mochyBrandWordmarkSVG = `<svg class="brand-wordmark" viewBox="71.5 -757 3159 977" aria-hidden="true"><path fill="currentColor" d="` + mochyWordmarkPath + `"/></svg>`

const mochyLaunchWordmarkSVG = `<svg class="launch-wordmark" viewBox="71.5 -757 3159 977" aria-hidden="true"><path fill="currentColor" d="` + mochyWordmarkPath + `"/></svg>`

const hostPageDarkVarsCSS = `
    --canvas: #0d0d0e;
    --canvas: oklch(0.158 0.0028 286);
    --plate: rgba(30,30,34,0.74);
    --plate: oklch(0.215 0.0040 286 / 0.74);
    --ink: #ebebee;
    --ink: oklch(0.938 0.0018 286);
    --ink-2: #b6b6be;
    --ink-2: oklch(0.780 0.0043 286);
    --ink-3: #9c9ca6;
    --ink-3: oklch(0.700 0.0043 286);
    --fill-1: rgba(235,235,242,0.065);
    --fill-1: oklch(0.920 0.0050 286 / 0.065);
    --fill-2: rgba(215,215,224,0.10);
    --fill-2: oklch(0.850 0.0050 286 / 0.10);
    --line: rgba(242,242,248,0.085);
    --line: oklch(0.950 0.0050 286 / 0.085);
    --line-strong: rgba(242,242,248,0.16);
    --line-strong: oklch(0.950 0.0050 286 / 0.16);
    --mark: oklch(0.750 0.1000 286);
    --btn-primary-bg: #ebebee;
    --btn-primary-bg: oklch(0.938 0.0018 286);
    --btn-primary-fg: #121215;
    --btn-primary-fg: oklch(0.155 0.0022 286);
    --btn-primary-hover: #d8d8de;
    --btn-primary-hover: oklch(0.875 0.0018 286);
    --brand-ground: #303030;
    --brand-ground: oklch(0.31 0 0);
    --brand-fg: #ffffff;
    --err-bg: rgba(239,68,68,0.14);
    --err-fg: #fca5a5;
    --elev-1: 0 2px 6px -2px rgba(0,0,0,0.22), 0 14px 36px -10px rgba(0,0,0,0.30), 0 24px 56px -16px rgba(0,0,0,0.22);
    --rim: linear-gradient(135deg, rgba(255,255,255,0.15) 0%, rgba(255,255,255,0.05) 45%, rgba(255,255,255,0.08) 100%);
`

// hostPageBaseCSS defines Mochy's shared light/dark material tokens, base page
// reset, and brand tile shared by connectCardTmpl, launchPageTmpl, and
// authCallbackDoneTmpl.
const hostPageBaseCSS = `
  :root {
    color-scheme: light dark;
    --canvas: #ededf1;
    --canvas: oklch(0.948 0.0046 286);
    --plate: rgba(255,255,255,0.74);
    --plate: oklch(0.990 0.0019 286 / 0.74);
    --ink: #242428;
    --ink: oklch(0.265 0.0031 286);
    --ink-2: #575760;
    --ink-2: oklch(0.450 0.0045 286);
    --ink-3: #6c6c75;
    --ink-3: oklch(0.530 0.0043 286);
    --fill-1: rgba(45,45,54,0.05);
    --fill-1: oklch(0.320 0.0060 286 / 0.052);
    --fill-2: rgba(75,75,88,0.10);
    --fill-2: oklch(0.450 0.0060 286 / 0.10);
    --line: rgba(34,34,42,0.08);
    --line: oklch(0.240 0.0060 286 / 0.08);
    --line-strong: rgba(34,34,42,0.15);
    --line-strong: oklch(0.240 0.0060 286 / 0.15);
    --mark: oklch(0.520 0.1420 286);
    --btn-primary-bg: #242428;
    --btn-primary-bg: oklch(0.265 0.0031 286);
    --btn-primary-fg: #fdfdfd;
    --btn-primary-hover: #35353c;
    --btn-primary-hover: oklch(0.335 0.0031 286);
    --brand-ground: #131316;
    --brand-ground: oklch(0.1785 0.0041 285.98);
    --brand-fg: #ffffff;
    --err-bg: rgba(220,38,38,0.09);
    --err-fg: #b91c1c;
    --elev-1: 0 2px 5px -2px rgba(0,0,0,0.055), 0 12px 32px -8px rgba(0,0,0,0.065), 0 24px 56px -16px rgba(0,0,0,0.045);
    --rim: linear-gradient(135deg, rgba(255,255,255,0.86) 0%, rgba(255,255,255,0.32) 45%, rgba(255,255,255,0.55) 100%);
  }
  :root[data-theme="light"] {
    color-scheme: light;
  }
  :root[data-theme="dark"] {
    color-scheme: dark;
` + hostPageDarkVarsCSS + `  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
` + hostPageDarkVarsCSS + `    }
  }
  * { box-sizing: border-box; }
  html, body {
    height: 100%;
    margin: 0;
    background: var(--canvas);
    color: var(--ink);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Microsoft YaHei", sans-serif;
    -webkit-font-smoothing: antialiased;
  }
  body {
    display: flex;
    align-items: center;
    justify-content: center;
    padding: calc(24px + var(--desktop-top-strip, 0px)) 24px 24px;
  }
  .brand-tile {
    width: 48px;
    height: 48px;
    border-radius: 12px;
    overflow: hidden;
    background: var(--brand-ground);
    color: var(--brand-fg);
    box-shadow: 0 1px 2px rgba(0,0,0,0.14);
    flex-shrink: 0;
  }
  .brand-tile svg { display: block; width: 100%; height: 100%; }
`

const launchPageCSS = `
  .launch-stage {
    position: fixed;
    inset: var(--desktop-top-strip, 0px) 0 0 0;
    display: grid;
    grid-template-rows: minmax(24px, 1fr) auto minmax(48px, 1.22fr);
    justify-items: center;
    padding: 24px;
  }
  .launch-core {
    grid-row: 2;
    position: relative;
    --word-w: clamp(84px, calc(66px + 4.5vmin), 104px);
    --mark-w: calc(var(--word-w) * 0.94);
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
  }
  .launch-mark {
    display: block;
    width: var(--mark-w);
    aspect-ratio: 88 / 50;
    overflow: visible;
    color: var(--ink);
  }
  .launch-wordmark {
    display: block;
    margin-top: calc(var(--word-w) * 0.175);
    width: var(--word-w);
    aspect-ratio: 3159 / 977;
    overflow: visible;
    color: var(--ink);
  }
  .launch-track {
    margin-top: calc(var(--word-w) * 0.22);
    width: calc(var(--word-w) * 0.84);
    height: 2px;
    border-radius: 999px;
    background: var(--line);
    overflow: hidden;
    position: relative;
  }
  .launch-filament {
    position: absolute;
    inset: 0 auto 0 0;
    width: 44%;
    border-radius: 999px;
    background: linear-gradient(90deg, transparent, var(--ink-2), transparent);
    animation: launchGlide 1.55s cubic-bezier(0.4, 0, 0.2, 1) infinite;
  }
  @keyframes launchGlide {
    0% { transform: translateX(-110%); opacity: 0.35; }
    50% { opacity: 0.95; }
    100% { transform: translateX(245%); opacity: 0.35; }
  }
  .launch-meta {
    position: absolute;
    top: calc(100% + 18px);
    left: 50%;
    transform: translateX(-50%);
    max-width: calc(100vw - 48px);
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 8px;
    white-space: nowrap;
  }
  .launch-sub {
    font-size: 13px;
    color: var(--ink-3);
    margin: 0;
    line-height: 1.45;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  @media (prefers-reduced-motion: reduce) {
    .launch-filament { animation: none; left: 28%; opacity: 0.45; }
  }
`

var launchPageTmpl = template.Must(template.New("launch-page").Parse(`<!doctype html>
<html lang="{{.Lang}}"{{if .Theme}} data-theme="{{.Theme}}"{{end}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Mochy</title>
<style>` + hostPageBaseCSS + launchPageCSS + `</style>
</head>
<body>
  <main class="launch-stage" role="status" aria-label="Loading">
    <div class="launch-core">
      {{.LaunchMarkSVG}}
      {{.LaunchWordmarkSVG}}
      <div class="launch-track" aria-hidden="true"><div class="launch-filament"></div></div>
      {{if or .Subtitle .FormAction}}
      <div class="launch-meta">
        {{if .Subtitle}}<p class="launch-sub">{{.Subtitle}}</p>{{end}}
        {{if .FormAction}}
        <form id="auth-complete-form" method="POST" action="{{.FormAction}}">
          <input type="hidden" name="handoff" value="{{.FormHandoff}}">
          <input type="hidden" name="verifier" value="{{.FormVerifier}}">
          <noscript><button type="submit">{{.ContinueLabel}}</button></noscript>
        </form>
        {{end}}
      </div>
      {{end}}
    </div>
  </main>
  {{if .InitScript}}<script>{{.InitScript}}</script>{{end}}
</body>
</html>`))

type launchPageView struct {
	Lang              string
	Theme             string
	LaunchMarkSVG     template.HTML
	LaunchWordmarkSVG template.HTML
	Subtitle          string
	FormAction        string
	FormHandoff       string
	FormVerifier      string
	ContinueLabel     string
	InitScript        template.JS
}

func renderLaunchPageHTML(v launchPageView) (string, error) {
	v.LaunchMarkSVG = template.HTML(mochyLaunchMarkSVG)
	v.LaunchWordmarkSVG = template.HTML(mochyLaunchWordmarkSVG)
	var b strings.Builder
	if err := launchPageTmpl.Execute(&b, v); err != nil {
		return "", fmt.Errorf("render launch page: %w", err)
	}
	return b.String(), nil
}
