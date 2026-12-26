import MarkdownIt from 'markdown-it'
import type Token from 'markdown-it/lib/token.mjs'
import { mayHoldAttachmentUri } from '@/shared/uri/resourceUri'

export interface FrozenMarkdownBlock {
  /** Monotonic stable key for Vue rendering (`b-0`, `b-1`, ...). */
  readonly key: string
  /** Self-contained markdown for this settled chunk. */
  readonly markdown: string
  /** Exclusive end offset inside the normalized (`\n`) document string. */
  readonly endOffset: number
  /** Number of top-level markdown blocks contained in this settled chunk. */
  readonly blockCount: number
  /** Cached check for whether this chunk contains an `attachment:/` URI. */
  readonly hasAttachment: boolean
}

export interface MarkdownBlockSplit {
  readonly settled: readonly FrozenMarkdownBlock[]
  readonly tail: string
  readonly settledCount: number
  /** Exclusive end offset of the committed prefix in normalized source (0 when unsplit). */
  readonly settledLength: number
  /** Cumulative number of top-level markdown blocks across all settled chunks. */
  readonly settledBlockCount: number
}

export interface SplitMarkdownBlocksOptions {
  /** Minimum character size before coalesced prose blocks freeze as one chunk. */
  readonly chunkTargetChars?: number
  /** When true, keep the current committed prefix pinned without settling new chunks. */
  readonly holdFreeze?: boolean
}

export const DEFAULT_CHUNK_TARGET_CHARS = 700

// Conservative CommonMark parser used only to find provably closed top-level block boundaries.
const md = new MarkdownIt('default', { html: true, linkify: false })

const FENCE_OPEN = /^[ ]{0,3}(`{3,}|~{3,})(.*)$/
const FENCE_CLOSE = /^[ ]{0,3}(`{3,}|~{3,})[ \t]*$/
const ADMONITION_OPEN = /^[ ]{0,3}!!!(?!!)(?:\s|$)/
const ADMONITION_CLOSE = /^[ ]{0,3}!!!+[ \t]*$/
const STANDALONE_DOLLAR_MATH = /^[ ]{0,3}\$\$[ \t]*$/
const STANDALONE_BRACKET_MATH_OPEN = /^[ ]{0,3}\\\[[ \t]*$/
const STANDALONE_BRACKET_MATH_CLOSE = /^[ ]{0,3}\\\][ \t]*$/
const REF_DEF_CANDIDATE = /^(?:[ \t]*>[ \t]*)*[ ]{0,3}\[(?:[^\]\\]|\\.)+\]:/m
const HTML_COMMENT_STRIP = /<!--[\s\S]*?-->/g

// Multi-line non-void block HTML containers whose closing tag may appear after blank lines.
const CONTAINER_TAGS = [
  'article',
  'aside',
  'blockquote',
  'details',
  'div',
  'dl',
  'fieldset',
  'figure',
  'footer',
  'form',
  'header',
  'main',
  'nav',
  'ol',
  'pre',
  'script',
  'section',
  'style',
  'table',
  'textarea',
  'ul',
] as const
const TAG_TOKEN = new RegExp(`<!--|-->|<(\\/?)(${CONTAINER_TAGS.join('|')})(?=[\\s>/]|$)`, 'gi')

interface TopBlock {
  readonly startLine: number
  readonly endLine: number
  readonly kind: string
  readonly heavy: boolean
}

function collectCodeLines(tokens: readonly Token[]): Set<number> {
  const codeLines = new Set<number>()
  for (const token of tokens) {
    if ((token.type === 'code_block' || token.type === 'fence') && token.map) {
      for (let line = token.map[0]; line < token.map[1]; line++) {
        codeLines.add(line)
      }
    }
  }
  return codeLines
}

/**
 * Returns `neutralBefore[line]`: true iff no multi-line fence, display math block,
 * admonition, HTML comment, or multi-line HTML container is open before `line`.
 */
function scanNeutrality(lines: readonly string[], codeLines: ReadonlySet<number>): boolean[] {
  const neutralBefore: boolean[] = new Array(lines.length + 1)
  let fenceChar: '`' | '~' | null = null
  let fenceLen = 0
  let inDollarMath = false
  let inBracketMath = false
  let inAdmonition = false
  let inHtmlComment = false
  const tagDepth: Record<string, number> = Object.fromEntries(CONTAINER_TAGS.map((t) => [t, 0]))
  let totalTagDepth = 0

  const isNeutral = () =>
    fenceChar === null &&
    !inDollarMath &&
    !inBracketMath &&
    !inAdmonition &&
    !inHtmlComment &&
    totalTagDepth === 0

  for (let i = 0; i < lines.length; i++) {
    neutralBefore[i] = isNeutral()
    const line = lines[i] ?? ''

    if (fenceChar !== null) {
      const close = FENCE_CLOSE.exec(line)
      const closeMarker = close?.[1]
      if (closeMarker && closeMarker[0] === fenceChar && closeMarker.length >= fenceLen) {
        fenceChar = null
        fenceLen = 0
      }
      continue
    }

    if (inDollarMath) {
      if (STANDALONE_DOLLAR_MATH.test(line)) inDollarMath = false
      continue
    }

    if (inBracketMath) {
      if (STANDALONE_BRACKET_MATH_CLOSE.test(line)) inBracketMath = false
      continue
    }

    // Parser-identified indented/fenced code blocks cannot open HTML containers or math.
    if (codeLines.has(i)) {
      const fence = FENCE_OPEN.exec(line)
      const marker = fence?.[1]
      if (fence && marker) {
        const info = fence[2] ?? ''
        if (marker[0] === '~' || !info.includes('`')) {
          fenceChar = marker[0] as '`' | '~'
          fenceLen = marker.length
        }
      }
      continue
    }

    if (!inHtmlComment && totalTagDepth === 0) {
      const fence = FENCE_OPEN.exec(line)
      const marker = fence?.[1]
      if (fence && marker) {
        const info = fence[2] ?? ''
        // CommonMark forbids backticks in backtick-fence info strings.
        if (marker[0] === '~' || !info.includes('`')) {
          fenceChar = marker[0] as '`' | '~'
          fenceLen = marker.length
          continue
        }
      }

      if (STANDALONE_DOLLAR_MATH.test(line)) {
        inDollarMath = true
        continue
      }

      if (STANDALONE_BRACKET_MATH_OPEN.test(line)) {
        inBracketMath = true
        continue
      }

      if (inAdmonition) {
        if (ADMONITION_CLOSE.test(line)) inAdmonition = false
        continue
      }
      if (ADMONITION_OPEN.test(line)) {
        inAdmonition = true
        continue
      }
    }

    // Track HTML comments and multi-line HTML container tag depth outside fences/math/code.
    // Strip inline code spans first so prose mentioning `<div>` or `<details>` never opens a tag.
    const htmlScanLine = inHtmlComment ? line : line.replace(/(`+)[^`]*\1/g, '')
    TAG_TOKEN.lastIndex = 0
    for (let match = TAG_TOKEN.exec(htmlScanLine); match; match = TAG_TOKEN.exec(htmlScanLine)) {
      const token = match[0]
      if (token === '<!--') {
        inHtmlComment = true
      } else if (token === '-->') {
        inHtmlComment = false
      } else if (!inHtmlComment) {
        const closing = match[1] === '/'
        const rawTag = match[2]
        if (!rawTag) continue
        const tag = rawTag.toLowerCase()
        const depth = tagDepth[tag] ?? 0
        if (closing) {
          if (depth > 0) {
            tagDepth[tag] = depth - 1
            totalTagDepth--
          }
        } else {
          // Ignore self-closing tags on the same line (e.g., `<div />`).
          const gt = htmlScanLine.indexOf('>', match.index + token.length)
          if (gt > 0 && htmlScanLine[gt - 1] === '/') continue
          tagDepth[tag] = depth + 1
          totalTagDepth++
        }
      }
    }
  }

  neutralBefore[lines.length] = isNeutral()
  return neutralBefore
}

function collectTopBlocks(tokens: readonly Token[]): TopBlock[] {
  const blocks: TopBlock[] = []
  for (const token of tokens) {
    if (token.level !== 0 || !token.map) continue
    if (token.nesting < 0) continue
    const [startLine, endLine] = token.map
    if (blocks.at(-1)?.startLine === startLine) continue
    const isFence = token.type === 'fence'
    const isTable = token.type === 'table_open'
    const isCode = token.type === 'code_block'
    blocks.push({
      startLine,
      endLine,
      kind: token.type,
      heavy: isFence || isTable || isCode,
    })
  }
  return blocks
}

function isHeavySource(blockText: string, block: TopBlock): boolean {
  if (block.heavy) return true
  const trimmed = blockText.trim()
  if (trimmed.startsWith('$$') || trimmed.startsWith('\\[') || trimmed.startsWith('!!!')) {
    return true
  }
  return false
}

function hasVisibleTail(tail: string): boolean {
  return tail.replace(HTML_COMMENT_STRIP, '').trim().length > 0
}

function computeLineOffsets(source: string): number[] {
  const offsets = [0]
  for (let i = source.indexOf('\n'); i >= 0; i = source.indexOf('\n', i + 1)) {
    offsets.push(i + 1)
  }
  return offsets
}

function hasBlankLineBefore(lines: readonly string[], nextStart: number): boolean {
  return nextStart > 0 && lines[nextStart - 1]?.trim() === ''
}

// Block kinds we never split right after when followed by the same container kind.
const UNSPLITTABLE_PREV_KINDS = new Set([
  'html_block',
  'bullet_list_open',
  'ordered_list_open',
  'blockquote_open',
  'code_block',
])

/**
 * Stateful incremental markdown block splitter with an O(tail) append-only prefix cache.
 *
 * Settled chunks are immutable once committed while streaming appends to the same prefix.
 * If a document-global construct appears later (such as reference-style link definitions
 * `[id]: url` at the bottom of a reply), or the input rewrites non-monotonically, the
 * splitter safely invalidates its cache and falls back to a single active tail.
 */
export function createMarkdownBlockSplitter(defaultTargetChars = DEFAULT_CHUNK_TARGET_CHARS) {
  let committed: FrozenMarkdownBlock[] = []
  let committedEnd = 0
  let committedBlocks = 0
  let committedPrefix = ''
  let fallbackActive = false
  let lastRaw = ''
  let lastNormalized = ''
  let lastSource = ''
  let lastResult: MarkdownBlockSplit = {
    settled: committed,
    tail: '',
    settledCount: 0,
    settledLength: 0,
    settledBlockCount: 0,
  }

  const reset = () => {
    committed = []
    committedEnd = 0
    committedBlocks = 0
    committedPrefix = ''
    fallbackActive = false
  }

  const normalizeIncremental = (markdown: string): string => {
    if (markdown === lastRaw) return lastNormalized
    let next: string
    if (lastRaw.length > 0 && markdown.startsWith(lastRaw)) {
      const delta = markdown.slice(lastRaw.length)
      // Preserve split `\r` + `\n` across chunks: trailing `\r` was already emitted as `\n`.
      const trimmedDelta = lastRaw.endsWith('\r') && delta.startsWith('\n') ? delta.slice(1) : delta
      next = lastNormalized + trimmedDelta.replace(/\r\n?/g, '\n')
    } else {
      next = markdown.replace(/\r\n?/g, '\n')
    }
    lastRaw = markdown
    lastNormalized = next
    return next
  }

  return function split(
    markdown: string,
    options?: SplitMarkdownBlocksOptions
  ): MarkdownBlockSplit {
    const targetChars = options?.chunkTargetChars ?? defaultTargetChars
    const holdFreeze = options?.holdFreeze === true
    const normalized = normalizeIncremental(markdown)

    if (normalized === lastSource && !holdFreeze) {
      return lastResult
    }

    // Non-append replacement or shrink (edit, reconnect shrink, message switch): start clean.
    // Note: allow in-tail length growth when holdTrailingMarker releases a closed link `[t](url)`.
    if (
      committedEnd > 0 &&
      (!normalized.startsWith(committedPrefix) || normalized.length < lastSource.length)
    ) {
      reset()
    } else if (fallbackActive && !normalized.startsWith(lastSource)) {
      fallbackActive = false
    }

    // If document-global fallback already engaged for this growing reply, stay unsplit.
    if (fallbackActive) {
      lastSource = normalized
      lastResult = {
        settled: [],
        tail: normalized,
        settledCount: 0,
        settledLength: 0,
        settledBlockCount: 0,
      }
      return lastResult
    }

    const tailSource = normalized.slice(committedEnd)
    const mayHaveRefDef = committedEnd > 0 && REF_DEF_CANDIDATE.test(tailSource)
    if (!tailSource.includes('\n\n') && !holdFreeze && !mayHaveRefDef) {
      lastSource = normalized
      lastResult = {
        settled: committed,
        tail: tailSource,
        settledCount: committed.length,
        settledLength: committedEnd,
        settledBlockCount: committedBlocks,
      }
      return lastResult
    }

    const env: { references?: Record<string, unknown> } = {}
    const tokens = md.parse(tailSource, env)

    // Document-global link/image reference definitions can affect earlier blocks; fall back
    // to a single active preview so link resolution is 100% identical to unsplit markdown.
    if (env.references && Object.keys(env.references).length > 0) {
      reset()
      fallbackActive = true
      lastSource = normalized
      lastResult = {
        settled: [],
        tail: normalized,
        settledCount: 0,
        settledLength: 0,
        settledBlockCount: 0,
      }
      return lastResult
    }

    if (holdFreeze) {
      return {
        settled: committed,
        tail: tailSource,
        settledCount: committed.length,
        settledLength: committedEnd,
        settledBlockCount: committedBlocks,
      }
    }

    const blocks = collectTopBlocks(tokens)
    // Require at least 3 top-level blocks in the tail so we only settle strictly BEFORE
    // the penultimate block: at least one complete top-level block separates any settled
    // chunk from the streaming frontier (preventing loose-list or code-tab splits).
    if (blocks.length >= 3) {
      const lines = tailSource.split('\n')
      const lineOffsets = computeLineOffsets(tailSource)
      const neutralBefore = scanNeutrality(lines, collectCodeLines(tokens))

      let chunkStartOffset = 0
      let chunkStartIdx = 0
      let chunkHasHeavy = false
      const newlyCommitted: FrozenMarkdownBlock[] = []
      const maxCandidate = blocks.length - 3

      for (let idx = 0; idx <= maxCandidate; idx++) {
        const current = blocks[idx]
        const next = blocks[idx + 1]
        if (!current || !next) continue
        const blockStart = lineOffsets[current.startLine] ?? 0
        const blockEnd = lineOffsets[current.endLine] ?? tailSource.length
        const blockText = tailSource.slice(blockStart, blockEnd)
        if (isHeavySource(blockText, current)) chunkHasHeavy = true

        // Never split between any two adjacent fenced code blocks (covers all code-tab groups).
        if (current.kind === 'fence' && next.kind === 'fence') continue

        // Require a blank line + completely neutral multi-line container state at `next.startLine`.
        if (!hasBlankLineBefore(lines, next.startLine)) continue
        if (!neutralBefore[next.startLine]) continue

        // Never split right after an HTML block or open-style container block if the next
        // block has the same container kind (defensive against partial merges).
        if (UNSPLITTABLE_PREV_KINDS.has(current.kind) && current.kind === next.kind) continue

        const cutLocal = lineOffsets[next.startLine]
        if (cutLocal === undefined || cutLocal <= chunkStartOffset) continue

        // Strip only separator newlines, never trailing spaces meaningful to code/hard breaks.
        const candidateMarkdown = tailSource.slice(chunkStartOffset, cutLocal).replace(/\n+$/, '')
        if (!candidateMarkdown.trim()) continue

        const meetsThreshold = candidateMarkdown.length >= targetChars || chunkHasHeavy
        if (!meetsThreshold) continue

        // Never leave an empty or HTML-comment-only active tail.
        const remainingTail = tailSource.slice(cutLocal)
        if (!hasVisibleTail(remainingTail)) continue

        const absEnd = committedEnd + cutLocal
        const blockCount = idx - chunkStartIdx + 1
        newlyCommitted.push(
          Object.freeze({
            key: `b-${committed.length + newlyCommitted.length}`,
            markdown: candidateMarkdown,
            endOffset: absEnd,
            blockCount,
            hasAttachment: mayHoldAttachmentUri(candidateMarkdown),
          })
        )
        committedBlocks += blockCount
        chunkStartOffset = cutLocal
        chunkStartIdx = idx + 1
        chunkHasHeavy = false
      }

      if (newlyCommitted.length > 0) {
        committed = [...committed, ...newlyCommitted]
        committedEnd += chunkStartOffset
        committedPrefix = normalized.slice(0, committedEnd)
      }
    }

    lastSource = normalized
    lastResult = {
      settled: committed,
      tail: normalized.slice(committedEnd),
      settledCount: committed.length,
      settledLength: committedEnd,
      settledBlockCount: committedBlocks,
    }
    return lastResult
  }
}

/** Pure one-shot helper for tests and stateless callers. */
export function splitMarkdownBlocks(
  markdown: string,
  options?: SplitMarkdownBlocksOptions
): MarkdownBlockSplit {
  return createMarkdownBlockSplitter(options?.chunkTargetChars)(markdown, options)
}
