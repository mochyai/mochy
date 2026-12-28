export interface FriendlyEditLine {
  id: string
  lineNumber: string
  text: string
}

export interface FriendlyEditItem {
  id: string
  index: number
  startLine: number
  oldString: string
  newString: string
  oldLines: FriendlyEditLine[]
  newLines: FriendlyEditLine[]
  oldPreview: string
  newPreview: string
  summary: string
  replaceAll: boolean
}

export interface InlineSegment {
  text: string
  changed: boolean
}

export interface EditDiffLine {
  lineNumber: string
  text: string
  segments?: InlineSegment[]
}

export interface TrimmedEditHunk {
  index: number
  replaceAll: boolean
  hasLineNumbers: boolean
  beforeContext: EditDiffLine[]
  removed: EditDiffLine[]
  added: EditDiffLine[]
  afterContext: EditDiffLine[]
  totalLines: number
  totalChars: number
}

export const EDIT_FOLD_LINE_THRESHOLD = 4
export const EDIT_FOLD_CHAR_THRESHOLD = 400
// Matches each diff row's leading-5 (20px) and .tool-code-well py-1 (4px top).
export const EDIT_LINE_HEIGHT_REM = 1.25
export const EDIT_WELL_PAD_TOP_REM = 0.25

export type EditFoldPlan =
  | { mode: 'none'; collapsible: false; totalLines: number }
  | { mode: 'single'; collapsible: true; totalLines: number; outerMaxHeight: string }
  | {
      mode: 'paired'
      collapsible: true
      totalLines: number
      removedMaxHeight: string
      addedMaxHeight: string | null
      collapseAfterContext: boolean
    }

const INLINE_MAX_PAIRED_LINES = 4
const INLINE_MAX_CHANGED_RATIO = 0.85
const PAIRED_MAX_BEFORE_CONTEXT_CHARS = 160
const PAIRED_ADDED_CHAR_THRESHOLD = 200

function normalizeNewlines(value: string): string {
  return value.replace(/\r\n/g, '\n').replace(/\r/g, '\n')
}

function splitOne(value: string, stripTrailingNewline: boolean): string[] {
  if (value === '') return []
  const text = stripTrailingNewline && value.endsWith('\n') ? value.slice(0, -1) : value
  return text.split('\n')
}

/**
 * Splits raw Edit strings into lines while preserving trailing spaces and
 * trailing-newline-only changes. A single shared trailing newline is stripped
 * so "a\nb\n" vs "a\nc\n" does not synthesize a bogus blank trailing line.
 */
export function splitEditStrings(
  rawOld: string,
  rawNew: string,
  options: { hasNew?: boolean } = {}
): { oldLines: string[]; newLines: string[] } {
  const oldNorm = normalizeNewlines(rawOld)
  const newNorm = normalizeNewlines(rawNew)
  if (options.hasNew === false) {
    return { oldLines: splitOne(oldNorm, true), newLines: [] }
  }
  const stripBoth =
    (oldNorm === '' || oldNorm.endsWith('\n')) && (newNorm === '' || newNorm.endsWith('\n'))
  return {
    oldLines: splitOne(oldNorm, stripBoth),
    newLines: splitOne(newNorm, stripBoth),
  }
}

function isHighSurrogate(code: number): boolean {
  return code >= 0xd800 && code <= 0xdbff
}

function isLowSurrogate(code: number): boolean {
  return code >= 0xdc00 && code <= 0xdfff
}

/**
 * O(L) common-prefix/suffix inline highlight for a paired changed line.
 * Returns null when the line was rewritten wholesale so the row stays clean.
 */
export function computeInlineSegments(
  oldText: string,
  newText: string
): [InlineSegment[], InlineSegment[]] | null {
  if (oldText === newText || (!oldText && !newText)) return null

  const minLen = Math.min(oldText.length, newText.length)
  let prefix = 0
  while (prefix < minLen && oldText.charCodeAt(prefix) === newText.charCodeAt(prefix)) {
    prefix++
  }
  if (
    prefix > 0 &&
    prefix < oldText.length &&
    isHighSurrogate(oldText.charCodeAt(prefix - 1)) &&
    isLowSurrogate(oldText.charCodeAt(prefix))
  ) {
    prefix--
  }

  let suffix = 0
  const maxSuffix = minLen - prefix
  while (
    suffix < maxSuffix &&
    oldText.charCodeAt(oldText.length - 1 - suffix) ===
      newText.charCodeAt(newText.length - 1 - suffix)
  ) {
    suffix++
  }
  if (
    suffix > 0 &&
    oldText.length - suffix > prefix &&
    isLowSurrogate(oldText.charCodeAt(oldText.length - suffix)) &&
    isHighSurrogate(oldText.charCodeAt(oldText.length - 1 - suffix))
  ) {
    suffix--
  }

  const oldChangedLen = oldText.length - prefix - suffix
  const newChangedLen = newText.length - prefix - suffix
  const combinedLen = oldText.length + newText.length
  if (
    combinedLen === 0 ||
    (oldChangedLen + newChangedLen) / combinedLen > INLINE_MAX_CHANGED_RATIO
  ) {
    return null
  }
  // If only leading indentation matched and both lines changed completely after it,
  // double-tinting the whole line content adds visual noise without narrowing focus.
  if (
    oldChangedLen > 0 &&
    newChangedLen > 0 &&
    suffix === 0 &&
    oldText.slice(0, prefix).trim() === ''
  ) {
    return null
  }

  const build = (text: string): InlineSegment[] => {
    const segments: InlineSegment[] = []
    const end = text.length - suffix
    if (prefix > 0) segments.push({ text: text.slice(0, prefix), changed: false })
    if (end > prefix) segments.push({ text: text.slice(prefix, end), changed: true })
    if (suffix > 0) segments.push({ text: text.slice(end), changed: false })
    return segments
  }

  return [build(oldText), build(newText)]
}

function toDiffLine(line: FriendlyEditLine): EditDiffLine {
  return { lineNumber: line.lineNumber, text: line.text }
}

function commonAffixLengths(
  oldLines: FriendlyEditLine[],
  newLines: FriendlyEditLine[],
  trimSuffix: boolean
): { prefix: number; suffix: number } {
  const minLen = Math.min(oldLines.length, newLines.length)
  let prefix = 0
  while (prefix < minLen) {
    const oldLine = oldLines[prefix]
    const newLine = newLines[prefix]
    if (!oldLine || !newLine || oldLine.text !== newLine.text) break
    prefix++
  }

  let suffix = 0
  if (trimSuffix) {
    const maxSuffix = minLen - prefix
    while (suffix < maxSuffix) {
      const oldLine = oldLines[oldLines.length - 1 - suffix]
      const newLine = newLines[newLines.length - 1 - suffix]
      if (!oldLine || !newLine || oldLine.text !== newLine.text) break
      suffix++
    }
  }
  return { prefix, suffix }
}

/**
 * Trims common leading and trailing unchanged lines of one Edit item, keeping
 * at most 1 line of neutral context before and 1 line after the changed middle.
 */
export function trimEditItem(
  item: FriendlyEditItem,
  options: { trimSuffix?: boolean } = {}
): TrimmedEditHunk {
  const oldLines = item.oldLines
  const newLines = item.newLines
  const { prefix, suffix } = commonAffixLengths(oldLines, newLines, options.trimSuffix ?? true)

  const rawRemoved = oldLines.slice(prefix, oldLines.length - suffix)
  const rawAdded = newLines.slice(prefix, newLines.length - suffix)
  const isUnchanged = rawRemoved.length === 0 && rawAdded.length === 0 && oldLines.length > 0

  let beforeContext: EditDiffLine[]
  let removed: EditDiffLine[]
  let added: EditDiffLine[]
  let afterContext: EditDiffLine[]

  if (isUnchanged) {
    // No-op edit (old === new): display all lines neutrally instead of showing only the last line.
    beforeContext = oldLines.map(toDiffLine)
    removed = []
    added = []
    afterContext = []
  } else {
    const prevLine = prefix > 0 ? oldLines[prefix - 1] : undefined
    // Post-edit line number for trailing context when legacy startLine is present.
    const nextLine = suffix > 0 ? newLines[newLines.length - suffix] : undefined
    beforeContext = prevLine ? [toDiffLine(prevLine)] : []
    afterContext = nextLine ? [toDiffLine(nextLine)] : []
    removed = rawRemoved.map(toDiffLine)
    added = rawAdded.map(toDiffLine)

    if (
      removed.length > 0 &&
      removed.length === added.length &&
      removed.length <= INLINE_MAX_PAIRED_LINES
    ) {
      for (let i = 0; i < removed.length; i++) {
        const oldLine = removed[i]
        const newLine = added[i]
        if (!oldLine || !newLine) continue
        const pair = computeInlineSegments(oldLine.text, newLine.text)
        if (pair) {
          oldLine.segments = pair[0]
          newLine.segments = pair[1]
        }
      }
    }
  }

  const allLines = [...beforeContext, ...removed, ...added, ...afterContext]
  const hasLineNumbers = allLines.some((line) => line.lineNumber.trim().length > 0)
  const totalChars = allLines.reduce((sum, line) => sum + line.text.length, 0)

  return {
    index: item.index,
    replaceAll: item.replaceAll,
    hasLineNumbers,
    beforeContext,
    removed,
    added,
    afterContext,
    totalLines: allLines.length,
    totalChars,
  }
}

export function trimEditDiff(
  edits: FriendlyEditItem[],
  options: { trimSuffix?: boolean } = {}
): TrimmedEditHunk[] {
  return edits.map((item) => trimEditItem(item, options))
}

/**
 * Counts real added and removed lines after stripping shared leading/trailing context.
 */
export function countTrimmedEditLines(
  edits: FriendlyEditItem[],
  options: { trimSuffix?: boolean } = {}
): {
  added: number
  removed: number
} {
  const trimSuffix = options.trimSuffix !== false
  let added = 0
  let removed = 0
  for (const item of edits) {
    const { prefix, suffix } = commonAffixLengths(item.oldLines, item.newLines, trimSuffix)
    removed += item.oldLines.length - prefix - suffix
    added += item.newLines.length - prefix - suffix
  }
  return { added, removed }
}

/**
 * Decides whether and how trimmed edit hunks collapse past 4 lines under ONE shared toggle.
 * - 'none': <= 4 lines (every 1-line replace with before+after context stays unfolded).
 * - 'paired': single two-sided hunk where top lines alone would hide green additions; caps
 *   removed and added bands in lock-step so both sides stay visible while folded.
 * - 'single': outer height clip to 3.75 rows (3 full lines + optical half-line peek).
 */
export function planEditFold(hunks: TrimmedEditHunk[]): EditFoldPlan {
  const totalLines = hunks.reduce((sum, hunk) => sum + hunk.totalLines, 0)
  const totalChars = hunks.reduce((sum, hunk) => sum + hunk.totalChars, 0)

  if (totalLines <= EDIT_FOLD_LINE_THRESHOLD && totalChars <= EDIT_FOLD_CHAR_THRESHOLD) {
    return { mode: 'none', collapsible: false, totalLines }
  }

  if (hunks.length === 1 && hunks[0]) {
    const hunk = hunks[0]
    const beforeCount = hunk.beforeContext.length
    const removedCount = hunk.removed.length
    const addedCount = hunk.added.length
    const afterCount = hunk.afterContext.length
    const beforeChars = hunk.beforeContext[0]?.text.length ?? 0

    if (
      removedCount > 0 &&
      addedCount > 0 &&
      beforeCount + removedCount >= EDIT_FOLD_LINE_THRESHOLD &&
      beforeChars <= PAIRED_MAX_BEFORE_CONTEXT_CHARS
    ) {
      // +0.75 of a row yields an optical half-line peek after row padding and top leading.
      const removedCap = beforeCount === 0 && removedCount >= 4 ? 2.75 : 1.75
      const addedChars = hunk.added.reduce((sum, line) => sum + line.text.length, 0)
      const addedCap = addedCount >= 3 || addedChars > PAIRED_ADDED_CHAR_THRESHOLD ? 1.75 : null
      return {
        mode: 'paired',
        collapsible: true,
        totalLines,
        removedMaxHeight: `${removedCap * EDIT_LINE_HEIGHT_REM}rem`,
        addedMaxHeight: addedCap !== null ? `${addedCap * EDIT_LINE_HEIGHT_REM}rem` : null,
        collapseAfterContext: afterCount > 0,
      }
    }
  }

  return {
    mode: 'single',
    collapsible: true,
    totalLines,
    outerMaxHeight: `calc(${EDIT_WELL_PAD_TOP_REM}rem + ${3.75 * EDIT_LINE_HEIGHT_REM}rem)`,
  }
}
