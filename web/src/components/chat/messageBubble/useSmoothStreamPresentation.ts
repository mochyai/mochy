import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import {
  createStreamingSanitizer,
  sanitizeMarkdownHtml,
  type SanitizeOptions,
} from '@/shared/lib/markdownSanitizer'
import { arcAt, useCursorFollowMotion, type CaretPoint } from './useCursorFollowMotion'
import { BATCH_STAGGER_CAP_MS, BATCH_STAGGER_MS } from '../batchEntrance'

export const STREAM_REVEAL_DURATION = 180
// Code and math stay still; text-only elements would serialize a fade span as literal text.
const UNFADED = [
  'pre, svg, math, .katex, .MathJax',
  'script, style, textarea, title, xmp, iframe, noembed, noframes, noscript, plaintext',
].join(', ')
// Blocks no line can be cut out of: they come in whole (lineIn).
const WHOLE_BLOCKS = 'pre, table, .md-editor-code, .md-editor-mermaid, .md-editor-katex-block'
const reducedMotion = () =>
  typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
const segmenter =
  typeof Intl.Segmenter === 'function'
    ? new Intl.Segmenter(undefined, { granularity: 'grapheme' })
    : undefined

/**
 * A run [start, end) of rendered plain text, arrived at `arrived`. It fades in from
 * `born`: once the caret has passed it, so the caret leads the text it reveals. Before
 * that it waits unseen; `arc` is how far along the caret's path its end lies.
 */
type Reveal = { start: number; end: number; arrived: number; born?: number; arc?: number }
// A run the caret has not reached in this long fades in anyway (a stalled or lost caret).
const WAIT_LIMIT = 160
// The fade's own curve (fast in, gentle out), as opacity for its age. Written inline,
// frame by frame: md-editor rebuilds the spans on every render, and a CSS animation
// resumed through a negative delay on a rebuilt span restarts behind where it was in
// WebKit, so a fading glyph flickers as the stream goes on.
export const fadeOpacity = (age: number) => {
  const p = Math.min(1, Math.max(0, age / STREAM_REVEAL_DURATION))
  return 1 - (1 - p) ** 3
}

// Rejecting an unfaded element skips its whole subtree, so highlighted code costs nothing.
const fadeableFilter = (node: Node) =>
  node instanceof Element
    ? node.matches(UNFADED)
      ? NodeFilter.FILTER_REJECT
      : NodeFilter.FILTER_SKIP
    : (node as Text).data
      ? NodeFilter.FILTER_ACCEPT
      : NodeFilter.FILTER_SKIP

function fadeableText(root: Node) {
  const walker = document.createTreeWalker(
    root,
    NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
    fadeableFilter
  )
  const nodes: Text[] = []
  while (walker.nextNode()) nodes.push(walker.currentNode as Text)
  return nodes
}

const plainText = (root: Node) =>
  fadeableText(root)
    .map((node) => node.data)
    .join('')

// Code points that join a grapheme to their neighbour: ZWJ, variation selectors, flag
// halves (which pair up by count), skin tones and tag characters, plus any mark.
const JOINING_RANGES = [
  [0x200d, 0x200d],
  [0xfe00, 0xfe0f],
  [0x1f1e6, 0x1f1ff],
  [0x1f3fb, 0x1f3ff],
  [0xe0020, 0xe007f],
] as const
const MARK = /^\p{M}$/u
const LOW_SURROGATE = /[\udc00-\udfff]/
const joins = (text: string, at: number) => {
  const point = at >= 0 ? text.codePointAt(at) : undefined
  if (point === undefined) return false
  return (
    JOINING_RANGES.some(([low, high]) => point >= low && point <= high) ||
    MARK.test(String.fromCodePoint(point))
  )
}

/** The nearest index at or before `from` where segmenting may start without mis-pairing. */
function safeWindowStart(text: string, from: number) {
  while (from > 0) {
    const before = LOW_SURROGATE.test(text[from - 1] ?? '') ? from - 2 : from - 1
    if (!LOW_SURROGATE.test(text[from] ?? '') && !joins(text, from) && !joins(text, before))
      return from
    from--
  }
  return 0
}

/** Moves `index` back to the start of its grapheme, so a fade never splits an emoji. */
function graphemeStart(text: string, index: number) {
  if (!segmenter || index <= 0 || index >= text.length) return index
  const from = safeWindowStart(text, Math.max(0, index - 32))
  let start = index
  for (const segment of segmenter.segment(text.slice(from, index + 8))) {
    if (from + segment.index > index) break
    start = from + segment.index
  }
  return start
}

/** The last grapheme of `text[0, end)`, so the caret measures a whole emoji or accent. */
function lastGrapheme(text: string, end: number) {
  const start = graphemeStart(text, end - 1)
  return text.slice(start, end)
}

// Text ending in one of these is not prose: diagrams, display math, code and tables get no caret.
const CARETLESS = 'pre, table, svg, .md-editor-mermaid, .md-editor-katex-block'
// Inline math lays its glyphs out of DOM order; the caret goes after the whole formula.
const ATOMIC = '.katex, .MathJax, math'

// Direct owned preview elements inside `.smooth-stream-text` (or unit-test roots),
// ignoring any `.md-editor-preview` nested inside rendered markdown HTML.
const OWNED_PREVIEWS = [
  ':scope > .md-editor-preview',
  ':scope > .md-editor > .md-editor-preview',
  ':scope > .md-editor > .md-editor-preview-wrapper > .md-editor-preview',
  ':scope > .streaming-md-blocks > .md-editor > .md-editor-preview',
  ':scope > .streaming-md-blocks > .md-editor > .md-editor-preview-wrapper > .md-editor-preview',
].join(', ')

/** The block holding the final visible text across one or more preview segments. */
function caretLeaf(root: HTMLElement) {
  const previews = root.querySelectorAll(OWNED_PREVIEWS)
  let leaf: Element | null | undefined
  for (let i = previews.length - 1; i >= 0; i--) {
    const candidate = previews[i]?.lastElementChild
    if (candidate) {
      leaf = candidate
      break
    }
  }
  if (leaf?.matches('ul, ol')) {
    leaf = [...leaf.querySelectorAll('li')].filter((li) => !li.querySelector('ul, ol')).at(-1)
  } else if (leaf?.matches('blockquote')) {
    leaf = leaf.lastElementChild
    while (leaf?.lastElementChild && leaf.matches('blockquote, ul, ol'))
      leaf = leaf.lastElementChild
  }
  return leaf?.matches('p, h1, h2, h3, h4, h5, h6, li') ? leaf : undefined
}

/**
 * The box the caret follows: the final visible glyph of `leaf`, or nothing when the
 * leaf ends in non-prose. `host` supplies the caret's font size.
 */
function caretGlyph(leaf: Element, range: Range) {
  const walker = document.createTreeWalker(leaf, NodeFilter.SHOW_TEXT)
  let text: Text | undefined
  while (walker.nextNode())
    if (walker.currentNode.textContent?.trim()) text = walker.currentNode as Text
  const parent = text?.parentElement
  if (!text || !parent || parent.closest(CARETLESS)) return undefined
  const atom = parent.closest(ATOMIC)
  if (atom && leaf.contains(atom))
    return { host: atom.parentElement ?? leaf, rect: () => atom.getBoundingClientRect() }
  const end = text.data.trimEnd().length
  const final = lastGrapheme(text.data, end)
  range.setStart(text, end - final.length)
  range.setEnd(text, end)
  // jsdom has no layout for ranges.
  if (typeof range.getClientRects !== 'function') return { host: parent, rect: () => undefined }
  return { host: parent, rect: () => Array.from(range.getClientRects()).at(-1) }
}

/**
 * View-only stream polish: fades in newly rendered text and drives a caret that
 * follows the last glyph. `live` limits layout work to messages still streaming.
 */
export function useSmoothStreamPresentation(options: {
  root: Ref<HTMLElement | null | undefined>
  displayed: Ref<string>
  live: Ref<boolean>
  /** Identifies the active text segment when a streaming reply splits across multiple bubbles. */
  segment?: Ref<string>
  /** A row new to the reader: text it already has when it mounts appears, not history. */
  land?: boolean
  /** True while text is released to catch up on a step already over (fast-forward). */
  catchUp?: () => boolean
  /**
   * One stream: the caret this one takes over from (reasoning's, for the reply after
   * it) while it is on screen, and what to do once this one has set off from it.
   */
  takeOver?: () => HTMLElement | null | undefined
  handOff?: () => void
  /** The caret moved (each frame it travels). */
  onCaretMove?: () => void
  /** How the rendered HTML is sanitized (attachment pictures it shows). */
  sanitize?: SanitizeOptions
}) {
  const positioned = ref(false)
  const fading = ref(false)
  // True while the leading block of the active tail (or a lineIn mask sweep) is still fading,
  // so block freezing waits until the candidate prefix finishes fading instead of snapping opacity.
  const headFading = ref(false)
  // Text laid out that the caret has not reached yet: not on screen.
  const unreached = ref(false)
  const cursor = shallowRef<HTMLElement | null>(null)
  // A run is passed once the caret is as far along its path as the run's end; half a
  // glyph early, so the fade starts as the caret reaches it, not after.
  const motion = useCursorFollowMotion(cursor, (_x, _y, along) => {
    options.onCaretMove?.()
    // Past a line's start it is on that line.
    for (const start of lineStarts) if (along >= start.arc) entered = Math.max(entered, start.y)
    const now = performance.now()
    for (const reveal of reveals)
      if (reveal.born === undefined && along >= (reveal.arc ?? -Infinity) - caretHeight / 2)
        release(reveal, now)
  })
  const pending = computed(() => fading.value || motion.moving.value)
  let changed = false
  let hadContent = false
  let previousHtml = ''
  let previousText: string | undefined = ''
  let previousBlocks: { html: string; text: string }[] = []
  let activeSegmentKey: string | undefined
  let activeSettledLength = 0
  let activeSettledBlocks = 0
  let pendingDroppedBlocks = 0
  let tailShiftMode: 'none' | 'settled' | 'reset' = 'none'
  let reveals: Reveal[] = []
  let fadeTimer: ReturnType<typeof setTimeout> | undefined
  let observers: { disconnect(): void }[] = []
  let caretHeight = 0
  // One Range per message, reused by every measure: each live Range adds to the cost
  // of every DOM mutation in the document until a major GC collects it, and a burst
  // of frames (a fast seek) leaves no idle time for one.
  let caretRange: Range | undefined
  let lineRange: Range | undefined
  let tookOver = false
  // The line the caret is on (its y), and where along its path it enters each line ahead.
  let entered = -Infinity
  let lineStarts: { arc: number; y: number }[] = []
  let sanitizeStreaming: ReturnType<typeof createStreamingSanitizer> | undefined
  // The final Markdown commit can land after the stream stops and only restyle text.
  let remeasure = false
  let observedRoot: HTMLElement | null | undefined
  let measureFrame: number | undefined

  // Sampled when the text changes, not when md-editor renders it a task later: the final
  // chunk renders after the stream ends, while a resync of a settled message never fades.
  watch(
    options.displayed,
    (next, prev) => {
      if (prev && !next.startsWith(prev) && next.length < prev.length) {
        // Full non-append replacement / clear resets initial-content guard.
        if (!next.trim()) hadContent = false
      }
      changed ||= options.live.value
    },
    { flush: 'sync' }
  )
  const measure = () => {
    const root = options.root.value
    // Lined in: its runs are released, and the caret goes straight to the end.
    const swept = !!root && appearing && lineIn(root)
    if (!root || !(options.live.value || pending.value || remeasure)) return
    remeasure = false
    const leaf = caretLeaf(root)
    const caret = leaf && caretGlyph(leaf, (caretRange ??= document.createRange()))
    if (!caret) {
      positioned.value = false
      releaseAll()
      return
    }
    const glyph = caret.rect()
    if (!glyph || (!glyph.width && !glyph.height)) return
    // Entrance pops scale the bubble; measure in its unscaled coordinates.
    const box = root.getBoundingClientRect()
    const scale = box.width / (parseFloat(getComputedStyle(root).width) || box.width) || 1
    const host = getComputedStyle(caret.host)
    const size = parseFloat(host.fontSize) || 14
    const width = cursor.value?.offsetWidth || 2
    // A CJK line fills edge to edge; keep the caret inside the root, which reasoning clips.
    const limit = root.clientWidth ? root.clientWidth - width : Infinity
    // The caret trails the glyph in reading order: right of it, or left of it in RTL.
    const after =
      host.direction === 'rtl'
        ? (glyph.left - box.left) / scale - 2 - width
        : (glyph.right - box.left) / scale + 2
    const x = Math.max(0, Math.min(after, limit))
    const y = (glyph.bottom - box.top) / scale - size
    if (cursor.value && size !== caretHeight)
      cursor.value.style.height = `${(caretHeight = size)}px`
    // The caret goes in reading order: onto a later line by way of where that line
    // starts (its line box in the block it is in), not straight to the glyph mid-line.
    const at = (rect: DOMRect | DOMRectReadOnly, side: 'left' | 'right'): CaretPoint => ({
      x: Math.max(0, Math.min((rect[side] - box.left) / scale + (side === 'right' ? 2 : 0), limit)),
      y: (rect.bottom - box.top) / scale - size,
    })
    // One caret: the very first placement sets off from the caret it takes over, if
    // that one is still on screen; never again (a caret losing its place in a code
    // block or a table and finding it again stays where it is).
    const prior =
      !tookOver && !positioned.value && !reducedMotion() ? options.takeOver?.() : undefined
    if (!positioned.value) tookOver = true
    const priorBox = prior?.offsetHeight ? prior.getBoundingClientRect() : undefined
    if (priorBox) {
      motion.standAt((priorBox.left - box.left) / scale, (priorBox.top - box.top) / scale)
      entered = (priorBox.top - box.top) / scale
      options.handOff?.()
    }
    const from = motion.position()
    const instant = (!positioned.value && !priorBox) || reducedMotion() || (swept && !priorBox)
    if (instant) entered = y
    const via: CaretPoint[] = []
    const block = caret.host.closest('p, li, h1, h2, h3, h4, h5, h6, td, th, blockquote')
    if (!instant && host.direction !== 'rtl' && y > entered + size / 2 && block) {
      const range = (lineRange ??= document.createRange())
      range.selectNodeContents(block)
      let start: CaretPoint | undefined
      for (const rect of range.getClientRects()) {
        const left = at(rect, 'left')
        if (Math.abs(left.y - y) < size / 2 && (!start || left.x < start.x)) start = left
      }
      if (start && start.x < x - 1) via.push(start)
    }
    lineStarts = via.map((point) => ({ arc: 0, y: point.y }))
    // Waiting text behind the caret in reading order (Markdown re-rendering a passed
    // stretch, a bold closing) is not on its way: it shows at once.
    const behind = (p: CaretPoint) =>
      p.y < entered - size / 2 || (Math.abs(p.y - entered) < size / 2 && p.x <= from.x + 1)
    const now = performance.now()
    const ends = new Map<Reveal, CaretPoint>()
    for (const reveal of reveals) {
      if (reveal.born !== undefined) continue
      const spans = root.querySelectorAll(`[data-reveal="${reveal.start}"]`)
      const rects = spans[spans.length - 1]?.getClientRects()
      const last = rects?.[rects.length - 1]
      if (!last) continue
      const end = at(last, 'right')
      if (!instant && behind(end)) release(reveal, now)
      else ends.set(reveal, end)
    }
    const path = motion.place(x, y, instant, via)
    const firstVia = via[0]
    if (firstVia) {
      for (const line of lineStarts) line.arc = arcAt(path, { x: firstVia.x, y: line.y })
    }
    for (const [reveal, end] of ends) reveal.arc = arcAt(path, end)
    if (!motion.moving.value) entered = Math.max(entered, y)
    positioned.value = true
    // Landed at once (or already there): nothing is left to pass.
    if (instant || !motion.moving.value) releaseAll()
  }

  const scheduleResizeMeasure = () => {
    if (measureFrame !== undefined) return
    if (typeof requestAnimationFrame !== 'function') {
      measure()
      return
    }
    measureFrame = requestAnimationFrame(() => {
      measureFrame = undefined
      measure()
    })
  }

  const disconnectObservers = () => {
    observers.forEach((observer) => observer.disconnect())
    observers = []
    observedRoot = undefined
    if (measureFrame !== undefined) {
      cancelAnimationFrame(measureFrame)
      measureFrame = undefined
    }
  }

  const syncObservers = () => {
    const root = options.root.value
    const active = !!root && (options.live.value || pending.value || appearing || remeasure)
    if (!active) {
      disconnectObservers()
      return
    }
    if (observedRoot === root && observers.length) return
    disconnectObservers()
    observedRoot = root
    const resize = new ResizeObserver(scheduleResizeMeasure)
    resize.observe(root)
    const mutations = new MutationObserver(measure)
    mutations.observe(root, { subtree: true, childList: true, characterData: true })
    observers = [resize, mutations]
  }

  watch(
    options.root,
    (root, oldRoot) => {
      if (oldRoot && oldRoot !== root) clearRootEffects(oldRoot)
      disconnectObservers()
      positioned.value = false
      caretHeight = 0
      cursor.value = root?.querySelector<HTMLElement>(':scope > .stream-cursor') ?? null
      if (!root) return
      syncObservers()
      measure()
    },
    { flush: 'post' }
  )

  watch(
    () => options.live.value || pending.value,
    () => {
      syncObservers()
    },
    { flush: 'post' }
  )

  if (options.segment) {
    watch(
      options.segment,
      () => {
        clearRootEffects(options.root.value)
        clearLineMask()
        clearTimeout(fadeTimer)
        if (fadeFrame !== undefined) {
          cancelAnimationFrame(fadeFrame)
          fadeFrame = undefined
        }
        previousHtml = ''
        previousText = ''
        reveals = []
        sanitizeStreaming = undefined
        unreached.value = false
        fading.value = false
        positioned.value = false
        entered = -Infinity
        lineStarts = []
        syncObservers()
      },
      { flush: 'sync' }
    )
  }

  const track = (previous: string, text: string, now: number) => {
    const max = Math.min(previous.length, text.length)
    let prefix = 0
    while (prefix < max && previous.charCodeAt(prefix) === text.charCodeAt(prefix)) prefix++
    let suffix = 0
    while (
      suffix < max - prefix &&
      previous.charCodeAt(previous.length - 1 - suffix) ===
        text.charCodeAt(text.length - 1 - suffix)
    )
      suffix++
    // Markdown can rewrite text in place (`**a` → `a`): only the changed middle is new.
    const end = text.length - suffix
    const start = end > prefix ? graphemeStart(text, prefix) : prefix
    const kept = previous.length - suffix
    const shift = text.length - previous.length
    const head: Reveal[] = []
    const tail: Reveal[] = []
    for (const reveal of reveals) {
      if (reveal.start < start) head.push({ ...reveal, end: Math.min(reveal.end, start) })
      if (reveal.end > kept)
        tail.push({
          ...reveal,
          start: Math.max(reveal.start, kept) + shift,
          end: reveal.end + shift,
        })
    }
    // With no caret on screen there is nothing to wait for: it fades in now.
    const run: Reveal = { start, end, arrived: now, born: positioned.value ? undefined : now }
    reveals = end > start ? [...head, run, ...tail] : [...head, ...tail]
  }

  const wrap = (nodes: Text[], now: number, startOffset = 0) => {
    let offset = startOffset
    for (const node of nodes) {
      const from = offset
      offset += node.data.length
      const hits = reveals.filter((reveal) => reveal.start < offset && reveal.end > from)
      if (!hits.length) continue
      const fragment = document.createDocumentFragment()
      let at = from
      for (const reveal of hits) {
        const start = Math.max(reveal.start, from)
        const end = Math.min(reveal.end, offset)
        const value = node.data.slice(start - from, end - from)
        if (start > at) fragment.append(node.data.slice(at - from, start - from))
        at = end
        // Whitespace between blocks must stay bare text, or a <table> would foster-parent it.
        if (!value.trim()) {
          fragment.append(value)
          continue
        }
        const span = document.createElement('span')
        span.className = 'stream-glyph-enter'
        span.dataset.reveal = String(reveal.start)
        // md-editor replaces the HTML on every render; a negative delay resumes the fade.
        if (reveal.born === undefined) span.classList.add('stream-glyph-wait')
        span.style.opacity = String(reveal.born === undefined ? 0 : fadeOpacity(now - reveal.born))
        span.textContent = value
        fragment.append(span)
      }
      if (at < offset) fragment.append(node.data.slice(at - from))
      node.replaceWith(fragment)
    }
  }

  // Finished fades leave spans with frozen negative delays; a later re-attach or
  // display:none reflow would replay them, so the settled DOM goes back to plain text.
  const unwrapFades = (target: HTMLElement | null | undefined = options.root.value) => {
    const parents = new Set<Node>()
    for (const span of target?.querySelectorAll('.stream-glyph-enter') ?? []) {
      if (span.parentNode) parents.add(span.parentNode)
      span.replaceWith(span.textContent ?? '')
    }
    parents.forEach((parent) => parent.normalize())
  }

  // Fading spans on screen get their opacity each frame from their run's age; a render
  // in between rebuilds them at the same value.
  let fadeFrame: number | undefined
  const paintFades = () => {
    fadeFrame = undefined
    const root = options.root.value
    if (!root) return
    const now = performance.now()
    let moving = false
    for (const reveal of reveals) {
      if (reveal.born === undefined) continue
      const opacity = fadeOpacity(now - reveal.born)
      if (opacity < 1) moving = true
      for (const span of root.querySelectorAll<HTMLElement>(`[data-reveal="${reveal.start}"]`)) {
        span.classList.remove('stream-glyph-wait')
        span.style.opacity = String(opacity)
      }
    }
    if (headFading.value) updateHeadFading(now)
    if (moving && typeof requestAnimationFrame === 'function')
      fadeFrame = requestAnimationFrame(paintFades)
  }
  const animateFades = () => {
    if (fadeFrame === undefined && typeof requestAnimationFrame === 'function')
      fadeFrame = requestAnimationFrame(paintFades)
  }
  /** Starts a waiting run's fade now; its spans follow from the next frame. */
  const release = (reveal: Reveal, now: number) => {
    reveal.born = now
    animateFades()
    holdFade(now)
  }
  const releaseAll = () => {
    const now = performance.now()
    for (const reveal of reveals) if (reveal.born === undefined) release(reveal, now)
  }

  const updateHeadFading = (now = performance.now()) => {
    if (lineFrame !== undefined || appearing) {
      headFading.value = true
      return
    }
    if (!reveals.length) {
      headFading.value = false
      return
    }
    // Guard every block strictly before the final 2 blocks (the entire candidate settled
    // prefix), or block 0 when <= 2 blocks exist so a 3rd block arriving mid-fade cannot
    // snap it. Blocks at the active frontier still stream without starving settlement.
    const nonWsBlocks: { end: number }[] = []
    let offset = 0
    for (const block of previousBlocks) {
      offset += block.text.length
      if (block.html.trim()) nonWsBlocks.push({ end: offset })
    }
    const guardCount =
      nonWsBlocks.length >= 3 ? nonWsBlocks.length - 2 : Math.min(1, nonWsBlocks.length)
    const guardedEnd = guardCount > 0 ? (nonWsBlocks[guardCount - 1]?.end ?? 0) : 0
    headFading.value =
      guardedEnd > 0 &&
      reveals.some(
        (r) =>
          r.start < guardedEnd && (r.born === undefined || now - r.born < STREAM_REVEAL_DURATION)
      )
  }

  const holdFade = (now: number) => {
    clearTimeout(fadeTimer)
    unreached.value = reveals.some((reveal) => reveal.born === undefined)
    fading.value = reveals.length > 0
    updateHeadFading(now)
    if (!fading.value) return
    const waiting = reveals.filter((reveal) => reveal.born === undefined)
    if (waiting.length) {
      // Checked again when the oldest waiting run runs out of patience.
      const due = Math.min(...waiting.map((reveal) => reveal.arrived)) + WAIT_LIMIT
      fadeTimer = setTimeout(() => {
        const at = performance.now()
        for (const reveal of reveals)
          if (reveal.born === undefined && at - reveal.arrived >= WAIT_LIMIT) release(reveal, at)
        // Out of patience, not passed: the caret may not be moving, so frames may not run.
        paintFades()
        holdFade(at)
      }, due - now)
      return
    }
    const until = Math.max(...reveals.map((reveal) => reveal.born ?? now)) + STREAM_REVEAL_DURATION
    fadeTimer = setTimeout(() => {
      fading.value = false
      reveals = []
      updateHeadFading()
      unwrapFades()
    }, until - now)
  }

  // Several lines appearing at once (text a row lands with; text released to catch up on
  // a step already over) come in a line at a time, top to bottom, as rows entering
  // together do. The line the new text starts on fades as usual; the lines below it follow
  // 30ms apart, by a mask on the root, as the spans under it are rebuilt on every render.
  // Text that streams on (or under two lines) keeps the caret-led glyph fade.
  let appearing = !!options.land && !!options.displayed.value.trim()
  let lineFrame: number | undefined
  let maskedRoot: HTMLElement | undefined
  const clearLineMask = (target: HTMLElement | null | undefined = maskedRoot) => {
    if (lineFrame !== undefined) {
      cancelAnimationFrame(lineFrame)
      lineFrame = undefined
    }
    target?.style.removeProperty('mask-image')
    target?.style.removeProperty('-webkit-mask-image')
    if (target === maskedRoot) maskedRoot = undefined
  }
  const clearRootEffects = (target: HTMLElement | null | undefined) => {
    if (!target) return
    if (maskedRoot === target) clearLineMask(target)
    else {
      target.style.removeProperty('mask-image')
      target.style.removeProperty('-webkit-mask-image')
    }
    unwrapFades(target)
  }
  const lineIn = (root: HTMLElement) => {
    appearing = false
    if (reducedMotion() || typeof requestAnimationFrame !== 'function') return false
    const range = document.createRange()
    if (typeof range.getClientRects !== 'function') return false
    const box = root.getBoundingClientRect()
    const scale = box.width / (parseFloat(getComputedStyle(root).width) || box.width) || 1
    const local = (bottom: number) => Math.round((bottom - box.top) / scale)
    // Where the new text starts: the bottom of the line its first run begins on. The
    // latest render's runs, waiting or not (with no caret placed, they show at once).
    const latest = Math.max(...reveals.map((reveal) => reveal.arrived))
    const first = reveals
      .filter((reveal) => reveal.arrived === latest)
      .reduce<Reveal | undefined>((a, b) => (a && a.start <= b.start ? a : b), undefined)
    const start = first && root.querySelector(`[data-reveal="${first.start}"]`)?.getClientRects()[0]
    const origin = start ? local(start.bottom) : 0
    // What comes in below it, top to bottom: each text line, and each block no line
    // can be cut out of (code, a table, display math) as one, whole.
    type Unit = { top: number; bottom: number }
    const lines = new Map<number, Unit>()
    const blocks = new Map<Element, Unit>()
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const block = node.parentElement?.closest(WHOLE_BLOCKS)
      if (block && root.contains(block)) {
        if (blocks.has(block)) continue
        const rect = block.getBoundingClientRect()
        const unit = { top: local(rect.top), bottom: local(rect.bottom) }
        // One the new text starts inside shows as it is: it never fades in parts.
        if (unit.top >= origin - 1 && unit.bottom > origin + 1) blocks.set(block, unit)
        continue
      }
      range.selectNodeContents(node)
      for (const rect of range.getClientRects()) {
        const bottom = local(rect.bottom)
        if (!rect.width || bottom <= origin + 1) continue
        const top = Math.max(origin, local(rect.top))
        const line = lines.get(bottom)
        lines.set(bottom, { top: Math.min(line?.top ?? top, top), bottom })
      }
    }
    const units = [...lines.values(), ...blocks.values()].sort((a, b) => a.top - b.top)
    if (units.length + (start ? 1 : 0) < 2) return false
    releaseAll()
    // Each starts a stagger slot after the one above, as rows entering together do;
    // past the cap they come in together. The line the new text starts on is slot 0.
    const lead = start ? 1 : 0
    const delayOf = (index: number) =>
      Math.min((index + lead) * BATCH_STAGGER_MS, BATCH_STAGGER_CAP_MS)
    const end = delayOf(units.length - 1) + STREAM_REVEAL_DURATION
    const begun = performance.now()
    const stop = (alpha: number, y: number) => `rgb(0 0 0 / ${+alpha.toFixed(3)}) ${y}px`
    const paint = () => {
      lineFrame = undefined
      const t = performance.now() - begun
      if (t >= end) {
        clearLineMask(root)
        updateHeadFading()
        return
      }
      // A unit is one shade top to bottom; what streams in under the last takes its shade.
      const stops = [stop(1, 0), stop(1, origin)]
      units.forEach((unit, index) => {
        const alpha = fadeOpacity(Math.max(0, t - delayOf(index)))
        stops.push(stop(alpha, unit.top), stop(alpha, unit.bottom))
      })
      const mask = `linear-gradient(to bottom, ${stops.join(', ')})`
      maskedRoot = root
      root.style.setProperty('mask-image', mask)
      root.style.setProperty('-webkit-mask-image', mask)
      lineFrame = requestAnimationFrame(paint)
    }
    paint()
    return true
  }

  /**
   * Aligns the local tail diff baseline synchronously when a settled chunk freezes
   * or when the active streaming segment changes, without touching channel-level
   * `unreached` / `fading` or re-triggering the initial `lineIn` sweep.
   */
  const syncTailBoundary = (boundary: {
    segmentKey: string
    settledLength: number
    settledBlockCount: number
  }) => {
    if (activeSegmentKey === undefined) {
      activeSegmentKey = boundary.segmentKey
      activeSettledLength = boundary.settledLength
      activeSettledBlocks = boundary.settledBlockCount
      return
    }
    if (
      boundary.segmentKey === activeSegmentKey &&
      boundary.settledLength === activeSettledLength
    ) {
      return
    }
    if (boundary.segmentKey !== activeSegmentKey) {
      activeSegmentKey = boundary.segmentKey
      activeSettledLength = boundary.settledLength
      activeSettledBlocks = boundary.settledBlockCount
      pendingDroppedBlocks = 0
      previousText = ''
      previousHtml = ''
      previousBlocks = []
      sanitizeStreaming = undefined
      tailShiftMode = 'none'
      return
    }
    if (boundary.settledLength > activeSettledLength) {
      pendingDroppedBlocks += Math.max(0, boundary.settledBlockCount - activeSettledBlocks)
      activeSettledLength = boundary.settledLength
      activeSettledBlocks = boundary.settledBlockCount
      tailShiftMode = 'settled'
    } else {
      // Fallback to unsplit preview (e.g., reference definition arrived or non-append rewrite).
      activeSettledLength = boundary.settledLength
      activeSettledBlocks = boundary.settledBlockCount
      pendingDroppedBlocks = 0
      tailShiftMode = 'reset'
      sanitizeStreaming = undefined
    }
  }

  /**
   * When a prefix of the active tail moves into a settled preview, drop the exact
   * leading blocks from `previousBlocks` / `previousText` and shift active `reveals`
   * so untouched blocks in the remaining tail never re-fade.
   *
   * Skips whitespace-only `#text` separator nodes (`\n`) between HTML blocks and probes
   * the exact settled block-count delta first so repeated identical paragraphs align
   * unambiguously even when the final retained block grows on the same frame.
   */
  const dropSettledPrefix = (
    nextBlocks: readonly { html: string; text: string }[],
    expectedDrop: number
  ) => {
    const prevContent: { html: string; text: string; offset: number }[] = []
    let prevOffset = 0
    for (const block of previousBlocks) {
      if (block.html.trim()) {
        prevContent.push({ html: block.html, text: block.text, offset: prevOffset })
      }
      prevOffset += block.text.length
    }
    const nextContent = nextBlocks.filter((b) => b.html.trim())
    if (!prevContent.length || !nextContent.length) {
      previousText = ''
      reveals = []
      return
    }
    const prevLen = prevContent.length
    const nextLen = nextContent.length
    const matchesAt = (d: number) => {
      if (d < 1 || d >= prevLen) return false
      const kept = prevLen - d
      if (kept > nextLen) return false
      for (let j = 0; j < kept - 1; j++) {
        if (prevContent[d + j]?.html !== nextContent[j]?.html) return false
      }
      const prevLast = prevContent[prevLen - 1]
      const nextLast = nextContent[kept - 1]
      if (!prevLast || !nextLast) return false
      if (nextLast.html === prevLast.html) return true
      if (prevLast.text.length > 0) return nextLast.text.startsWith(prevLast.text)
      return nextLast.text === '' && nextLast.html.slice(0, 6) === prevLast.html.slice(0, 6)
    }

    let drop = -1
    if (expectedDrop >= 1 && matchesAt(expectedDrop)) {
      drop = expectedDrop
    } else {
      const anchor = Math.max(1, Math.min(prevLen - 1, expectedDrop || 1))
      for (let dist = 0; dist < prevLen; dist++) {
        if (matchesAt(anchor + dist)) {
          drop = anchor + dist
          break
        }
        if (dist > 0 && matchesAt(anchor - dist)) {
          drop = anchor - dist
          break
        }
      }
    }
    if (drop < 0) {
      previousText = ''
      reveals = []
      return
    }
    const droppedChars = prevContent[drop]?.offset ?? 0
    const prevFull = previousText ?? previousBlocks.map((b) => b.text).join('')
    previousText = prevFull.slice(droppedChars)
    const shifted: Reveal[] = []
    for (const reveal of reveals) {
      if (reveal.end <= droppedChars) continue
      shifted.push({
        ...reveal,
        start: Math.max(0, reveal.start - droppedChars),
        end: reveal.end - droppedChars,
      })
    }
    reveals = shifted
  }

  /** md-editor's `sanitize` hook: one sanitizing parse serves both safety and the fade. */
  const renderHtml = (html: string) => {
    const now = performance.now()
    // Text appearing where there was none (first content only), or catching up: it may be several lines (lineIn).
    if (
      changed &&
      (options.catchUp?.() ||
        (!hadContent && !previousText && !previousHtml.replace(/<[^>]*>/g, '').trim()))
    )
      appearing = true
    const animate = changed && !reducedMotion()
    remeasure ||= changed
    changed = false
    if (remeasure || appearing) syncObservers()
    reveals = reducedMotion()
      ? []
      : reveals.filter(
          (reveal) => reveal.born === undefined || now - reveal.born < STREAM_REVEAL_DURATION
        )
    // Re-renders of a growing document re-sanitize only the blocks they touched;
    // history and settled renders sanitize once.
    if (options.live.value || animate || reveals.length)
      sanitizeStreaming ??= createStreamingSanitizer(plainText, options.sanitize)
    else sanitizeStreaming = undefined
    const blocks = sanitizeStreaming?.(html)
    const shift = tailShiftMode
    const droppedBlocks = pendingDroppedBlocks
    tailShiftMode = 'none'
    pendingDroppedBlocks = 0
    // Nothing fading: skip the text walk entirely.
    if (!blocks || (!animate && !reveals.length)) {
      previousHtml = blocks
        ? blocks.map((block) => block.html).join('')
        : sanitizeMarkdownHtml(html, options.sanitize)
      previousBlocks = blocks ? [...blocks] : []
      if (previousHtml.replace(/<[^>]*>/g, '').trim()) hadContent = true
      previousText = undefined
      holdFade(now)
      return previousHtml
    }
    const text = blocks.map((block) => block.text).join('')
    if (text.trim()) hadContent = true
    if (shift === 'settled') {
      dropSettledPrefix(blocks, droppedBlocks)
    } else if (shift === 'reset') {
      // Unsplit fallback expanded the preview back to the full document: snap without re-fading.
      previousText = text
      reveals = []
    }
    if (animate && shift !== 'reset') {
      const previous =
        previousText ??
        (() => {
          const last = document.createElement('template')
          last.innerHTML = previousHtml
          return plainText(last.content)
        })()
      track(previous, text, now)
    }
    previousText = text
    previousBlocks = [...blocks]
    // Only blocks under a fade are parsed again; the rest reuse their sanitized HTML.
    let offset = 0
    const parts = blocks.map((block) => {
      const start = offset
      offset += block.text.length
      if (!reveals.some((reveal) => reveal.start < offset && reveal.end > start)) return block.html
      // A template keeps whitespace-only blocks, which a document parse would drop.
      const template = document.createElement('template')
      template.innerHTML = block.html
      wrap(fadeableText(template.content), now, start)
      return template.innerHTML
    })
    holdFade(now)
    if (reveals.some((reveal) => reveal.born !== undefined)) animateFades()
    // The tracked text excludes the fade spans, so the wrapped HTML needs no copy.
    previousHtml = parts.join('')
    return previousHtml
  }

  onScopeDispose(() => {
    clearTimeout(fadeTimer)
    if (fadeFrame !== undefined) cancelAnimationFrame(fadeFrame)
    clearLineMask()
    disconnectObservers()
  })
  return { pending, positioned, renderHtml, unreached, headFading, syncTailBoundary }
}
