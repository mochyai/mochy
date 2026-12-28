import createDOMPurify, { type Config } from 'dompurify'
import JSON5 from 'json5'
import type { Mermaid } from 'mermaid'
import {
  classifyDeliverableIcon,
  deliverableIconSvg,
  type DeliverableIconKind,
} from '@/shared/icons/markdownIcons'
import { mayHoldDeliverableUri, parseDeliverableUri } from '@/shared/uri/deliverableUri'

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
   * The address an image's attachment:/ or space:/ reference shows from, by its canonical form;
   * undefined while unknown, and the image keeps no source.
   */
  resolveAttachmentSrc?: (canonicalRef: string) => string | { objectUrl: string } | undefined
  /**
   * When true, inline `<a href="space:/...">` and `<a href="attachment:/...">` links are
   * preserved as safe clickable deliverable buttons (`data-deliverable-ref`).
   */
  allowDeliverableLinks?: boolean
  /**
   * Optional resolver supplying the file-type icon kind, disambiguating native `title`,
   * and unavailable state for an inline deliverable link (`space:/`, `attachment:/`, or env path).
   */
  resolveDeliverableLink?: (
    canonicalRef: string,
    label: string
  ) =>
    | {
        icon?: DeliverableIconKind
        title?: string
        unavailable?: boolean
        unavailableReason?: string
      }
    | undefined
}

// What a resolved attachment/space/env image may show from: an HTTP link, the server's
// blob/space/environment content path, or inline bytes.
const ATTACHMENT_SRC =
  /^(?:https?:\/\/|\/api\/(?:blob\/|cloud-space\/files\/|environments\/[^/?#]+\/files\/content(?:\?|$))|data:image\/)/i
// The resolver & options of the sanitize call in progress (sanitizing is synchronous).
let resolveAttachmentSrc: SanitizeOptions['resolveAttachmentSrc']
let allowDeliverableLinks = false
let verifiedDeliverables: WeakMap<Element, string> | null = null
let verifiedAttachments: WeakMap<Element, string> | null = null

const SPOOFABLE_DELIVERABLE_ATTRS = new Set([
  'data-deliverable-ref',
  'data-deliverable-icon',
  'data-deliverable-label',
  'data-deliverable-unavailable',
  'data-attachment-ref',
])

purify.addHook('uponSanitizeAttribute', (node, data) => {
  if (SPOOFABLE_DELIVERABLE_ATTRS.has(data.attrName)) {
    data.keepAttr = false
    return
  }
  if (
    data.attrName === 'class' &&
    (data.attrValue.includes('deliverable-inline-link') ||
      data.attrValue.includes('is-unavailable'))
  ) {
    const cleaned = data.attrValue
      .split(/\s+/)
      .filter((token) => token && token !== 'deliverable-inline-link' && token !== 'is-unavailable')
      .join(' ')
    if (cleaned) data.attrValue = cleaned
    else data.keepAttr = false
    return
  }
  if (data.attrName === 'onclick' && node.nodeName === 'LABEL')
    data.forceKeepAttr = CODE_TAB_ONCLICK.test(data.attrValue)
  if (data.attrName === 'href' && node.nodeName === 'A' && allowDeliverableLinks) {
    const canonical = parseDeliverableUri(data.attrValue)?.canonical
    if (canonical) {
      data.attrValue = '#'
      verifiedDeliverables?.set(node, canonical)
    }
    return
  }
  // An attachment:/, space:/, or environment file image takes the address it resolves to before
  // DOMPurify judges the source; an unresolved one drops `src` so relative env paths never fire
  // bogus app-origin requests.
  if (data.attrName !== 'src' || node.nodeName !== 'IMG' || !resolveAttachmentSrc) return
  const canonical = parseDeliverableUri(data.attrValue)?.canonical
  if (!canonical) return
  const src = resolveAttachmentSrc(canonical)
  if (!src) {
    data.keepAttr = false
    return
  }
  if (typeof src === 'string') {
    if (!ATTACHMENT_SRC.test(src)) {
      data.keepAttr = false
      return
    }
    data.attrValue = src
  } else {
    // Only the resolver can supply a local object URL it created. Never admit
    // blob: from Markdown or the server's link fields into the general allowlist.
    if (!src.objectUrl.startsWith('blob:')) {
      data.keepAttr = false
      return
    }
    node.setAttribute('src', src.objectUrl)
    data.forceKeepAttr = true
  }
  verifiedAttachments?.set(node, canonical)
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

const iconNodes = new Map<DeliverableIconKind, Element>()
function cloneDeliverableIcon(kind: DeliverableIconKind, doc: Document): Node | null {
  let cached = iconNodes.get(kind)
  if (!cached) {
    const parsed = new DOMParser().parseFromString(deliverableIconSvg(kind), 'text/html')
    const svg = parsed.body.firstElementChild
    if (!svg) return null
    iconNodes.set(kind, svg)
    cached = svg
  }
  return doc.importNode(cached, true)
}

function decorateDeliverableLinks(
  root: HTMLElement,
  verified: WeakMap<Element, string>,
  resolve?: SanitizeOptions['resolveDeliverableLink']
) {
  const doc = root.ownerDocument
  for (const anchor of root.querySelectorAll<HTMLAnchorElement>('a')) {
    const ref = verified.get(anchor)
    if (!ref) continue
    anchor.setAttribute('data-deliverable-ref', ref)
    const existingClass = anchor.getAttribute('class') ?? ''
    if (!existingClass.split(/\s+/).includes('deliverable-inline-link')) {
      anchor.setAttribute('class', `${existingClass} deliverable-inline-link`.trim())
    }
    const label = (anchor.textContent ?? '').trim()
    const parsed = parseDeliverableUri(ref)
    const info = resolve?.(ref, label)
    const fallbackName = parsed?.kind === 'space' || parsed?.kind === 'env' ? parsed.name : label
    const iconKind = info?.icon ?? classifyDeliverableIcon(fallbackName)
    const labelSpan = doc.createElement('span')
    labelSpan.className = 'deliverable-inline-label'
    labelSpan.setAttribute('data-deliverable-label', '')
    while (anchor.firstChild) labelSpan.appendChild(anchor.firstChild)
    const svg = cloneDeliverableIcon(iconKind, doc)
    if (svg) anchor.appendChild(svg)
    anchor.appendChild(labelSpan)
    const fallbackTitle =
      (parsed?.kind === 'space' || parsed?.kind === 'env') && parsed.path !== label
        ? parsed.path
        : ''
    if (info?.unavailable) {
      anchor.setAttribute('data-deliverable-unavailable', 'true')
      anchor.setAttribute('aria-disabled', 'true')
      const classes = anchor.getAttribute('class') ?? ''
      if (!classes.split(/\s+/).includes('is-unavailable')) {
        anchor.setAttribute('class', `${classes} is-unavailable`.trim())
      }
    }
    const title = info ? (info.title ?? info.unavailableReason ?? '') : fallbackTitle
    if (title && !anchor.hasAttribute('title')) anchor.setAttribute('title', title)
  }
}

/** Sanitized body for callers that edit the DOM before serializing it once. */
export function sanitizeMarkdownDom(html: string | Node, options?: SanitizeOptions): HTMLElement {
  resolveAttachmentSrc = options?.resolveAttachmentSrc
  allowDeliverableLinks = Boolean(options?.allowDeliverableLinks)
  const deliverables = new WeakMap<Element, string>()
  const attachments = new WeakMap<Element, string>()
  verifiedDeliverables = deliverables
  verifiedAttachments = attachments
  let body: HTMLElement
  try {
    // RETURN_DOM hands back the parsed document's body.
    body = purify.sanitize(html, CONFIG) as HTMLElement
  } finally {
    resolveAttachmentSrc = undefined
    allowDeliverableLinks = false
    verifiedDeliverables = null
    verifiedAttachments = null
  }
  for (const img of body.querySelectorAll<HTMLImageElement>('img')) {
    const ref = attachments.get(img)
    if (ref && img.hasAttribute('src')) img.setAttribute('data-attachment-ref', ref)
  }
  for (const style of body.querySelectorAll('style')) keepDiagramRules(style)
  neutralizeCharts(body)
  if (options?.allowDeliverableLinks) {
    decorateDeliverableLinks(body, deliverables, options.resolveDeliverableLink)
  }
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
      // A block naming an attachment or space deliverable shows what it resolves to now, which may have changed.
      const reusable =
        (!options?.resolveAttachmentSrc && !options?.allowDeliverableLinks) ||
        !mayHoldDeliverableUri(key)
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
