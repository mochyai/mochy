// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  ACCENT_PRESETS,
  contrast,
  DEFAULT_ACCENT,
  darkPie,
  defaultPaletteFile,
  derivePalette,
  isAccentPresetId,
  oklchLuminance,
  paletteCss,
  presetById,
  themeColor,
  TINT_ALPHA,
  USER_BUBBLE,
  type AccentPreset,
  type AccentPresetId,
  type Scheme,
  type LightStyle,
} from './palette'

const SCHEMES: Scheme[] = ['light', 'dark']
const TRIPLET = /^\d{1,3}(\.\d)? \d{1,3}(\.\d)?% \d{1,3}(\.\d)?%$/
const LEGACY_ROLES = [
  '--background',
  '--foreground',
  '--card',
  '--card-foreground',
  '--popover',
  '--popover-foreground',
  '--primary',
  '--primary-foreground',
  '--secondary',
  '--secondary-foreground',
  '--muted',
  '--muted-foreground',
  '--accent',
  '--accent-foreground',
  '--destructive',
  '--destructive-foreground',
  '--border',
  '--input',
  '--ring',
]

// Independent of the engine: the legacy triplet as consumed by hsl(var(--x)).
type Rgb = [number, number, number]
function tripletRgb(triplet: string): Rgb {
  const [h, s, l] = triplet.split(' ').map((v) => parseFloat(v)) as [number, number, number]
  const sat = s / 100
  const light = l / 100
  const k = (n: number) => (n + h / 30) % 12
  const a = sat * Math.min(light, 1 - light)
  const channel = (n: number) => light - a * Math.max(-1, Math.min(k(n) - 3, 9 - k(n), 1))
  return [channel(0), channel(8), channel(4)]
}
function luminance(rgb: Rgb): number {
  const lin = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
  const [r, g, b] = rgb.map(lin) as Rgb
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const tripletLuminance = (triplet: string) => luminance(tripletRgb(triplet))
// an `rgb(r% g% b% / a)` token laid over an opaque backdrop, as CSS composites it
function over(token: string, back: Rgb): Rgb {
  const [r = 0, g = 0, b = 0, a = 1] = token.match(/[\d.]+/g)?.map(Number) ?? []
  const mix = (c: number, x: number) => (c / 100) * a + x * (1 - a)
  return [mix(r, back[0]), mix(g, back[1]), mix(b, back[2])]
}
const ratio = (a: string, b: string) => {
  const [x, y] = [tripletLuminance(a), tripletLuminance(b)]
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}
// An oklch() token as linear sRGB, unclamped: a channel below 0 or above 1 is out of gamut.
function linearRgb(token: string): Rgb {
  const [L = 0, C = 0, H = 0] = token.match(/[\d.]+/g)?.map(Number) ?? []
  const A = C * Math.cos((H * Math.PI) / 180)
  const B = C * Math.sin((H * Math.PI) / 180)
  const l = (L + 0.3963377774 * A + 0.2158037573 * B) ** 3
  const m = (L - 0.1055613458 * A - 0.0638541728 * B) ** 3
  const s = (L - 0.0894841775 * A - 1.291485548 * B) ** 3
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ]
}
// An oklch() token as gamma sRGB (Ottosson), independent of the engine.
function oklchRgb(token: string): { rgb: Rgb; a: number } {
  const a = token.match(/[\d.]+/g)?.map(Number)[3] ?? 1
  const encode = (x: number) => {
    const c = Math.min(1, Math.max(0, x))
    return c <= 0.0031308 ? 12.92 * c : 1.055 * c ** (1 / 2.4) - 0.055
  }
  return { rgb: linearRgb(token).map(encode) as Rgb, a }
}
// any token, oklch() or rgb(), laid over an opaque backdrop
const layOver = (token: string, back: Rgb): Rgb => {
  if (token.startsWith('rgb(')) return over(token, back)
  const { rgb, a } = oklchRgb(token)
  const mix = (c: number, x: number) => c * a + x * (1 - a)
  return [mix(rgb[0], back[0]), mix(rgb[1], back[1]), mix(rgb[2], back[2])]
}
const contrastRgb = (a: Rgb, b: Rgb) => {
  const [x, y] = [luminance(a), luminance(b)]
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}
// OKLab of a gamma sRGB color: [L, a, b]
function oklab(rgb: Rgb): Rgb {
  const lin = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
  const [r, g, b] = rgb.map(lin) as Rgb
  const l = Math.cbrt(0.4122214708 * r + 0.5363015887 * g + 0.0514459929 * b)
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ]
}
const lightness = (rgb: Rgb) => oklab(rgb)[0]
function hslHue([r, g, b]: Rgb): number {
  const max = Math.max(r, g, b)
  const d = max - Math.min(r, g, b)
  if (d < 1e-6) return 0
  const h = max === r ? ((g - b) / d) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4
  return (h * 60 + 360) % 360
}
const hex = (rgb: Rgb) =>
  '#' +
  rgb
    .map((x) =>
      Math.round(x * 255)
        .toString(16)
        .padStart(2, '0')
    )
    .join('')

// One theme's tokens by name; a missing token fails loudly instead of reading as black.
function tokens(preset: AccentPreset, scheme: Scheme, style?: LightStyle) {
  const t = derivePalette(preset, scheme, style)
  return (key: string): string => {
    const value = t[key]
    if (value === undefined) throw new Error(`${preset.id} ${scheme} has no ${key}`)
    return value
  }
}
// The surfaces a theme paints on: the canvas, the uniform glass pane over it, the card,
// the popover and the field.
function surfaces(tk: (key: string) => string) {
  const canvas = oklchRgb(tk('--canvas')).rgb
  const pane = layOver(tk('--plate'), canvas)
  return {
    canvas,
    pane,
    card: oklchRgb(tk('--surface')).rgb,
    inspectorSheet: layOver(tk('--inspector-sheet'), pane),
    popover: oklchRgb(tk('--raised-solid')).rgb,
    field: layOver(tk('--field'), pane),
  }
}
// The status paints live in design-tokens.css, apart from the hue, so one set serves every
// preset; the dark block cascades over the light one.
const TOKENS_CSS = readFileSync(
  fileURLToPath(new URL('../../assets/styles/tokens/design-tokens.css', import.meta.url)),
  'utf8'
).replace(/\/\*[\s\S]*?\*\//g, '')
function statusTokens(scheme: Scheme): Record<string, string> {
  const declarations = (selector: string) => {
    const start = TOKENS_CSS.indexOf(`${selector} {`)
    if (start < 0) throw new Error(`design-tokens.css has no "${selector}" block`)
    const body = TOKENS_CSS.slice(start, TOKENS_CSS.indexOf('}', start))
    return Object.fromEntries(
      [...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2]])
    )
  }
  const light = declarations(':root,\n.chat-share-theme-light')
  return scheme === 'dark' ? { ...light, ...declarations('.dark,\n.chat-share-theme-dark') } : light
}

// Every token the palette emitted before the glass pane that something still reads; none may
// disappear.
const LEGACY_TOKENS = [
  '--accent-color',
  '--accent-hover',
  '--on-accent',
  '--mark',
  '--accent-ink',
  '--accent-fill-1',
  '--accent-fill-2',
  '--tint-bubble',
  '--canvas',
  '--plate',
  '--plate-solid',
  '--raised',
  '--raised-solid',
  '--field',
  '--track',
  '--thumb',
  '--thumb-hover',
  '--fill-1',
  '--fill-2',
  '--line',
  '--line-strong',
  '--edge',
  '--ink',
  '--ink-soft',
  '--ink-2',
  '--ink-3',
  '--tag-bg',
  '--tag-fg',
  '--elev-1',
  '--elev-2',
  '--elev-0',
  '--elev-bubble',
  '--elev-peek',
  '--elev-well',
  '--elev-contact',
  '--rim-light',
  '--rim-in',
  '--rim-shade',
  '--rim-far',
  ...LEGACY_ROLES,
  '--thinking',
  '--thinking-ink',
  '--thinking-ultra-from',
  '--thinking-ultra-mid',
  '--thinking-ultra-to',
  '--thinking-ultra-ink',
]

describe('palette', () => {
  it('keeps every token of the previous palette that something still reads', () => {
    const keys = Object.keys(derivePalette(presetById(DEFAULT_ACCENT), 'light'))
    expect(LEGACY_TOKENS).toHaveLength(64)
    for (const key of LEGACY_TOKENS) expect(keys, key).toContain(key)
  })

  it('derives the same token set for every preset and scheme', () => {
    const keys = Object.keys(derivePalette(presetById(DEFAULT_ACCENT), 'light')).sort()
    for (const preset of ACCENT_PRESETS) {
      for (const scheme of SCHEMES) {
        expect(Object.keys(derivePalette(preset, scheme)).sort()).toEqual(keys)
      }
    }
  })

  it('emits every shadcn role as an HSL triplet so hsl(var(--x) / a) keeps working', () => {
    for (const preset of ACCENT_PRESETS) {
      for (const scheme of SCHEMES) {
        const tokens = derivePalette(preset, scheme)
        for (const role of LEGACY_ROLES)
          expect(tokens[role], `${preset.id} ${role}`).toMatch(TRIPLET)
      }
    }
  })

  it('keeps button text readable on the accent (4.5:1) and the focus mark visible (3:1)', () => {
    for (const preset of ACCENT_PRESETS) {
      for (const scheme of SCHEMES) {
        const t = derivePalette(preset, scheme) as Record<string, string>
        const tag = `${preset.id} ${scheme}`
        expect(ratio(t['--primary']!, t['--primary-foreground']!), tag).toBeGreaterThanOrEqual(4.4)
        expect(ratio(t['--ring']!, t['--background']!), tag).toBeGreaterThanOrEqual(2.9)
        expect(ratio(t['--foreground']!, t['--card']!), tag).toBeGreaterThanOrEqual(7)
      }
    }
  })

  it('sinks the selector track as a hueless groove and seats the glass thumb between them', () => {
    for (const preset of ACCENT_PRESETS) {
      for (const scheme of SCHEMES) {
        const t = derivePalette(preset, scheme) as Record<string, string>
        const tag = `${preset.id} ${scheme}`
        const composer = oklchRgb(t['--raised-solid']!).rgb
        // the track is a pure hueless recess beneath the composer
        const [r = 0, g = 0, b = 0] = t['--track']!.match(/[\d.]+/g)?.map(Number) ?? []
        expect(r, tag).toBe(g)
        expect(g, tag).toBe(b)
        const base = over(t['--track']!.replace(/ \/ [\d.]+\)$/, ')'), composer)
        const track = over(t['--track']!, composer)
        // the frosted glass thumb lets the darker groove through, and firms up on hover
        const thumb = over(t['--thumb']!, track)
        const thumbHover = over(t['--thumb-hover']!, track)
        expect(luminance(base), tag).toBeLessThan(luminance(track))
        expect(luminance(track), tag).toBeLessThan(luminance(thumb))
        expect(luminance(thumb), tag).toBeLessThan(luminance(thumbHover))
        expect(luminance(thumbHover), tag).toBeLessThan(luminance(composer))
        expect(
          contrastRgb(oklchRgb(t['--ink-3']!).rgb, track),
          `${tag} track ink-3`
        ).toBeGreaterThanOrEqual(4.5)
        expect(
          contrastRgb(oklchRgb(t['--ink-soft']!).rgb, thumb),
          `${tag} thumb ink-soft`
        ).toBeGreaterThanOrEqual(4.5)
      }
    }
  })

  it('gives the thinking slider its own blue and violet, the same under every preset', () => {
    const keys = [
      '--thinking',
      '--thinking-ink',
      '--thinking-ultra-from',
      '--thinking-ultra-mid',
      '--thinking-ultra-to',
      '--thinking-ultra-ink',
    ]
    for (const scheme of SCHEMES) {
      const base = derivePalette(presetById(DEFAULT_ACCENT), scheme)
      for (const preset of ACCENT_PRESETS) {
        const t = derivePalette(preset, scheme)
        for (const key of keys) expect(t[key], `${preset.id} ${scheme} ${key}`).toBe(base[key])
      }
      // A sky blue, not the preset's accent; violet at the strong end.
      const hue = (token: string) => Number(token.match(/[\d.]+/g)![2])
      expect(hue(base['--thinking']!)).toBeCloseTo(261.3, 1)
      expect(hue(base['--thinking-ultra-mid']!)).toBeGreaterThan(285)
      // Its level reads on the card (4.5:1); the fill stands off the card (3:1).
      const card = tripletLuminance(base['--card']!)
      const vs = (token: string) => {
        const [x, y] = [oklchLuminance(token), card]
        return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
      }
      expect(vs(base['--thinking-ink']!), `${scheme} ink`).toBeGreaterThanOrEqual(4.5)
      expect(vs(base['--thinking-ultra-ink']!), `${scheme} ultra ink`).toBeGreaterThanOrEqual(4.5)
      expect(vs(base['--thinking']!), `${scheme} fill`).toBeGreaterThanOrEqual(3)
    }
  })

  it('keeps the text inks apart', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const t = derivePalette(preset, scheme)
        const L = (key: string) => Number(/oklch\(([\d.]+)/.exec(t[key] ?? '')?.[1])
        const tag = `${preset.id} ${scheme}`
        // One perceptual step between each pair, so the three read as three tiers.
        expect(Math.abs(L('--ink') - L('--ink-2')), `${tag} ink/ink-2`).toBeGreaterThanOrEqual(
          0.08 - 1e-9
        )
        expect(Math.abs(L('--ink-2') - L('--ink-3')), `${tag} ink-2/ink-3`).toBeGreaterThanOrEqual(
          0.08 - 1e-9
        )
        // The eased content ink sits between ink and ink-2, a visible step from each.
        expect(
          Math.abs(L('--ink') - L('--ink-soft')),
          `${tag} ink/ink-soft`
        ).toBeGreaterThanOrEqual(0.05 - 1e-9)
        expect(
          Math.abs(L('--ink-soft') - L('--ink-2')),
          `${tag} ink-soft/ink-2`
        ).toBeGreaterThanOrEqual(0.05 - 1e-9)
      }
  })

  it('keeps every ink readable (4.5:1) on every surface, the glass at both corners included', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const ink = (key: string) => oklchRgb(tk(key)).rgb
        for (const [name, back] of Object.entries(surfaces(tk))) {
          const tag = `${preset.id} ${scheme} on ${name}`
          expect(contrastRgb(ink('--ink'), back), `${tag} ink`).toBeGreaterThanOrEqual(11.4)
          expect(contrastRgb(ink('--ink-2'), back), `${tag} ink-2`).toBeGreaterThanOrEqual(6)
          expect(contrastRgb(ink('--ink-3'), back), `${tag} ink-3`).toBeGreaterThanOrEqual(4.5)
          expect(contrastRgb(ink('--accent-ink'), back), `${tag} accent`).toBeGreaterThanOrEqual(
            4.5
          )
        }
      }
  })

  it('keeps every status ink readable (4.5:1) on every surface and on its own soft fill', () => {
    // a soft fill marks a pill or a row on the glass, a card or a popover
    const softBacks = ['pane', 'card', 'popover'] as const
    const noticeBacks = ['canvas', 'pane'] as const
    for (const scheme of SCHEMES) {
      const status = statusTokens(scheme)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const backs = surfaces(tk)
        const noticeGlass = tk('--notice-glass')
        for (const name of ['ok', 'run', 'warn', 'danger']) {
          const tag = `${preset.id} ${scheme} ${name}`
          const ink = status[`--${name}-ink`] ?? ''
          const soft = status[`--${name}-soft`] ?? ''
          // a literal each, so a var() can never read as black and pass on a light surface
          expect(ink, `${tag} ink`).toMatch(/^oklch\([\d.]+ [\d.]+ [\d.]+\)$/)
          expect(soft, `${tag} soft`).toMatch(/^oklch\([\d.]+ [\d.]+ [\d.]+ \/ [\d.]+\)$/)
          const inkRgb = oklchRgb(ink).rgb
          for (const [surface, back] of Object.entries(backs))
            expect(contrastRgb(inkRgb, back), `${tag} on ${surface}`).toBeGreaterThanOrEqual(4.5)
          for (const surface of softBacks)
            expect(
              contrastRgb(inkRgb, layOver(soft, backs[surface])),
              `${tag} on its soft over ${surface}`
            ).toBeGreaterThanOrEqual(4.5)
          for (const surface of noticeBacks)
            expect(
              contrastRgb(inkRgb, layOver(soft, layOver(noticeGlass, backs[surface]))),
              `${tag} on notice glass over ${surface}`
            ).toBeGreaterThanOrEqual(4.5)
        }
      }
    }
  })

  it('gives quiet text ink-2 (5.5:1) on hovered and selected rows and inside bubbles', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const { canvas, pane } = surfaces(tk)
        const reply = layOver(tk('--bubble-assistant'), pane)
        const backs = {
          hoverOnCanvas: layOver(tk('--fill-1'), canvas),
          selectedOnCanvas: layOver(tk('--fill-2'), canvas),
          selectedOnPane: layOver(tk('--fill-2'), pane),
          reply,
          codeInReply: layOver(tk('--surface-code'), reply),
          userOnPane: layOver(tk('--bubble-user'), pane),
          userOnCanvas: layOver(tk('--bubble-user'), canvas),
        }
        const ink2 = oklchRgb(tk('--ink-2')).rgb
        for (const [name, back] of Object.entries(backs))
          expect(contrastRgb(ink2, back), `${preset.id} ${scheme} ${name}`).toBeGreaterThanOrEqual(
            5.5
          )
      }
  })

  it('draws a selected row clearly stronger than a hovered one', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        // light rows darken the surface, dark rows lighten it
        const step = scheme === 'light' ? -1 : 1
        for (const [name, back] of Object.entries(surfaces(tk)).filter(([n]) =>
          ['canvas', 'pane'].includes(n)
        )) {
          const hover = lightness(layOver(tk('--fill-1'), back))
          const selected = lightness(layOver(tk('--fill-2'), back))
          expect(
            step * (selected - hover),
            `${preset.id} ${scheme} ${name}`
          ).toBeGreaterThanOrEqual(0.015)
        }
        expect(tk('--selected-surface')).toBe('var(--fill-2)')
      }
  })

  it('tints the user bubble with the accent itself, hue kept', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const bubble = layOver(tk('--bubble-user'), surfaces(tk).pane)
        const tag = `${preset.id} ${scheme}`
        expect(tk('--tint-bubble'), tag).toBe(tk('--bubble-user'))
        if (preset.neutral) {
          expect(tk('--bubble-user'), tag).toMatch(/^oklch\([\d.]+ 0\.0000 0 /)
        } else {
          const drift = Math.abs(hslHue(bubble) - hslHue(oklchRgb(tk('--accent-color')).rgb))
          expect(Math.min(drift, 360 - drift), tag).toBeLessThanOrEqual(0.5)
        }
      }
    const onPane = (id: AccentPresetId, scheme: Scheme) => {
      const tk = tokens(presetById(id), scheme)
      return hex(layOver(tk('--bubble-user'), surfaces(tk).pane))
    }
    expect(onPane('violet', 'light')).toBe('#e7e4f9')
    expect(onPane('violet', 'dark')).toBe('#26253a')
    expect(onPane('champagne', 'light')).toBe('#f1e5d8')
    expect(onPane('champagne', 'dark')).toBe('#312519')
    expect(onPane('graphite', 'light')).toBe('#e7e7e7')
    expect(onPane('graphite', 'dark')).toBe('#282828')
  })

  it('sinks the selector track as a hueless groove lit from the top-left', () => {
    const light = derivePalette(presetById(DEFAULT_ACCENT), 'light')
    const dark = derivePalette(presetById(DEFAULT_ACCENT), 'dark')
    expect(light['--elev-well']).toBe(
      'inset 0.5px 1px 3px oklch(0 0 0 / 0.16), inset -0.5px -0.5px 0 oklch(1 0 0 / 0.88), inset 0 0 0 0.5px var(--line)'
    )
    expect(dark['--elev-well']).toBe(
      'inset 0.5px 1px 3px oklch(0 0 0 / 0.62), inset -0.5px -0.5px 0 oklch(1 0 0 / 0.10), inset 0 0 0 0.5px var(--line-strong)'
    )
    expect(light['--elev-thumb']).toBe('0 1px 2px oklch(0 0 0 / 0.08)')
    expect(dark['--elev-thumb']).toBe('0 1px 2px oklch(0 0 0 / 0.30)')
    expect(light['--thumb-rim']).toBe(
      'linear-gradient(135deg, oklch(1 0 0 / 0.86) 0%, oklch(1 0 0 / 0.24) 36%, oklch(0 0 0 / 0.03) 70%, oklch(0 0 0 / 0.07) 100%)'
    )
    expect(dark['--thumb-rim']).toBe(
      'linear-gradient(135deg, oklch(1 0 0 / 0.14) 0%, oklch(1 0 0 / 0.045) 42%, oklch(1 0 0 / 0) 76%)'
    )
  })

  it('casts every shadow without hue and without a hairline ring', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const shadows = Object.entries(derivePalette(preset, scheme)).filter(([key]) =>
          key.startsWith('--elev-')
        )
        for (const [key, shadow] of shadows) {
          const tag = `${preset.id} ${scheme} ${key}`
          // a ring is a shadow with no offset and no blur; only the sunk groove keeps one
          if (key !== '--elev-well') expect(shadow, tag).not.toMatch(/\b0 0 0 [\d.]+px/)
          for (const [, chroma] of shadow.matchAll(/oklch\([\d.]+ ([\d.]+)/g))
            expect(Number(chroma), tag).toBe(0)
        }
      }
  })

  it('lifts the glass off the canvas, and its opaque fallback matches the glass', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const { canvas, pane, card } = surfaces(tk)
        const tag = `${preset.id} ${scheme}`
        const solid = lightness(oklchRgb(tk('--plate-solid')).rgb)
        expect(Math.abs(solid - lightness(pane)), tag).toBeLessThanOrEqual(0.002)
        if (scheme === 'light') {
          expect(lightness(pane) - lightness(canvas), tag).toBeGreaterThanOrEqual(0.025)
        } else {
          // dark has no outlines: each tier stands 0.04 above the one below it
          const raised = layOver(tk('--raised'), pane)
          expect(lightness(pane) - lightness(canvas), tag).toBeGreaterThanOrEqual(0.04 - 1e-4)
          expect(lightness(card) - lightness(pane), tag).toBeGreaterThanOrEqual(0.04 - 1e-4)
          expect(lightness(raised) - lightness(card), tag).toBeGreaterThanOrEqual(0.04 - 1e-4)
        }
      }
  })

  it('caps the accent chroma so no preset is louder than another', () => {
    for (const preset of ACCENT_PRESETS) {
      const C = (scheme: Scheme) =>
        Number(/oklch\([\d.]+ ([\d.]+)/.exec(tokens(preset, scheme)('--accent-color'))?.[1])
      expect(C('light'), preset.id).toBeLessThanOrEqual(0.142)
      expect(C('dark'), preset.id).toBeLessThanOrEqual(0.1)
    }
  })

  it('keeps graphite free of any hue', () => {
    const t = derivePalette(presetById('graphite'), 'light')
    for (const key of [
      '--accent-color',
      '--canvas',
      '--inspector-sheet',
      '--fill-1',
      '--line',
      '--ink',
      '--watermark',
      '--bubble-user',
    ]) {
      expect(t[key], key).toMatch(/^oklch\([\d.]+ 0\.0000 /)
    }
  })

  it('draws the watermark as the content ink at about 6%, in both schemes', () => {
    for (const preset of ACCENT_PRESETS) {
      for (const scheme of SCHEMES) {
        const tk = tokens(preset, scheme)
        const numbers = (token: string) => token.match(/[\d.]+/g)?.map(Number) ?? []
        const [L, C, H, a] = numbers(tk('--watermark'))
        const tag = `${preset.id} ${scheme}`
        expect([L, C, H], tag).toEqual(numbers(tk('--ink')))
        expect(a, tag).toBeGreaterThanOrEqual(0.05)
        expect(a, tag).toBeLessThanOrEqual(0.07)
      }
    }
  })

  it('ships the default preset as the checked-in static stylesheet', () => {
    const file = new URL('../../assets/styles/tokens/palette-default.css', import.meta.url)
    expect(readFileSync(fileURLToPath(file), 'utf8')).toBe(defaultPaletteFile())
  })

  it('scopes runtime presets above the static default, share export and media foregrounds', () => {
    const css = paletteCss(presetById('pine'), true)
    expect(css).toContain('html:root, html .chat-share-theme-light {')
    expect(css).toContain('html.dark:root, html .chat-share-theme-dark, html .media-theme-dark {')
    expect(paletteCss(presetById('pine'))).toContain(':root, .chat-share-theme-light {')
    expect(paletteCss(presetById('pine'))).toContain(
      '.dark, .chat-share-theme-dark, .media-theme-dark {'
    )
  })

  it('lifts dark pie slices off a dark card (3:1) and keeps their labels readable (4.5:1)', () => {
    const hexRgb = (hex: string): Rgb =>
      [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255) as Rgb
    const vs = (a: Rgb, b: Rgb) => contrast(luminance(a), luminance(b))
    const { slices, label } = darkPie()
    expect(new Set(slices).size).toBe(12)
    for (const preset of ACCENT_PRESETS) {
      const card = tripletRgb(derivePalette(preset, 'dark')['--card']!)
      for (const color of slices) {
        // mermaid lays each slice at 0.7 opacity
        const slice = hexRgb(color).map((c, i) => 0.7 * c + 0.3 * card[i]!) as Rgb
        expect(vs(slice, card), `${preset.id} ${color}`).toBeGreaterThanOrEqual(3)
        expect(vs(slice, hexRgb(label)), `${preset.id} ${color}`).toBeGreaterThanOrEqual(4.5)
      }
    }
  })

  it('keeps every light syntax colour at 4.5:1 on the darkest light code well and its diff bands', () => {
    const css = readFileSync(
      fileURLToPath(new URL('../../assets/styles/tokens/design-tokens.css', import.meta.url)),
      'utf8'
    )
    const token = (name: string) =>
      oklchLuminance(new RegExp(`${name}: (oklch\\([\\d. ]+\\));`).exec(css)?.[1] ?? '')
    const inks = [...css.matchAll(/(--code-[a-z]+): oklch\(/g)].map((m) => m[1]!)
    expect(inks.length).toBeGreaterThanOrEqual(8)
    // The darkest light well measured: fill-1 over a reply bubble in WebKit, greyed by the
    // window light behind the pane.
    const well = luminance([0xd2 / 255, 0xd2 / 255, 0xd9 / 255])
    for (const ink of inks) expect(contrast(token(ink), well), ink).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token('--code-tag'), token('--code-addition-bg'))).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token('--code-keyword'), token('--code-deletion-bg'))).toBeGreaterThanOrEqual(
      4.5
    )
  })

  it('gives a hex status-bar color per scheme', () => {
    for (const preset of ACCENT_PRESETS) {
      expect(themeColor(preset, 'light')).toMatch(/^#[0-9a-f]{6}$/)
      expect(themeColor(preset, 'light')).toBe(hex(surfaces(tokens(preset, 'light')).canvas))
      expect(themeColor(preset, 'dark')).toMatch(/^#[0-9a-f]{6}$/)
    }
    expect(themeColor(presetById('violet'), 'light')).toBe('#ededf1')
    expect(themeColor(presetById('violet'), 'dark')).toBe('#0d0d0e')
  })

  it('validates stored preset ids and falls back to the default', () => {
    expect(isAccentPresetId('champagne')).toBe(true)
    expect(isAccentPresetId('neon')).toBe(false)
    expect(isAccentPresetId('')).toBe(false)
    expect(presetById('neon' as never).id).toBe(DEFAULT_ACCENT)
  })
})

describe('palette on the lit glass', () => {
  // OKLCH chroma of a gamma sRGB color
  const chroma = (rgb: Rgb) => Math.hypot(oklab(rgb)[1], oklab(rgb)[2])

  it('keeps the user bubble inside the sRGB gamut', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const bubble = tokens(preset, scheme)('--bubble-user')
        const tag = `${preset.id} ${scheme} ${bubble}`
        for (const channel of linearRgb(bubble)) {
          expect(channel, tag).toBeGreaterThanOrEqual(-1e-3)
          expect(channel, tag).toBeLessThanOrEqual(1 + 1e-3)
        }
      }
  })

  it('solves the user bubble as k·A + b at its lightness and lays it at TINT_ALPHA, neither step clipped', () => {
    const clamp01 = (x: number) => Math.min(1, Math.max(0, x))
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const { k: base, L } = USER_BUBBLE[scheme]
        const accent = oklchRgb(tk('--accent-color')).rgb
        const k =
          scheme === 'light' && !preset.neutral ? base * Math.sqrt(0.142 / chroma(accent)) : base
        const { pane } = surfaces(tk)
        // b by bisection on the clamped tint, so a target that only reaches L by clipping is caught below
        let lo = -1
        let hi = 1
        for (let i = 0; i < 40; i++) {
          const mid = (lo + hi) / 2
          if (lightness(accent.map((v) => clamp01(k * v + mid)) as Rgb) < L) lo = mid
          else hi = mid
        }
        const b = (lo + hi) / 2
        const target = accent.map((v) => k * v + b) as Rgb
        const layer = pane.map((p, i) => p + ((target[i] as number) - p) / TINT_ALPHA) as Rgb
        const tag = `${preset.id} ${scheme}`
        for (const [step, rgb] of [
          ['target', target],
          ['layer', layer],
        ] as const)
          for (const channel of rgb) {
            expect(channel, `${tag} ${step}`).toBeGreaterThanOrEqual(-1e-5)
            expect(channel, `${tag} ${step}`).toBeLessThanOrEqual(1 + 1e-5)
          }
        const bubble = tk('--bubble-user')
        expect(oklchRgb(bubble).a, tag).toBe(TINT_ALPHA)
        expect(Math.abs(lightness(layOver(bubble, pane)) - L), tag).toBeLessThanOrEqual(0.002)
        // laid over the pane, the shipped bubble is T itself, channel by channel (print rounding)
        layOver(bubble, pane).forEach((channel, i) =>
          expect(
            Math.abs(channel - (target[i] as number)),
            `${tag} channel ${i}`
          ).toBeLessThanOrEqual(1e-3)
        )
      }
  })

  it('keeps light user bubbles close in chroma while preserving the paler accents', () => {
    for (const preset of ACCENT_PRESETS) {
      if (preset.neutral) continue
      const tk = tokens(preset, 'light')
      const c = chroma(layOver(tk('--bubble-user'), surfaces(tk).pane))
      expect(c, preset.id).toBeGreaterThan(0.021)
      expect(c, preset.id).toBeLessThan(0.029)
    }
    const gold = tokens(presetById('champagne'), 'light')
    expect(chroma(layOver(gold('--bubble-user'), surfaces(gold).pane))).toBeCloseTo(0.0212, 4)
  })

  it('scales tinted canvas and glass chroma in clear mode without spotlight tokens', () => {
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const derived = derivePalette(preset, scheme)
        expect(derived['--light-key']).toBeUndefined()
        expect(derived['--light-ambient']).toBeUndefined()
        expect(derived['--light-shade']).toBeUndefined()
      }
    for (const preset of ACCENT_PRESETS) {
      if (preset.neutral) continue
      const tk = tokens(preset, 'light')
      const cool = (1 + Math.cos(((preset.h - 260) * Math.PI) / 180)) / 2
      const gain = 0.4 + 0.6 * cool ** 2
      expect(tk('--plate')).toBe(`oklch(0.990 ${(0.002 * gain).toFixed(4)} ${preset.h} / 0.72)`)
      expect(tk('--canvas')).toBe(`oklch(0.948 ${(0.0049 * gain).toFixed(4)} ${preset.h})`)
    }
  })

  it('keeps full tint in classic with the same switch and composited bubble targets', () => {
    const gold = tokens(presetById('champagne'), 'light', 'classic')
    expect(gold('--canvas')).toBe('oklch(0.948 0.0049 66)')
    expect(gold('--plate')).toBe('oklch(0.990 0.0020 66 / 0.72)')
    for (const preset of ACCENT_PRESETS) {
      const clear = tokens(preset, 'light')
      const classic = tokens(preset, 'light', 'classic')
      for (const key of ['--accent-color', '--switch-thumb-on'])
        expect(classic(key), preset.id).toBe(clear(key))
      const target = layOver(clear('--bubble-user'), surfaces(clear).pane)
      layOver(classic('--bubble-user'), surfaces(classic).pane).forEach((channel, i) =>
        expect(channel, preset.id).toBeCloseTo(target[i] as number, 3)
      )
      expect(derivePalette(preset, 'dark', 'classic')).toEqual(derivePalette(preset, 'dark'))
    }
  })

  it('lifts the dark user bubble off the glass and canvas, and sinks the light one', () => {
    // how far the bubble stands from what it sits on: light bubbles darken it, dark ones lighten it
    const backs = ['pane', 'canvas'] as const
    const margin: Record<Scheme, Record<(typeof backs)[number], number>> = {
      light: { pane: 0.04, canvas: 0.035 },
      dark: { pane: 0.06, canvas: 0.06 },
    }
    for (const scheme of SCHEMES)
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const surface = surfaces(tk)
        const step = scheme === 'light' ? -1 : 1
        for (const name of backs) {
          const back = surface[name]
          const bubble = layOver(tk('--bubble-user'), back)
          expect(
            step * (lightness(bubble) - lightness(back)),
            `${preset.id} ${scheme} on ${name}`
          ).toBeGreaterThan(margin[scheme][name])
        }
      }
  })

  it('keeps checked knobs white in light mode without changing the ink on pale tracks', () => {
    for (const preset of ACCENT_PRESETS) {
      const light = tokens(preset, 'light')
      const dark = tokens(preset, 'dark')
      expect(hex(oklchRgb(light('--switch-thumb-on')).rgb), preset.id).toBe('#fdfdfd')
      expect(dark('--switch-thumb-on'), preset.id).toBe(dark('--on-accent'))
    }
    const gold = tokens(presetById('champagne'), 'light')
    expect(
      contrastRgb(oklchRgb(gold('--on-accent')).rgb, oklchRgb(gold('--accent-color')).rgb)
    ).toBeGreaterThanOrEqual(4.5)
  })

  it('draws the switch off knob clearly brighter than its fill-2 track on the glass, 9:1 in dark', () => {
    for (const scheme of SCHEMES) {
      const knobToken = statusTokens(scheme)['--switch-thumb-off'] ?? ''
      // a literal, so a var() can never read as a bright knob and pass
      expect(knobToken, `${scheme} knob`).toMatch(/^oklch\([\d.]+ [\d.]+ [\d.]+\)$/)
      const knob = oklchRgb(knobToken).rgb
      for (const preset of ACCENT_PRESETS) {
        const tk = tokens(preset, scheme)
        const track = layOver(tk('--fill-2'), surfaces(tk).pane)
        const tag = `${preset.id} ${scheme}`
        expect(lightness(knob) - lightness(track), tag).toBeGreaterThan(0.05)
        if (scheme === 'dark') expect(contrastRgb(knob, track), tag).toBeGreaterThanOrEqual(9)
      }
    }
  })
})
