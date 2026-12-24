import createDOMPurify, { type Config } from 'dompurify'
import JSON5 from 'json5'
import type { Mermaid } from 'mermaid'
import {
  formatAttachmentUri,
  mayHoldAttachmentUri,
  parseAttachmentUri,
} from '@/shared/uri/resourceUri'

/**
 * md-editor renders model and user Markdown with raw HTML enabled and an identity
 * `sanitize`, so `<img onerror>` would run in the app origin. Every MdPreview passes
 * its output through here. A private instance keeps these hooks off the shared
 * DOMPurify default that mermaid uses.
 */
const purify = createDOMPurify(window)

// md-editor's own code-tab label handler; anything else in an inline handler is dropped.
const CODE_TAB_ONCLICK =
  /^this\.getRootNode\(\)\.querySelectorAll\('\.md-editor-codetab-[\w-]+'\)\.forEach\(e => e\.click\(\)\)$/

export interface SanitizeOptions {
  /**
   * The address an image's attachment:/ reference shows from, by its canonical form;
   * undefined while unknown, and the image keeps no source.
   */
  resolveAttachmentSrc?: (canonicalRef: string) => string | { objectUrl: string } | undefined
}

// What a resolved attachment may show from: a link, the server's blob path, or inline bytes.
const ATTACHMENT_SRC = /^(?:https?:\/\/|\/api\/blob\/|data:image\/)/i
// The resolver of the sanitize call in progress (sanitizing is synchronous).
let resolveAttachmentSrc: SanitizeOptions['resolveAttachmentSrc']

purify.addHook('uponSanitizeAttribute', (node, data) => {
  if (data.attrName === 'onclick' && node.nodeName === 'LABEL')
    data.forceKeepAttr = CODE_TAB_ONCLICK.test(data.attrValue)
  // An attachment:/ image takes the address it resolves to before DOMPurify judges the
  // source; an unresolved one is left to DOMPurify, which drops the unknown scheme.
  if (data.attrName !== 'src' || node.nodeName !== 'IMG' || !resolveAttachmentSrc) return
  const ref = parseAttachmentUri(data.attrValue)
  if (!ref) return
  const canonical = formatAttachmentUri(ref)
  const src = resolveAttachmentSrc(canonical)
  if (!src) return
  if (typeof src === 'string') {
    if (!ATTACHMENT_SRC.test(src)) return
    data.attrValue = src
  } else {
    // Only the resolver can supply a local object URL it created. Never admit
    // blob: from Markdown or the server's link fields into the general allowlist.
    if (!src.objectUrl.startsWith('blob:')) return
    node.setAttribute('src', src.objectUrl)
    data.forceKeepAttr = true
  }
  node.setAttribute('data-attachment-ref', canonical)
})

const CONFIG: Config & { RETURN_DOM: true } = {
  // A <form> could post anywhere. A <style> passes here and is cut down by keepDiagramRules.
  FORBID_TAGS: ['form'],
  // Mermaid draws HTML labels inside <foreignObject>; the HTML in it is sanitized like any other.
  ADD_TAGS: ['foreignobject'],
  HTML_INTEGRATION_POINTS: { 'annotation-xml': true, foreignobject: true },
  RETURN_DOM: true,
}

const SVG = 'http://www.w3.org/2000/svg'
// md-editor renders each diagram under a fresh random id: Date.now and Math.random in base 36.
// No element of the app has an id of this shape, so a rule under it reaches the diagram only.
const DIAGRAM_ID = /^[0-9a-z]{12,}$/

/**
 * A <style> anywhere would restyle the whole app. Mermaid writes each diagram's stylesheet into
 * the diagram's <svg>, every rule under that svg's id, and every diagram reaches the page through
 * here: when drawn (sanitizingMermaid) and when md-editor pastes it back from its cache. So a
 * <style> survives only as the child of such an svg, keeping the rules that start at the svg and
 * go down from it: a sibling step (~, +), a selector that starts anywhere else and any at-rule
 * (@import, @font-face, @keyframes) are dropped.
 */
function keepDiagramRules(style: Element) {
  const svg = style.parentElement
  const id = svg?.namespaceURI === SVG && svg.localName === 'svg' ? svg.id : ''
  if (!DIAGRAM_ID.test(id)) {
    style.remove()
    return
  }
  // Splitting at every comma, even one inside :is(), only ever drops more.
  const inside = new RegExp(`^#${id}(?:$|\\s+(?=[^\\s~+]))`)
  const sheet = new CSSStyleSheet()
  sheet.replaceSync(style.textContent ?? '')
  style.textContent = [...sheet.cssRules]
    .filter(
      (rule) =>
        rule instanceof CSSStyleRule &&
        !rule.cssRules?.length &&
        rule.selectorText.split(',').every((selector) => inside.test(selector.trim()))
    )
    .map((rule) => rule.cssText)
    .join('\n')
}

/**
 * md-editor evaluates an ```echarts fence with `new Function('return ' + text)`.
 * Hand it plain JSON instead, so a chart option can describe data but never run code;
 * a fence that is not a JSON5 object stays as text.
 */
function neutralizeCharts(root: HTMLElement) {
  for (const chart of root.querySelectorAll<HTMLElement>('div.md-editor-echarts')) {
    // Still streaming: md-editor skips it until the fence closes and renders again.
    if (chart.dataset.closed === 'false') continue
    try {
      const option: unknown = JSON5.parse(chart.textContent ?? '')
      if (!option || typeof option !== 'object') throw new TypeError('not an option object')
      chart.textContent = JSON.stringify(option)
    } catch {
      chart.setAttribute('data-processed', '')
    }
  }
}

/** Sanitized body for callers that edit the DOM before serializing it once. */
export function sanitizeMarkdownDom(html: string | Node, options?: SanitizeOptions): HTMLElement {
  resolveAttachmentSrc = options?.resolveAttachmentSrc
  let body: HTMLElement
  try {
    // RETURN_DOM hands back the parsed document's body.
    body = purify.sanitize(html, CONFIG) as HTMLElement
  } finally {
    resolveAttachmentSrc = undefined
  }
  for (const style of body.querySelectorAll('style')) keepDiagramRules(style)
  neutralizeCharts(body)
  return body
}

export function sanitizeMarkdownHtml(html: string, options?: SanitizeOptions): string {
  return sanitizeMarkdownDom(html, options).innerHTML
}

/**
 * The mermaid instance for md-editor, drawing diagrams already sanitized. md-editor puts a newly
 * drawn diagram straight into the page (its per-preview `sanitizeMermaid` passes it through
 * unchanged by default), global at-rules from the diagram's own `themeCSS` included, and only
 * later renders paste it back through `sanitize`. Every preview in the app booted from main.ts
 * draws with this one instance, so the first render already shows what every later one does.
 * The experience replay frame does not boot from main.ts and has no instance of ours.
 */
export function sanitizingMermaid<M extends Pick<Mermaid, 'render'>>(mermaid: M): M {
  return {
    ...mermaid,
    async render(...args: Parameters<Mermaid['render']>) {
      const drawn = await mermaid.render(...args)
      return { ...drawn, svg: sanitizeMarkdownHtml(drawn.svg) }
    },
  }
}

/** One sanitized top-level block: its HTML and the text the caller reads from it. */
export interface SanitizedBlock {
  html: string
  text: string
}

/**
 * Sanitizer for one document that is re-rendered as it grows. DOMPurify judges a node
 * by itself and its ancestors, and every top-level block's ancestor is the body, so
 * blocks can be sanitized one by one: a block unchanged since the previous render
 * reuses its sanitized HTML and `textOf` result, and a streaming chunk only pays for
 * the blocks it touched.
 */
export function createStreamingSanitizer(
  textOf: (block: Node) => string,
  options?: SanitizeOptions
) {
  let cache = new Map<string, SanitizedBlock>()
  return (html: string): SanitizedBlock[] => {
    // Parsing into an inert document runs nothing; only the sanitized copy is kept.
    const blocks = new DOMParser().parseFromString(html, 'text/html').body.childNodes
    const next = new Map<string, SanitizedBlock>()
    const result: SanitizedBlock[] = []
    for (const block of blocks) {
      const key =
        block instanceof Element ? block.outerHTML : `${block.nodeType}:${block.textContent}`
      // A block naming an attachment shows what it resolves to now, which may have changed.
      const reusable = !options?.resolveAttachmentSrc || !mayHoldAttachmentUri(key)
      let clean = next.get(key) ?? (reusable ? cache.get(key) : undefined)
      if (!clean) {
        const body = sanitizeMarkdownDom(block, options)
        // Frozen: the entry is shared by every later render that reuses the block.
        clean = Object.freeze({ html: body.innerHTML, text: textOf(body) })
      }
      next.set(key, clean)
      result.push(clean)
    }
    cache = next
    return result
  }
}
