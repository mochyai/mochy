import { config } from 'md-editor-v3'

// Inert head placeholders using the exact ids md-editor-v3 6.2.1 checks in appendHandler.
// Putting them in <head> before any MdPreview mounts stops md-editor from injecting external CDN
// tags while the lazy self-hosted chunks are still loading; dispatching a synthetic `load`
// event once the chunks resolve wakes any already-mounted preview to re-render immediately.
const GUARD_IDS = {
  hljs: 'md-editor-hljs',
  hlCss: 'md-editor-hlCss',
  katex: 'md-editor-katex',
  katexCss: 'md-editor-katexCss',
} as const

let preloadPromise: Promise<void> | null = null

function ensureGuard(id: string): HTMLElement | null {
  if (typeof document === 'undefined' || !document.head) return null
  const existing = document.getElementById(id)
  if (existing) return existing
  const meta = document.createElement('meta')
  meta.id = id
  document.head.appendChild(meta)
  return meta
}

/**
 * Installs inert DOM placeholders so md-editor-v3 never falls back to external CDN injection
 * if an MdPreview mounts before self-hosted highlight.js and KaTeX finish loading.
 */
export function installMarkdownAssetGuards(): void {
  for (const id of Object.values(GUARD_IDS)) ensureGuard(id)
}

function notifyLoaded(id: string): void {
  if (typeof document === 'undefined') return
  document.getElementById(id)?.dispatchEvent(new Event('load'))
}

/**
 * Lazily loads self-hosted highlight.js (common languages) and KaTeX chunks plus their
 * stylesheets, registers them with md-editor-v3, and wakes any mounted previews.
 */
export function preloadMarkdownAssets(): Promise<void> {
  installMarkdownAssetGuards()
  if (preloadPromise) return preloadPromise

  const highlight = Promise.all([
    import('highlight.js/lib/common'),
    import('highlight.js/styles/github-dark.min.css'),
  ]).then(([mod]) => {
    const instance = mod.default ?? mod
    ;(window as unknown as { hljs?: unknown }).hljs = instance
    config({ editorExtensions: { highlight: { instance } } })
    notifyLoaded(GUARD_IDS.hljs)
  })

  const katex = Promise.all([import('katex'), import('katex/dist/katex.min.css')]).then(([mod]) => {
    const instance = mod.default ?? mod
    ;(window as unknown as { katex?: unknown }).katex = instance
    config({ editorExtensions: { katex: { instance } } })
    notifyLoaded(GUARD_IDS.katex)
  })

  preloadPromise = Promise.all([highlight, katex])
    .then(() => undefined)
    .catch((err) => {
      preloadPromise = null
      throw err
    })

  return preloadPromise
}
