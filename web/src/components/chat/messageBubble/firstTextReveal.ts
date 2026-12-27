import type { Lengths } from '@/shared/motion/springAnimate'

const ATOMIC = 'tr, img, svg, math, .katex, .MathJax, .md-editor-code-head, video, iframe'
const OUTSET = 9999
const HIDDEN_TEXT = 'first-text-pending'
let pendingText: Highlight | undefined
const supportsHighlight = () =>
  typeof CSS !== 'undefined' && !!CSS.highlights && typeof Highlight === 'function'

const segmenter =
  typeof Intl.Segmenter === 'function'
    ? new Intl.Segmenter(undefined, { granularity: 'grapheme' })
    : undefined
// CJK can reveal one grapheme at a time. Other connected letters stay in words,
// so a grapheme boundary never becomes a cut through an fi/ffi or script ligature.
const CJK = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u
const WORD = /[\p{L}\p{N}\p{M}]/u
const joinsWord = (text: string) => !CJK.test(text) && WORD.test(text)

/** A short-lived hold for the loader's first text, not a new streaming policy. */
export interface FirstTextReveal {
  measure(shape: Lengths): void
  /** Later stream updates may reflow this prefix, but cannot extend the hold. */
  seal(): void
  /** Undefined when all measured text fits; otherwise the content's hold clip. */
  clip(shape: Lengths): string | undefined
  /** Release registered ranges when their motion owner stops or unmounts. */
  dispose(): void
}

export function createFirstTextReveal(bubble: HTMLElement, content: HTMLElement): FirstTextReveal {
  type Line = { top: number; bottom: number; right: number }
  let lines: Line[] = []
  type Point = { node: Text; offset: number }
  let firstLinePrefix: { right: number; end: Point }[] = []
  let hiddenRange: Range | undefined
  const clearHighlight = () => {
    content.removeAttribute('data-first-text-pending')
    if (!hiddenRange) return
    pendingText?.delete(hiddenRange)
    hiddenRange = undefined
    if (pendingText?.size === 0) {
      CSS.highlights.delete(HIDDEN_TEXT)
      pendingText = undefined
    }
  }
  const hideAfter = (point: Point) => {
    if (!hiddenRange) {
      hiddenRange = document.createRange()
      hiddenRange.selectNodeContents(content)
      pendingText ??= new Highlight()
      pendingText.add(hiddenRange)
      CSS.highlights.set(HIDDEN_TEXT, pendingText)
    }
    hiddenRange.setStart(point.node, point.offset)
    content.setAttribute('data-first-text-pending', '')
  }
  let shown = 0
  let completed = false
  let limit: number | undefined
  let measured = 0
  let left = 0
  let top = 0
  let borderRight = 0
  let borderBottom = 0
  const range = document.createRange()
  // A sealed UTF-16 position may now sit inside a longer word/emoji. Extend only
  // that boundary unit in its current inline block, never the following content.
  const sealedExtension = (node: Text, count: number) => {
    if (!segmenter || !count) return 0
    const block =
      node.parentElement?.closest('p, h1, h2, h3, h4, h5, h6, li, pre, td, th') ?? content
    const walker = document.createTreeWalker(
      block,
      NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
      (item) => {
        if (!(item instanceof Element)) return NodeFilter.FILTER_ACCEPT
        // Hard breaks and atomic boxes end the inline word on either side.
        if (item.matches(ATOMIC + ', br')) {
          text += '\n'
          return NodeFilter.FILTER_REJECT
        }
        return NodeFilter.FILTER_SKIP
      }
    )
    let text = ''
    let boundary = count
    while (walker.nextNode()) {
      if (walker.currentNode === node) boundary += text.length
      text += (walker.currentNode as Text).data
    }
    const segments = segmenter.segment(text)
    const last = segments.containing(boundary - 1)
    if (!last) return 0
    let end = last.index + last.segment.length
    if (joinsWord(last.segment)) {
      let next = segments.containing(end)
      while (next && joinsWord(next.segment)) {
        end = next.index + next.segment.length
        next = segments.containing(end)
      }
    }
    return end - boundary
  }
  return {
    dispose() {
      clearHighlight()
      completed = true
      firstLinePrefix = []
      lines = []
      range.setStart(document, 0)
      range.collapse(true)
    },
    seal() {
      limit ??= measured
    },
    // Read only when rendered Markdown changes, while the shell is at its natural
    // destination. The animation callback only compares these cached rectangles.
    measure(shape) {
      if (completed) return
      const box = bubble.getBoundingClientRect()
      const body = content.getBoundingClientRect()
      const scale = (shape.width ? box.width / shape.width : 1) || 1
      const style = getComputedStyle(bubble)
      left = (body.left - box.left) / scale
      top = (body.top - box.top) / scale - (shape.paddingTop ?? 0)
      borderRight = parseFloat(style.borderRightWidth) || 0
      borderBottom = parseFloat(style.borderBottomWidth) || 0
      const rectangles: DOMRect[] = []
      const textRuns: { node: Text; count: number; rects: DOMRect[] }[] = []
      const atoms: DOMRect[] = []
      let remaining = limit ?? Infinity
      let boundaryExtended = false
      let countMeasured = 0
      const walker = document.createTreeWalker(
        content,
        NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
        (node) => {
          if (node instanceof Element) {
            // The cursor follows the visible suffix; it is not a content box.
            if (node.matches('.stream-cursor')) return NodeFilter.FILTER_REJECT
            // Empty decorated boxes have no text for Highlight to hide. Measure
            // them as a whole unit, just like images and code headers.
            if (!node.matches(ATOMIC) && node.textContent?.trim()) return NodeFilter.FILTER_SKIP
            if (remaining > 0) {
              const rect = node.getBoundingClientRect()
              rectangles.push(rect)
              atoms.push(rect)
              const count = Math.min(remaining, node.textContent?.length || 1)
              remaining -= count
              countMeasured += count
            }
            return NodeFilter.FILTER_REJECT
          }
          return node.textContent ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP
        }
      )
      while (remaining > 0 && walker.nextNode()) {
        const text = walker.currentNode as Text
        if (limit !== undefined && !boundaryExtended && remaining <= text.length) {
          remaining += sealedExtension(text, remaining)
          boundaryExtended = true
        }
        const count = Math.min(remaining, text.length)
        range.setStart(text, 0)
        range.setEnd(text, count)
        remaining -= count
        countMeasured += count
        if (typeof range.getClientRects === 'function') {
          const rects = [...range.getClientRects()]
          rectangles.push(...rects)
          textRuns.push({ node: text, count, rects })
        }
      }
      const fragments = rectangles
        .filter((rect) => rect.height && rect.width)
        .map((rect) => ({
          top: (rect.top - body.top) / scale,
          bottom: (rect.bottom - body.top) / scale,
          // Code/table content can scroll horizontally inside its own viewport.
          // Its offscreen text must not hold the first batch forever.
          right: Math.min(rect.right - body.left, body.width) / scale,
        }))
        .sort((a, b) => a.top - b.top)
      // MdPreview can replace its body in separate DOM commits. Keep the prior
      // hold until the new text has measurable rectangles; an empty intermediate
      // commit is not evidence that the first batch has finished revealing.
      if (!fragments.length) return
      measured = countMeasured
      lines = []
      firstLinePrefix = []
      clearHighlight()
      for (const fragment of fragments) {
        const previous = lines.at(-1)
        // Inline bold/link fragments belong to the same rendered line. Atomic
        // Markdown boxes must also remain whole instead of opening mid-glyph.
        if (previous && fragment.top < previous.bottom - 0.5) {
          previous.bottom = Math.max(previous.bottom, fragment.bottom)
          previous.right = Math.max(previous.right, fragment.right)
        } else lines.push({ ...fragment })
      }
      const first = lines[0]
      if (!first) return
      const onFirstLine = (rect: DOMRect) =>
        rect.height &&
        (rect.top - body.top) / scale < first.bottom &&
        (rect.bottom - body.top) / scale > first.top
      if (!segmenter || !supportsHighlight() || shown > 0 || atoms.some(onFirstLine)) return
      const runs = textRuns.filter(({ rects }) => rects.some(onFirstLine))
      // Highlights hide glyphs, not decorated boxes. Keep code, markers and
      // custom backgrounds/borders on the existing whole-line path.
      const checked = new Set<Element>()
      const plainRun = (node: Text) => {
        for (
          let parent = node.parentElement;
          parent && parent !== content;
          parent = parent.parentElement
        ) {
          if (checked.has(parent)) break
          checked.add(parent)
          if (!/^(DIV|P|H[1-6]|SPAN|STRONG|B|EM|I|A)$/.test(parent.tagName)) return false
          const style = getComputedStyle(parent)
          if (
            style.direction === 'rtl' ||
            (style.backgroundColor &&
              !/^(transparent|rgba\(0, 0, 0, 0\))$/.test(style.backgroundColor)) ||
            (style.backgroundImage && style.backgroundImage !== 'none') ||
            [
              style.borderTopWidth,
              style.borderRightWidth,
              style.borderBottomWidth,
              style.borderLeftWidth,
            ].some((value) => parseFloat(value) > 0) ||
            (style.boxShadow && style.boxShadow !== 'none') ||
            (style.textShadow && style.textShadow !== 'none')
          )
            return false
        }
        return true
      }
      if (!runs.length || runs.some(({ node }) => !plainRun(node))) return
      // A text node may contain an entire answer. Find its first-line end with
      // logarithmic Range probes; only that line is segmented into graphemes.
      const firstLineCount = ({ node, count, rects }: (typeof runs)[number]) => {
        if (
          rects.every(
            (rect) => !rect.height || (rect.bottom - body.top) / scale <= first.bottom + 0.5
          )
        )
          return count
        let low = 0
        let high = count
        while (low < high) {
          const end = Math.ceil((low + high) / 2)
          range.setStart(node, 0)
          range.setEnd(node, end)
          const fits = [...range.getClientRects()].every(
            (rect) => !rect.height || (rect.bottom - body.top) / scale <= first.bottom + 0.5
          )
          if (fits) low = end
          else high = end - 1
        }
        return low
      }
      const parts = runs
        .map((run) => ({ node: run.node, count: firstLineCount(run) }))
        .filter(({ count }) => count)
      const text = parts.map(({ node, count }) => node.data.slice(0, count)).join('')
      if (!text) return
      const lastPart = parts.at(-1)
      if (!lastPart) return
      const point = (offset: number) => {
        for (const part of parts) {
          if (offset <= part.count) return { node: part.node, offset }
          offset -= part.count
        }
        return { node: lastPart.node, offset: lastPart.count }
      }
      const segments = [...segmenter.segment(text)]
      let previousLeft = -Infinity
      let previousRight = -Infinity
      for (let i = 0; i < segments.length; i++) {
        const segment = segments[i]
        if (!segment) continue
        const start = point(segment.index)
        const end = point(segment.index + segment.segment.length)
        range.setStart(start.node, start.offset)
        range.setEnd(end.node, end.offset)
        const rects = [...range.getClientRects()].filter((rect) => rect.height && rect.width)
        if (!rects.length) continue
        const glyphLeft = Math.min(...rects.map((rect) => (rect.left - body.left) / scale))
        const glyphRight = Math.max(...rects.map((rect) => (rect.right - body.left) / scale))
        // Rounded glyph boxes may overlap by a pixel. Native highlights hide by
        // text range, so only reversed visual order needs whole-line fallback.
        if (
          glyphLeft < previousLeft - 0.5 ||
          glyphRight < previousRight - 0.5 ||
          rects.some((rect) => (rect.bottom - body.top) / scale > first.bottom + 0.5)
        ) {
          firstLinePrefix = []
          return
        }
        previousLeft = glyphLeft
        previousRight = glyphRight
        const next = segments[i + 1]
        if (next && joinsWord(segment.segment) && joinsWord(next.segment)) continue
        firstLinePrefix.push({ right: Math.min(glyphRight, body.width / scale), end })
      }
      // Install the initial mask in the same task as the layout measurement.
      // The caller's immediate clip() advances it to the first safe boundary.
      if (firstLinePrefix.length) hideAfter(point(0))
    },
    clip(shape) {
      const first = lines[0]
      if (completed || !first || shape.width === undefined || shape.height === undefined)
        return undefined
      const right = shape.width - left - (shape.paddingRight ?? 0) - borderRight
      const bottom =
        shape.height - top - (shape.paddingTop ?? 0) - (shape.paddingBottom ?? 0) - borderBottom
      if (!shown && first.bottom <= bottom + 0.5 && first.right > right + 0.5) {
        const prefix = firstLinePrefix.findLast((value) => value.right <= right + 0.5)
        if (prefix) {
          hideAfter(prefix.end)
          return (
            'inset(' +
            -OUTSET +
            'px ' +
            -OUTSET +
            'px calc(100% - ' +
            // The hidden suffix already masks later text. Leave the interline
            // gap for antialiased ink instead of cutting at its font box edge.
            (lines[1]?.top ?? OUTSET) +
            'px) ' +
            -OUTSET +
            'px)'
          )
        }
      }
      clearHighlight()
      let pending = false
      for (const [index, line] of lines.entries()) {
        if (line.bottom <= shown) continue
        if (line.right > right + 0.5 || line.bottom > bottom + 0.5) {
          pending = true
          break
        }
        // Preserve the interline gap when a full line replaces its prefix.
        const next = lines[index + 1]
        shown = next?.top ?? line.bottom
      }
      if (!pending) completed = true
      // A Markdown reparse must not take already visible content away. This hold
      // applies only to the initially unrevealed part, then releases permanently.
      return pending
        ? `inset(${-OUTSET}px ${-OUTSET}px calc(100% - ${shown}px) ${-OUTSET}px)`
        : undefined
    },
  }
}
