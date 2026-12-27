// Color rule: one hue in, every color token out.
//
// Neutrals carry a trace of the preset's hue (light chroma ≤ 0.006, dark ≤ 0.005,
// graphite none). The accent uses 80% of the hue's gamut, capped at 0.142 in light
// and 0.100 in dark. Shadows have no hue.
//
// The main pane is glass over a lit canvas. The window light lives on the body only,
// so every pane shares one scene. Fit the inks at its brightest and darkest corners.
//
// Modern tokens are emitted as oklch(); the shadcn roles (--background, --primary, ...) are
// emitted as HSL triplets of the composited color, so `hsl(var(--x) / a)` keeps working.

export type Scheme = 'light' | 'dark'
export type LightStyle = 'clear' | 'classic'
export type AccentPresetId =
  | 'violet'
  | 'indigo'
  | 'steel'
  | 'pine'
  | 'champagne'
  | 'rose'
  | 'berry'
  | 'iris'
  | 'graphite'

export interface AccentPreset {
  id: AccentPresetId
  name: string
  h: number
  /** Fixed accent lightness; yellow only exists light, so champagne keeps its own. */
  l?: number
  /** Fixed accent chroma. */
  c?: number
  neutral?: boolean
}

export const ACCENT_PRESETS: readonly AccentPreset[] = [
  { id: 'violet', name: '紫', h: 286 },
  { id: 'indigo', name: '靛蓝', h: 264 },
  { id: 'steel', name: '钢蓝', h: 240 },
  { id: 'pine', name: '松绿', h: 168 },
  { id: 'champagne', name: '香槟金', h: 66, l: 0.76, c: 0.07 },
  { id: 'rose', name: '绯红', h: 10 },
  { id: 'berry', name: '莓红', h: 345 },
  { id: 'iris', name: '鸢尾', h: 318 },
  { id: 'graphite', name: '石墨', h: 0, neutral: true },
]
export const DEFAULT_ACCENT: AccentPresetId = 'violet'

export const isAccentPresetId = (value: string): value is AccentPresetId =>
  ACCENT_PRESETS.some((p) => p.id === value)

type Rgb = [number, number, number]
interface Lch {
  L: number
  C: number
  H: number
  a: number
}

// OKLCH -> linear sRGB (Ottosson)
function linear(L: number, C: number, H: number): Rgb {
  const a = C * Math.cos((H * Math.PI) / 180)
  const b = C * Math.sin((H * Math.PI) / 180)
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ]
}
const clamp01 = (x: number) => Math.min(1, Math.max(0, x))
const encode = (x: number) => (x <= 0.0031308 ? 12.92 * x : 1.055 * x ** (1 / 2.4) - 0.055)
const decode = (x: number) => (x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4)

export function maxChroma(L: number, H: number): number {
  let lo = 0
  let hi = 0.4
  for (let i = 0; i < 28; i++) {
    const mid = (lo + hi) / 2
    if (linear(L, mid, H).every((x) => x >= -1e-4 && x <= 1 + 1e-4)) lo = mid
    else hi = mid
  }
  return lo
}
const luminance = (L: number, C: number, H: number) => {
  const [r, g, b] = linear(L, C, H).map(clamp01) as Rgb
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const rgbLuminance = (c: Rgb) => {
  const [r, g, b] = c.map(decode) as Rgb
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
/** Relative luminance of an oklch() token, for contrast checks. */
export function oklchLuminance(token: string): number {
  const [L = 0, C = 0, H = 0] = token.match(/[\d.]+/g)?.map(Number) ?? []
  return luminance(L, C, H)
}
export const contrast = (a: number, b: number) => (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)

// gamma sRGB, which is where CSS composites alpha
const toRgb = ({ L, C, H }: Lch): Rgb => linear(L, C, H).map((x) => encode(clamp01(x))) as Rgb
const over = (top: Lch, back: Rgb): Rgb =>
  toRgb(top).map((x, i) => x * top.a + (back[i] ?? 0) * (1 - top.a)) as Rgb
function rgbToOklch(c: Rgb): { L: number; C: number; H: number } {
  const [r, g, b] = c.map(decode) as Rgb
  const l = Math.cbrt(0.4122214708 * r + 0.5363015887 * g + 0.0514459929 * b)
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  const A = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s
  const B = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s
  const C = Math.hypot(A, B)
  return {
    L: 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    C,
    H: C < 1e-6 ? 0 : ((Math.atan2(B, A) * 180) / Math.PI + 360) % 360,
  }
}
/** The translucent layer (at `alpha`) that composites to `target` over `back`. */
const layer = (target: Rgb, back: Rgb, alpha: number): Rgb =>
  target.map((t, i) => {
    const b = back[i] ?? 0
    return clamp01(b + (t - b) / alpha)
  }) as Rgb
/**
 * A tint of `accent` at lightness `L`: k·A + b per gamma channel, so the channels keep the
 * accent's ratios and the tint keeps its HSL hue exactly; b is found by bisection.
 */
function tintFromAccent(accent: Rgb, k: number, L: number): Rgb {
  let lo = -1
  let hi = 1
  for (let i = 0; i < 40; i++) {
    const mid = (lo + hi) / 2
    if (rgbToOklch(accent.map((v) => clamp01(k * v + mid)) as Rgb).L < L) lo = mid
    else hi = mid
  }
  const b = (lo + hi) / 2
  return accent.map((v) => clamp01(k * v + b)) as Rgb
}

const ok = ({ L, C, H, a }: Lch) =>
  `oklch(${L.toFixed(3)} ${C.toFixed(4)} ${Number.isInteger(H) ? H : H.toFixed(1)}${a === 1 ? '' : ` / ${a}`})`
const rgbCss = (c: Rgb, a = 1) =>
  `rgb(${c.map((x) => (x * 100).toFixed(2) + '%').join(' ')}${a < 1 ? ` / ${a}` : ''})`
/** HSL channel triplet, the shadcn role format consumed as hsl(var(--x)). */
function hslTriplet([r, g, b]: Rgb): string {
  const max = Math.max(r, g, b)
  const min = Math.min(r, g, b)
  const l = (max + min) / 2
  const d = max - min
  let h = 0
  let s = 0
  if (d > 1e-6) {
    s = d / (1 - Math.abs(2 * l - 1))
    if (max === r) h = ((g - b) / d) % 6
    else if (max === g) h = (b - r) / d + 2
    else h = (r - g) / d + 4
    h = (h * 60 + 360) % 360
  }
  return `${h.toFixed(1)} ${(s * 100).toFixed(1)}% ${(l * 100).toFixed(1)}%`
}

const CANVAS = { light: 0.948, dark: 0.158 }
const ACCENT_L = { light: 0.52, dark: 0.75 }
const ACCENT_SHARE = 0.8
const ACCENT_CHROMA_CAP = { light: 0.142, dark: 0.1 }
const ON = { light: 0.995, dark: 0.195 }
// The accent's own fill ladder, as fill-1/fill-2 are the neutral one: step 1 for a tint at
// rest, a hover or a selection, step 2 for a hover over a step-1 tint. Champagne's light swatch
// is pale, so its steps are heavier to weigh the same; graphite's light accent is near black,
// so its light steps are a mid grey instead.
const ACCENT_FILL = {
  light: { hue: [0.08, 0.145], pale: [0.14, 0.22], neutral: [0.095, 0.155] },
  dark: { hue: [0.14, 0.22], pale: [0.14, 0.22], neutral: [0.105, 0.165] },
} as const
// The user bubble is the accent itself, lightened: its target over the pane is k·A + b at
// lightness L (tintFromAccent), laid down as a TINT_ALPHA layer. Light L is the highest at
// which every preset's layer still lands inside sRGB over the pane.
export const USER_BUBBLE = { light: { k: 0.22, L: 0.927 }, dark: { k: 0.3, L: 0.275 } }
export const TINT_ALPHA = 0.3

export type PaletteTokens = Record<string, string>

// The thinking slider's own colours, the one place outside the preset's hue: a sky blue fill
// and, at a model's strongest level, deep blue running into violet (after Codex's slider).
// Fixed per scheme like the danger paint, so every preset shows the same slider. The inks are
// the text forms, fitted to clear 4.5:1 on the card.
const THINKING: Record<Scheme, Record<string, Lch>> = {
  light: {
    '--thinking': { L: 0.595, C: 0.2031, H: 261.3, a: 1 },
    '--thinking-ink': { L: 0.51, C: 0.19, H: 261.3, a: 1 },
    '--thinking-ultra-from': { L: 0.417, C: 0.1874, H: 268.5, a: 1 },
    '--thinking-ultra-mid': { L: 0.6, C: 0.21, H: 294, a: 1 },
    '--thinking-ultra-to': { L: 0.56, C: 0.19, H: 287, a: 1 },
    '--thinking-ultra-ink': { L: 0.5, C: 0.205, H: 294, a: 1 },
  },
  dark: {
    '--thinking': { L: 0.595, C: 0.2031, H: 261.3, a: 1 },
    '--thinking-ink': { L: 0.72, C: 0.155, H: 261.3, a: 1 },
    '--thinking-ultra-from': { L: 0.417, C: 0.1874, H: 268.5, a: 1 },
    '--thinking-ultra-mid': { L: 0.665, C: 0.1945, H: 294, a: 1 },
    '--thinking-ultra-to': { L: 0.584, C: 0.1867, H: 287, a: 1 },
    '--thinking-ultra-ink': { L: 0.74, C: 0.15, H: 294, a: 1 },
  },
}

/** Chroma of a neutral surface at lightness L: a whisper of the hue under a fixed ceiling. */
function surfaceChroma(
  preset: AccentPreset,
  scheme: Scheme
): (L: number, scale?: number) => number {
  if (preset.neutral) return () => 0
  return (L, scale = 1) =>
    scheme === 'dark'
      ? Math.min(0.018 * L * scale, 0.005, maxChroma(L, preset.h) * 0.8)
      : Math.min(0.095 * Math.max(0, 1 - L) * scale, 0.006, maxChroma(L, preset.h) * 0.8)
}

// The canvas is also the status bar and the opaque backing of the mobile sheet.
function windowColors(preset: AccentPreset, scheme: Scheme, lightStyle: LightStyle) {
  const H = preset.h
  const L = CANVAS[scheme]
  const law = surfaceChroma(preset, scheme)
  if (scheme === 'dark') {
    const canvas = { L, C: law(L), H, a: 1 }
    return { canvas, gain: 1, materialChroma: law, law }
  }

  // Warm tints read as coloured sooner than cool ones. Scale the canvas and glass
  // chroma together in 'clear' mode, keeping full tint in 'classic'.
  const warm = 80
  const warmth = Math.cos(((H - warm) * Math.PI) / 180)
  const strength = lightStyle === 'classic' ? 1 : 0.4 + 0.6 * ((1 - warmth) / 2) ** 2
  const gain = preset.neutral ? 0 : strength
  // Scale the base swatch at the same precision as its CSS token.
  const materialChroma = (level: number) => Number(law(level).toFixed(4)) * gain
  const canvas = { L, C: materialChroma(L), H, a: 1 }
  return { canvas, gain, materialChroma, law }
}

export function derivePalette(
  preset: AccentPreset,
  scheme: Scheme,
  lightStyle: LightStyle = 'clear'
): PaletteTokens {
  const H = preset.h
  const dark = scheme === 'dark'
  const k = preset.neutral ? 0 : 1
  const { canvas, gain, materialChroma, law } = windowColors(preset, scheme, lightStyle)
  const m = (L: number, a = 1, scale = 1): Lch => ({ L, C: law(L, scale), H, a })
  const ink = (L: number, cScale = 1): Lch => ({ L, C: k * 0.0045 * cScale, H, a: 1 })
  const accC = (L: number) =>
    k * Math.min(preset.c ?? Infinity, ACCENT_CHROMA_CAP[scheme], ACCENT_SHARE * maxChroma(L, H))
  const acc = (L: number): Lch => ({ L, C: accC(L), H, a: 1 })

  // light: step down until the white glyph clears 4.8:1
  let accL = preset.neutral ? (dark ? 0.93 : 0.22) : (preset.l ?? ACCENT_L[scheme])
  const onLightY = luminance(ON.light, 0, 0)
  const onDarkY = luminance(ON.dark, 0, 0)
  if (!dark && k && preset.l == null) {
    while (contrast(luminance(accL, accC(accL), H), onLightY) < 4.8) accL -= 0.005
  }
  const accent = acc(accL)
  const hoverL = dark ? Math.min(0.96, accL + 0.04) : accL < 0.35 ? accL + 0.06 : accL - 0.045
  const accentY = luminance(accent.L, accent.C, accent.H)
  const onAccent =
    contrast(accentY, onLightY) >= contrast(accentY, onDarkY) ? ink(ON.light, 0) : ink(ON.dark, 0.5)

  const kind = preset.neutral ? 'neutral' : preset.l != null ? 'pale' : 'hue'
  const accentFill = (a: number): Lch =>
    preset.neutral && !dark ? { L: 0.32, C: 0, H, a } : { ...accent, a }
  const accentFill1 = accentFill(ACCENT_FILL[scheme][kind][0])
  const accentFill2 = accentFill(ACCENT_FILL[scheme][kind][1])

  // Light: canvas 0.948 under a uniform pane of 0.99 at 72%, preserving crisp canvas-to-card
  // separation across the whole window. Dark: canvas 0.158 under a pane of 0.215 at 72%; each
  // dark tier (pane, card, raised) stays 0.04 lighter than the one below it even after
  // compositing, since dark has no outlines and separates by lightness alone.
  const s = dark
    ? {
        pane: { L: 0.215, C: k ? Math.min(0.004, maxChroma(0.215, H) * 0.8) : 0, H, a: 0.72 },
        tray: m(0.172, 0.72, 0.9),
        traySolid: m(0.181, 1, 0.9),
        surface: m(0.246, 1, 0.9),
        surfaceSubtle: m(0.222, 1, 0.9),
        // a recessed well for code and terminal output inside a reply or tool card: darker
        // than its container, yet never darker than the chat pane floor
        surfaceCode: { L: 0, C: 0, H: 0, a: 0.18 },
        inspectorSheet: m(0.258, 0.84, 0.9),
        raised: m(0.294, 0.94, 0.9),
        raisedSolid: m(0.294, 1, 0.9),
        field: m(0.3, 0.5),
        fill1: m(0.92, 0.06, 0.35),
        fill2: m(0.85, 0.09, 0.35),
        line: m(0.95, 0.08, 0.3),
        lineStrong: m(0.95, 0.15, 0.3),
        edge: m(0.95, 0.06, 0.3),
        ink: ink(0.938, 0.4),
        inkSoft: ink(0.845, 0.7),
        ink2: ink(0.78, 0.95),
        ink3: ink(0.7, 0.95),
        bubbleAssistant: m(0.92, 0.042, 0.35),
      }
    : {
        pane: { L: 0.99, C: Math.min(0.002 * gain, maxChroma(0.99, H) * 0.8), H, a: 0.72 },
        tray: m(0.946, 0.62, 0.9),
        traySolid: m(0.958, 1, 0.85),
        surface: { L: 1, C: 0, H, a: 1 },
        surfaceSubtle: m(0.98, 1, 0.7),
        surfaceCode: m(0.32, 0.045, 0.45),
        inspectorSheet: { L: 1, C: 0, H, a: 0.78 },
        raised: { L: 0.996, C: 0, H, a: 0.94 },
        raisedSolid: { L: 1, C: 0, H, a: 1 },
        field: { L: 1, C: 0, H, a: 0.56 },
        fill1: m(0.32, 0.048, 0.45),
        fill2: m(0.45, 0.1, 0.45),
        line: m(0.24, 0.07, 0.4),
        lineStrong: m(0.24, 0.145, 0.4),
        edge: m(0.24, 0.055, 0.4),
        ink: ink(0.265, 0.7),
        inkSoft: ink(0.395, 0.95),
        ink2: ink(0.45, 1),
        ink3: ink(0.53, 0.95),
        bubbleAssistant: m(0.32, 0.052, 0.45),
      }

  const canvasRgb = toRgb(canvas)
  const paneRgb = over(s.pane, canvasRgb)
  const paneLch = rgbToOklch(paneRgb)
  // the pane with nothing to show through: its composited centre
  const paneSolid: Lch = preset.neutral
    ? { L: paneLch.L, C: 0, H: 0, a: 1 }
    : { L: paneLch.L, C: Math.min(paneLch.C, materialChroma(paneLch.L)), H, a: 1 }
  const cardRgb = toRgb(s.surface)
  const raisedRgb = toRgb(s.raisedSolid)

  // Increase the share of paler accents so the tint grows with the square root
  // of accent chroma, preserving the hue and target lightness.
  const bubble = USER_BUBBLE[scheme]
  const share =
    !dark && accent.C > 0 ? bubble.k * Math.sqrt(ACCENT_CHROMA_CAP.light / accent.C) : bubble.k
  const bubbleTarget = tintFromAccent(toRgb(accent), share, bubble.L)
  const bubbleLayer = rgbToOklch(layer(bubbleTarget, paneRgb, TINT_ALPHA))
  const bubbleUser: Lch = preset.neutral
    ? { L: bubbleLayer.L, C: 0, H: 0, a: TINT_ALPHA }
    : { ...bubbleLayer, a: TINT_ALPHA }

  // The accent ink clears 4.65:1 on every surface it is read on: the plain base (dark: the
  // raised popover), the accent tint over it, over the pane and over the card, a selected row,
  // and the bare pane.
  const inkBacks = [
    dark ? raisedRgb : canvasRgb,
    over(accentFill1, dark ? raisedRgb : canvasRgb),
    over(accentFill1, paneRgb),
    over(accentFill1, cardRgb),
    over(s.fill2, dark ? paneRgb : canvasRgb),
    paneRgb,
  ].map(rgbLuminance)
  const fit = (target: number, backs: number[]) => {
    let l = accL
    while (
      backs.some((y) => contrast(luminance(l, accC(l), H), y) < target) &&
      l > 0.14 &&
      l < 0.96
    ) {
      l += dark ? 0.005 : -0.005
    }
    return acc(l)
  }
  const accentInk = fit(4.65, inkBacks)
  const mark = fit(3.15, inkBacks.slice(0, 1))

  const sh = (a: number) => (dark ? `oklch(0 0 0 / ${a})` : `oklch(0.200 0.0000 0 / ${a})`)
  // White on the rim's lit start (135°): the material's --spec-start and a lit edge's --rim-light.
  const rimLit = dark ? 0.14 : 0.86
  const shBubble = (a: number) => (dark ? `oklch(0 0 0 / ${a})` : `oklch(0.300 0.0000 0 / ${a})`)

  // A hueless selector track sunk into the composer (light L=0.943, dark L=0.173 at 82%).
  // Its glass thumb takes the composer's own raised surface at 45% opacity (72% on hover),
  // letting the darker groove show through so it reads as frosted glass flush with the composer.
  const track = rgbCss(toRgb({ L: dark ? 0.173 : 0.943, C: 0, H: 0, a: 1 }), 0.82)
  const thumb = rgbCss(raisedRgb, 0.45)
  const thumbHover = rgbCss(raisedRgb, 0.72)

  // Floating glass islands over the pane (chat header modules, map pill):
  // raised surface at translucent alpha so blurred message blobs read clearly through the glass.
  const island = rgbCss(raisedRgb, dark ? 0.48 : 0.42)
  const islandHover = rgbCss(over(s.fill1, raisedRgb), dark ? 0.66 : 0.62)
  const islandActiveRgb = over(accentFill1, raisedRgb)
  const islandActive = rgbCss(islandActiveRgb, dark ? 0.66 : 0.62)
  const islandActiveSolid = rgbCss(islandActiveRgb)
  // Tinted semantic notice capsules carry their own 10–15% status soft fill on top, so their
  // neutral glass base stays lighter (~22% light / ~20% dark of the pane centre, ~30–32% total
  // alpha once composited) instead of stacking on 42–48% --island and turning milky.
  const noticeGlass = rgbCss(paneRgb, dark ? 0.2 : 0.22)
  // Floating popovers and sheets over live content (menus, mobile bottom tab bar, session panel,
  // save bar): distinct from the non-blurred 94% composer so blurred warmth reads through while
  // multi-line caption ink stays ≥ 5:1.
  const popoverGlass = rgbCss(raisedRgb, dark ? 0.8 : 0.74)

  // the danger paint is hue-independent (it lives in CSS); only its legacy triplet is emitted here
  const danger: Lch = dark ? { L: 0.68, C: 0.17, H: 25, a: 1 } : { L: 0.56, C: 0.19, H: 25, a: 1 }
  const onDanger: Lch = dark ? { L: 0.2, C: 0.03, H: 25, a: 1 } : { L: 0.99, C: 0, H: 25, a: 1 }

  const pane = ok(s.pane)
  const glassFilter = dark ? 'blur(20px) saturate(1.04)' : 'blur(20px) saturate(1.08)'
  const popoverGlassFilter = dark ? 'blur(20px) saturate(1.15)' : 'blur(20px) saturate(1.25)'
  const islandGlassFilter = dark ? 'blur(10px) saturate(1.55)' : 'blur(10px) saturate(1.7)'

  return {
    '--accent-color': ok(accent),
    '--accent-hover': ok(acc(hoverL)),
    '--on-accent': ok(onAccent),
    // The knob signals state by position. Keep it white even on pale light-mode tracks.
    '--switch-thumb-on': ok(dark ? onAccent : ink(ON.light, 0)),
    '--mark': ok(mark),
    '--accent-ink': ok(accentInk),
    '--accent-fill-1': ok(accentFill1),
    '--accent-fill-2': ok(accentFill2),
    '--tint-bubble': ok(bubbleUser),
    '--canvas': ok(canvas),
    '--plate': pane,
    '--plate-solid': ok(paneSolid),
    '--surface-pane': pane,
    '--pane-glass-bg': pane,
    '--pane-glass-filter': glassFilter,
    '--glass-filter': glassFilter,
    '--popover-glass': popoverGlass,
    '--popover-glass-filter': popoverGlassFilter,
    '--island-glass-filter': islandGlassFilter,
    '--tray': ok(s.tray),
    '--surface': ok(s.surface),
    '--surface-subtle': ok(s.surfaceSubtle),
    // an open tool sits straight on its reply, so the two layers never darken twice
    '--surface-tool': 'transparent',
    '--surface-code': ok(s.surfaceCode),
    '--inspector-sheet': ok(s.inspectorSheet),
    // a selected list row: the neutral step-2 fill, not an accent tint
    '--selected-surface': 'var(--fill-2)',
    '--raised': ok(s.raised),
    '--raised-solid': ok(s.raisedSolid),
    '--field': ok(s.field),
    '--track': track,
    '--thumb': thumb,
    '--thumb-hover': thumbHover,
    '--fill-1': ok(s.fill1),
    '--fill-2': ok(s.fill2),
    '--line': ok(s.line),
    '--line-strong': ok(s.lineStrong),
    '--edge': ok(s.edge),
    '--ink': ok(s.ink),
    '--ink-soft': ok(s.inkSoft),
    '--ink-2': ok(s.ink2),
    '--ink-3': ok(s.ink3),
    // Decoration, not text: the empty screen's watermark, the one ink that carries alpha.
    '--watermark': ok({ ...s.ink, a: 0.06 }),
    '--tag-bg': ok(ink(dark ? 0.92 : 0.22, 0.5)),
    '--tag-fg': ok(m(dark ? 0.18 : 0.99, 1, 0.5)),
    // Replies are translucent, so they read the same over the pane, the canvas and every corner
    // of the light field; neither carries an outline.
    '--bubble-assistant': ok(s.bubbleAssistant),
    '--bubble-assistant-border': 'transparent',
    '--bubble-user': ok(bubbleUser),
    '--bubble-user-border': 'transparent',
    '--island': island,
    '--island-hover': islandHover,
    '--island-active': islandActive,
    '--island-active-solid': islandActiveSolid,
    '--notice-glass': noticeGlass,
    // Shadows are hueless and draw no hairline ring; a lit edge comes from the material's rim.
    '--elev-0': dark
      ? `0 1px 2px ${sh(0.22)}, 0 2px 6px -1px ${sh(0.14)}`
      : `0 1px 2px ${sh(0.07)}, 0 2px 6px -1px ${sh(0.04)}`,
    '--elev-card': dark
      ? `0 1px 3px -1px ${sh(0.18)}, 0 5px 14px -4px ${sh(0.18)}`
      : `0 1px 2px -1px ${sh(0.05)}, 0 4px 12px -4px ${sh(0.05)}`,
    '--elev-1': dark
      ? `0 2px 6px -2px ${sh(0.22)}, 0 14px 36px -10px ${sh(0.28)}, 0 24px 56px -16px ${sh(0.22)}`
      : `0 2px 5px -2px ${sh(0.055)}, 0 12px 32px -8px ${sh(0.065)}, 0 24px 56px -16px ${sh(0.045)}`,
    '--elev-2': dark
      ? `0 2px 8px -2px ${sh(0.25)}, 0 18px 44px -10px ${sh(0.36)}, 0 28px 64px -16px ${sh(0.28)}`
      : `0 2px 6px -2px ${sh(0.065)}, 0 14px 36px -8px ${sh(0.085)}, 0 28px 64px -16px ${sh(0.055)}`,
    // bubbles: halfway between the contact shadow and a raised one
    '--elev-bubble': dark
      ? `0 1px 2px ${shBubble(0.125)}, 0 4px 16px -8px ${shBubble(0.2)}`
      : `0 1px 2px ${shBubble(0.06)}, 0 4px 14px -8px ${shBubble(0.09)}`,
    // floating 32px notice capsules: pane-scale -8/-16px spreads collapse on a 32px pill
    '--elev-notice': dark
      ? `0 2px 4px ${sh(0.28)}, 0 8px 20px -4px ${sh(0.42)}`
      : `0 1px 2px ${sh(0.07)}, 0 6px 16px -4px ${sh(0.18)}`,
    // the mobile sheet resting over the list: a leftward cast
    '--elev-peek': `-12px 0 36px -12px ${sh(dark ? 0.5 : 0.1)}`,
    // A track sunk into the surface, lit from the top-left like everything else: its top-left
    // inner edge falls in shadow, its bottom-right lip catches the light, and a hairline ring
    // bevels the rim. Hueless, like the other shadows.
    '--elev-well': dark
      ? 'inset 0.5px 1px 3px oklch(0 0 0 / 0.62), inset -0.5px -0.5px 0 oklch(1 0 0 / 0.10), inset 0 0 0 0.5px var(--line-strong)'
      : 'inset 0.5px 1px 3px oklch(0 0 0 / 0.16), inset -0.5px -0.5px 0 oklch(1 0 0 / 0.88), inset 0 0 0 0.5px var(--line)',
    // what rests on a surface without lifting off it: a contact shadow, no hairline ring
    '--elev-contact': `0 1px 2px ${sh(dark ? 0.22 : 0.035)}`,
    // A translucent glass thumb seated in its groove needs slightly firmer contact grounding
    // than an opaque surface so its lower arc stays defined without lifting off the composer.
    '--elev-thumb': dark ? '0 1px 2px oklch(0 0 0 / 0.30)' : '0 1px 2px oklch(0 0 0 / 0.08)',
    // The material's 1px rim, lit at 135°: white alpha at its start, dimmer but unbroken through
    // the middle, and the light that comes back through the glass at the far corner (--rim-far).
    '--spec-start': `${rimLit}`,
    '--spec-mid': dark ? '0.05' : '0.32',
    '--rim-light': `oklch(1 0 0 / ${rimLit})`,
    '--rim-far': dark ? 'oklch(1 0 0 / 0.075)' : 'oklch(1 0 0 / 0.55)',
    // A glass thumb's 1px directional bevel, lit at the same 135° angle and strength as the
    // material's rim, fading out toward the bottom-right so it sits flush in its groove.
    // Dark fades to zero-alpha white (not black) so WebKit does not grey the mid-stop.
    '--thumb-rim': dark
      ? `linear-gradient(135deg, oklch(1 0 0 / ${rimLit}) 0%, oklch(1 0 0 / 0.045) 42%, oklch(1 0 0 / 0) 76%)`
      : `linear-gradient(135deg, oklch(1 0 0 / ${rimLit}) 0%, oklch(1 0 0 / 0.24) 36%, oklch(0 0 0 / 0.03) 70%, oklch(0 0 0 / 0.07) 100%)`,
    // Tinted notice capsules take a directional top-left specular highlight (`to bottom right`
    // places top-right and bottom-left at 50% for any pill width), fading to zero alpha before
    // 50% so the shadow side and bottom edge never get wrapped in a white outline.
    '--notice-rim': dark
      ? 'linear-gradient(to bottom right, oklch(1 0 0 / 0.24) 0%, oklch(1 0 0 / 0.08) 22%, oklch(1 0 0 / 0) 48%)'
      : 'linear-gradient(to bottom right, oklch(1 0 0 / 0.68) 0%, oklch(1 0 0 / 0.26) 22%, oklch(1 0 0 / 0) 48%)',
    // no longer drawn; kept transparent for anything that still reads them
    '--rim-in': 'oklch(0 0 0 / 0)',
    '--rim-shade': 'oklch(0 0 0 / 0)',
    '--btn-primary-bg': ok(s.ink),
    '--btn-primary-fg': dark ? ok(m(0.155, 1, 0.8)) : 'oklch(0.995 0.0000 0)',
    '--btn-primary-hover': dark ? ok(ink(0.875, 0.4)) : ok(ink(0.335, 0.7)),
    '--btn-quiet-bg': ok(s.fill1),
    '--btn-quiet-border': 'transparent',
    '--btn-quiet-hover': ok(s.fill2),
    '--btn-soft-bg': ok(s.fill1),
    '--btn-soft-hover': ok(s.fill2),
    // shadcn roles, composited to opaque HSL triplets. Fills and lines are taken over the card.
    // --muted, the ground of avatar initials and switch tracks that also sit on the composer
    // and popovers, is taken over the raised tier, the lightest surface it sits on, so it never
    // vanishes into it.
    '--background': hslTriplet(canvasRgb),
    '--foreground': hslTriplet(toRgb(s.ink)),
    '--card': hslTriplet(cardRgb),
    '--card-foreground': hslTriplet(toRgb(s.ink)),
    '--popover': hslTriplet(raisedRgb),
    '--popover-foreground': hslTriplet(toRgb(s.ink)),
    '--primary': hslTriplet(toRgb(accent)),
    '--primary-foreground': hslTriplet(toRgb(onAccent)),
    '--secondary': hslTriplet(over(s.fill2, cardRgb)),
    '--secondary-foreground': hslTriplet(toRgb(s.ink)),
    '--muted': hslTriplet(over(s.fill2, raisedRgb)),
    '--muted-foreground': hslTriplet(toRgb(s.ink2)),
    '--accent': hslTriplet(over(s.fill1, cardRgb)),
    '--accent-foreground': hslTriplet(toRgb(s.ink)),
    '--destructive': hslTriplet(toRgb(danger)),
    '--destructive-foreground': hslTriplet(toRgb(onDanger)),
    '--border': hslTriplet(over(s.line, cardRgb)),
    '--input': hslTriplet(over(s.line, cardRgb)),
    '--ring': hslTriplet(toRgb(mark)),
    ...Object.fromEntries(Object.entries(THINKING[scheme]).map(([k, v]) => [k, ok(v)])),
  }
}

const hex = (c: Rgb) =>
  '#' +
  c
    .map((x) =>
      Math.round(x * 255)
        .toString(16)
        .padStart(2, '0')
    )
    .join('')

/** Status-bar color for <meta name="theme-color">: the canvas, as hex. */
export function themeColor(
  preset: AccentPreset,
  scheme: Scheme,
  lightStyle: LightStyle = 'clear'
): string {
  return hex(toRgb(windowColors(preset, scheme, lightStyle).canvas))
}

// Pie slices for mermaid's dark theme, whose own fills are near-blacks that vanish into a dark
// bubble. Every slice has one lightness, high enough to stand off the bubble and carry the `on`
// ink as its label; each turns 150° from the last, so neighbours never share a hue.
const PIE = { L: 0.78, C: 0.09, H: 25, a: 1 }

/** Mermaid takes hex: twelve slice fills and the label ink for them. */
export function darkPie(): { slices: string[]; label: string } {
  return {
    slices: Array.from({ length: 12 }, (_, i) =>
      hex(toRgb({ ...PIE, H: (PIE.H + 150 * i) % 360 }))
    ),
    label: hex(toRgb({ L: ON.dark, C: 0, H: 0, a: 1 })),
  }
}

const block = (selector: string, tokens: PaletteTokens) =>
  `${selector} {\n${Object.entries(tokens)
    .map(([k, v]) => `  ${k}: ${v};`)
    .join('\n')}\n}\n`

// Share exports and foregrounds over dark media carry an explicit palette.
const LIGHT_SCOPE = ':root, .chat-share-theme-light'
const DARK_SCOPE = '.dark, .chat-share-theme-dark, .media-theme-dark'
const STRONG_LIGHT_SCOPE = 'html:root, html .chat-share-theme-light'
const STRONG_DARK_SCOPE = 'html.dark:root, html .chat-share-theme-dark, html .media-theme-dark'

/** Both schemes for one preset. `strong` outranks the static default stylesheet. */
export function paletteCss(
  preset: AccentPreset,
  strong = false,
  lightStyle: LightStyle = 'clear'
): string {
  return (
    block(strong ? STRONG_LIGHT_SCOPE : LIGHT_SCOPE, derivePalette(preset, 'light', lightStyle)) +
    block(strong ? STRONG_DARK_SCOPE : DARK_SCOPE, derivePalette(preset, 'dark'))
  )
}

export const presetById = (id: AccentPresetId): AccentPreset => {
  const found = ACCENT_PRESETS.find((p) => p.id === id) ?? ACCENT_PRESETS[0]
  if (!found) throw new Error('ACCENT_PRESETS must not be empty')
  return found
}

/** Content of src/assets/styles/tokens/palette-default.css (scripts/gen-palette.ts). */
export const defaultPaletteFile = () =>
  '/* Generated by scripts/gen-palette.ts from src/shared/theme/palette.ts. Do not edit. */\n' +
  paletteCss(presetById(DEFAULT_ACCENT))
