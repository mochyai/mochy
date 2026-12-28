export interface FormatQuoteOptions {
  code?: boolean
}

function dedent(lines: string[]): string[] {
  let indent = Infinity
  for (const line of lines) {
    if (!line.trim()) continue
    const match = line.match(/^[ \t]*/)
    indent = Math.min(indent, match ? match[0].length : 0)
  }
  if (!Number.isFinite(indent) || indent <= 0) return lines
  return lines.map((line) => (line.trim() ? line.slice(indent) : ''))
}

function backtickFence(text: string): string {
  let longest = 0
  for (const match of text.matchAll(/`+/g)) {
    if (match[0].length > longest) longest = match[0].length
  }
  return '`'.repeat(Math.max(3, longest + 1))
}

/** Formats selected message text as a transparent Markdown blockquote (`> ...`). */
export function formatMarkdownQuote(raw: string, options?: FormatQuoteOptions): string {
  const normalized = raw.replace(/\r\n?/g, '\n')
  const lines = normalized.split('\n')
  while (lines.length && !(lines[0] ?? '').trim()) lines.shift()
  while (lines.length && !(lines[lines.length - 1] ?? '').trim()) lines.pop()
  if (!lines.length) return ''

  if (options?.code && lines.length > 1) {
    const body = dedent(lines).map((line) => line.trimEnd())
    const fence = backtickFence(body.join('\n'))
    return [fence, ...body, fence].map((line) => (line.trim() ? `> ${line}` : '>')).join('\n')
  }

  if (lines.length === 1) {
    return `> ${(lines[0] ?? '').trim()}`
  }

  return lines.map((line) => (line.trim() ? `> ${line.trimEnd()}` : '>')).join('\n')
}

/**
 * Inserts a formatted Markdown blockquote into existing composer text at `caret`
 * (defaulting to end), ensuring clean `\n\n` paragraph breaks so subsequent typing
 * lands outside the blockquote rather than triggering lazy continuation.
 */
export function mergeQuotedMarkdown(
  existing: string,
  quoteBlock: string,
  caret?: number
): { value: string; caret: number } {
  if (!quoteBlock) return { value: existing, caret: caret ?? existing.length }
  if (!existing.trim()) {
    const value = `${quoteBlock}\n\n`
    return { value, caret: value.length }
  }

  const at = Math.min(Math.max(caret ?? existing.length, 0), existing.length)
  const before = existing.slice(0, at)
  const after = existing.slice(at)
  const lead = !before ? '' : before.endsWith('\n\n') ? '' : before.endsWith('\n') ? '\n' : '\n\n'
  const trail = after.startsWith('\n\n') ? '' : after.startsWith('\n') ? '\n' : '\n\n'
  const inserted = `${before}${lead}${quoteBlock}${trail}`
  const reusedBreak = after.startsWith('\n\n') ? 2 : after.startsWith('\n') ? 1 : 0
  return { value: `${inserted}${after}`, caret: inserted.length + reusedBreak }
}
