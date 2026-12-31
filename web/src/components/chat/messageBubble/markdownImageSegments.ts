import MarkdownIt from 'markdown-it'
import image from 'markdown-it/lib/rules_inline/image.mjs'
import link from 'markdown-it/lib/rules_inline/link.mjs'
import type Token from 'markdown-it/lib/token.mjs'
import { t } from '@/shared/i18n'
import { mayHoldDeliverableUri, parseDeliverableUri } from '@/shared/uri/deliverableUri'

export interface MarkdownSegmentImage {
  /** The canonical attachment:/, space:/, or environment file path reference. */
  ref: string
  alt: string
}

export interface MarkdownSegmentFile {
  /** The canonical attachment:/, space:/, or environment file path reference. */
  ref: string
  label: string
  spacePath?: string
  envPath?: string
}

export type MarkdownSegment =
  | { kind: 'text'; key: string; markdown: string }
  | { kind: 'images'; key: string; images: MarkdownSegmentImage[] }
  | { kind: 'files'; key: string; files: MarkdownSegmentFile[] }

export interface MarkdownImageSplit {
  segments: MarkdownSegment[]
  /** Inline image references left inside the text: in quotes, lists, tables, or spans. */
  textRefs: string[]
  /** Inline file-link references left inside prose, quotes, lists, or tables. */
  textFileRefs: string[]
}

// Raw HTML stays text here: an <img> the model writes is not a picture of the reply's own.
const md = new MarkdownIt('default', { html: false, linkify: false })
// Images and links keep where their syntax starts and ends in the inline source they were read from.
md.inline.ruler.at('image', (state, silent) => {
  const start = state.pos
  if (!image(state, silent)) return false
  const token = silent ? undefined : state.tokens.at(-1)
  if (token) token.meta = { start, end: state.pos }
  return true
})
md.inline.ruler.at('link', (state, silent) => {
  const start = state.pos
  const before = state.tokens.length
  if (!link(state, silent)) return false
  if (!silent) {
    const open = state.tokens[before]
    if (open?.type === 'link_open') open.meta = { start, end: state.pos }
  }
  return true
})

type Cut =
  | {
      kind: 'images'
      start: number
      end: number
      images: MarkdownSegmentImage[]
      inside: boolean
    }
  | {
      kind: 'files'
      start: number
      end: number
      files: MarkdownSegmentFile[]
      inside: boolean
    }

const textOnly = (markdown: string): MarkdownSegment[] => [{ kind: 'text', key: 't-0', markdown }]

const deliverableOfSrc = (token: Token) => parseDeliverableUri(token.attrGet('src') ?? undefined)
const deliverableOfHref = (token: Token) => parseDeliverableUri(token.attrGet('href') ?? undefined)

interface InlineTokenLine {
  tokens: Token[]
  startDepth: number
}

function splitInlineTokenLines(children: readonly Token[]): InlineTokenLine[] {
  const lines: InlineTokenLine[] = []
  let current: Token[] = []
  let spanDepth = 0
  let startDepth = 0
  for (const child of children) {
    if (child.type === 'softbreak' || child.type === 'hardbreak') {
      lines.push({ tokens: current, startDepth })
      current = []
      startDepth = spanDepth
      continue
    }
    current.push(child)
    spanDepth += child.nesting
  }
  lines.push({ tokens: current, startDepth })
  return lines
}

function extractStandaloneFileLinks(
  children: readonly Token[]
): Array<{ file: MarkdownSegmentFile; start: number; end: number }> | null {
  const items: Array<{ file: MarkdownSegmentFile; start: number; end: number }> = []
  let i = 0
  while (i < children.length) {
    const child = children[i]
    if (!child) break
    if (
      child.type === 'softbreak' ||
      child.type === 'hardbreak' ||
      (child.type === 'text' && !child.content.trim())
    ) {
      i++
      continue
    }
    if (child.type !== 'link_open') return null
    const deliverable = deliverableOfHref(child)
    const span = child.meta as { start: number; end: number } | null
    if (!deliverable || !span) return null
    let depth = 1
    const labelParts: string[] = []
    i++
    while (i < children.length && depth > 0) {
      const inner = children[i]
      if (!inner) break
      if (inner.type === 'link_open') depth++
      else if (inner.type === 'link_close') depth--
      else if (inner.type === 'text' || inner.type === 'code_inline') labelParts.push(inner.content)
      else if (inner.type === 'image') return null
      i++
    }
    if (depth !== 0) return null
    const rawLabel = labelParts.join('').trim()
    const fallbackName =
      deliverable.kind === 'space' || deliverable.kind === 'env'
        ? deliverable.name
        : t('session.image.fileFallback')
    items.push({
      file: {
        ref: deliverable.canonical,
        label: rawLabel || fallbackName,
        ...(deliverable.kind === 'space' ? { spacePath: deliverable.path } : {}),
        ...(deliverable.kind === 'env' ? { envPath: deliverable.path } : {}),
      },
      start: span.start,
      end: span.end,
    })
  }
  return items.length > 0 ? items : null
}

/**
 * A reply split at its top-level deliverables:
 * - Top-level `![alt](...)` deliverables (`attachment:/`, `space:/`, or valid environment paths)
 *   outside inline spans become independent image segments (`kind: 'images'`).
 * - Top-level paragraphs or single-newline standalone lines consisting solely of deliverable
 *   links (`[label](...)`) outside inline spans become independent file card segments (`kind: 'files'`).
 * - Everything else keeps its Markdown intact: prose sentences with inline links, code blocks,
 *   inline code, quotes, lists, and tables never split; their deliverable URIs stay in `textRefs`
 *   / `textFileRefs`.
 */
export function splitMarkdownImages(markdown: string): MarkdownImageSplit {
  if (!mayHoldDeliverableUri(markdown))
    return { segments: textOnly(markdown), textRefs: [], textFileRefs: [] }
  // Positions are in the source as markdown-it reads it.
  const source = markdown.replace(/\r\n?/g, '\n').replace(/\0/g, '\uFFFD')
  const env: { references?: Record<string, unknown> } = {}
  const tokens = md.parse(source, env)
  const lineStarts = [0]
  for (let i = source.indexOf('\n'); i >= 0; i = source.indexOf('\n', i + 1)) lineStarts.push(i + 1)
  const covered = new Set<number>()
  const cuts: Cut[] = []
  const textRefs = new Set<string>()
  const textFileRefs = new Set<string>()
  tokens.forEach((token, index) => {
    if (token.level === 0 && token.map)
      for (let line = token.map[0]; line < token.map[1]; line++) covered.add(line)
    if (token.type !== 'inline') return
    const paragraph = tokens[index - 1]
    const top = paragraph?.type === 'paragraph_open' && paragraph.level === 0
    const lineStart = top && paragraph.map ? lineStarts[paragraph.map[0]] : undefined
    const at = lineStart === undefined ? -1 : source.indexOf(token.content, lineStart)
    const children = token.children ?? []

    for (const inlineLine of splitInlineTokenLines(children)) {
      if (top && at >= 0 && inlineLine.startDepth === 0) {
        const standaloneFiles = extractStandaloneFileLinks(inlineLine.tokens)
        if (standaloneFiles) {
          const first = standaloneFiles[0]
          const last = standaloneFiles.at(-1)
          if (first && last) {
            cuts.push({
              kind: 'files',
              start: at + first.start,
              end: at + last.end,
              files: standaloneFiles.map((item) => item.file),
              inside: last.end < token.content.length,
            })
            continue
          }
        }
      }

      // Inside a span (a link, emphasis, a strikethrough) a cut would part the span's ends.
      let spanDepth = inlineLine.startDepth
      for (const child of inlineLine.tokens) {
        spanDepth += child.nesting
        if (child.type === 'link_open') {
          const linkRef = deliverableOfHref(child)
          if (linkRef) textFileRefs.add(linkRef.canonical)
          continue
        }
        const deliverable = child.type === 'image' ? deliverableOfSrc(child) : undefined
        if (!deliverable) continue
        const span = child.meta as { start: number; end: number } | null
        if (at < 0 || spanDepth > 0 || !span) {
          textRefs.add(deliverable.canonical)
          continue
        }
        const images = [{ ref: deliverable.canonical, alt: child.content }]
        const inside = span.end < token.content.length
        cuts.push({ kind: 'images', start: at + span.start, end: at + span.end, images, inside })
      }
    }
  })
  if (!cuts.length)
    return {
      segments: textOnly(markdown),
      textRefs: [...textRefs],
      textFileRefs: [...textFileRefs],
    }

  // Neighbouring cuts of the same kind with only space between them coalesce into one pile.
  const piles: Cut[] = []
  for (const cut of cuts) {
    const last = piles.at(-1)
    if (last && last.kind === cut.kind && !source.slice(last.end, cut.start).trim()) {
      if (last.kind === 'images' && cut.kind === 'images') {
        piles[piles.length - 1] = {
          ...cut,
          start: last.start,
          images: [...last.images, ...cut.images],
        }
      } else if (last.kind === 'files' && cut.kind === 'files') {
        piles[piles.length - 1] = {
          ...cut,
          start: last.start,
          files: [...last.files, ...cut.files],
        }
      }
    } else {
      piles.push(cut)
    }
  }

  // Lines outside every block are blank or reference definitions. The text is read with
  // them blanked out (same length, so positions hold) and each part gets them back.
  const lines = source.split('\n')
  const defined = (text: string, line: number) =>
    !!env.references && !covered.has(line) && !!text.trim()
  const definitions = lines.filter(defined).join('\n')
  const text = lines
    .map((line, at) => (defined(line, at) ? ' '.repeat(line.length) : line))
    .join('\n')
  const segments: MarkdownSegment[] = []
  const pushText = (part: string) => {
    if (!part.trim()) return
    // Ahead of the text: a fence still open at its end would take them in as code.
    const markdown = definitions ? `${definitions}\n\n${part}` : part
    segments.push({ kind: 'text', key: `t-${segments.length}`, markdown })
  }
  let from = 0
  let inside = false
  for (const pile of piles) {
    pushText(textAfter(text.slice(from, pile.start), inside).trimEnd())
    if (pile.kind === 'images') {
      // A picture shown twice in a row is one picture.
      const images = pile.images.filter(
        (img, index) => pile.images.findIndex((other) => other.ref === img.ref) === index
      )
      segments.push({ kind: 'images', key: `i-${segments.length}`, images })
    } else {
      const files = pile.files.filter(
        (file, index) => pile.files.findIndex((other) => other.ref === file.ref) === index
      )
      segments.push({ kind: 'files', key: `f-${segments.length}`, files })
    }
    from = pile.end
    inside = pile.inside
  }
  pushText(textAfter(text.slice(from), inside).trimEnd())
  return { segments, textRefs: [...textRefs], textFileRefs: [...textFileRefs] }
}

/**
 * Text that follows a picture or file card: the rest of its paragraph starts at its first word
 * (an indent there would read as code); after the paragraph, its blank lines go.
 */
function textAfter(text: string, inside: boolean) {
  return inside ? text.replace(/^\s+/, '') : text.replace(/^(?:[ \t]*\n)+/, '')
}

// Share the latest split between the row, the card's spacing and share preview.
// During streaming the bubble can still be revealing a prefix of the message.
const byMessage = new WeakMap<object, { markdown: string; split: MarkdownImageSplit }>()
export function messageMarkdownImages(message: object, markdown: string): MarkdownImageSplit {
  const current = byMessage.get(message)
  if (current && current.markdown === markdown) return current.split
  const split = splitMarkdownImages(markdown)
  byMessage.set(message, { markdown, split })
  return split
}
