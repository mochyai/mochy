// A trailing line of only marker chars is ambiguous until it ends, and markdown-it's
// guess reshapes the block above it, then reverts:
// - "`" or "``" is one more code line in an open fence; it vanishes once "```" closes it.
// - "-" or "=" under a paragraph makes it a setext heading; "- item" turns it back.
// The first line has no block above to reshape. The list/quote prefix stays: it
// already renders on its own.
const TRAILING_MARKER = /(\n[ \t>]*)(?:`+|~+|-+|=+)[ \t]*$/
// A link whose destination is still arriving shows as its raw source, URL and all, and
// collapses to its text once ")" closes it: a source list grows lines of URL that
// vanish. Until then it shows as its text; an image, as nothing.
const OPEN_LINK = /(!?)\[([^[\]\n]*)\]\([^)\s]*$/
// An image by reference whose label is still arriving (`![img][ref`), and an image that
// has its alt and waits for the "(" or "[" naming it (`![img]`): both show as nothing. An
// open `![img` is left alone, so text like `Great![1` is not held either.
const OPEN_REF_IMAGE = /!\[([^[\]\n]*)\]\[[^\]\n]*$/
const PENDING_IMAGE_ALT = /!\[([^[\]\n]*)\]$/
const FENCE = /^[ \t>]*(?:```|~~~)/gm

/**
 * The link or image `text` ends inside, if any: its destination or reference label still
 * arriving (`close` is what ends it), or an image waiting for either (`close` unknown).
 * Code shows its source as written.
 */
function openLink(text: string) {
  const link = OPEN_LINK.exec(text)
  const ref = link ? undefined : (OPEN_REF_IMAGE.exec(text) ?? undefined)
  const pending = link || ref ? undefined : (PENDING_IMAGE_ALT.exec(text) ?? undefined)
  const match = link ?? ref ?? pending
  if (!match) return undefined
  const before = text.slice(0, match.index)
  const inFence = (before.match(FENCE)?.length ?? 0) % 2 === 1
  const line = before.slice(before.lastIndexOf('\n') + 1)
  const inCode = (line.match(/`/g)?.length ?? 0) % 2 === 1
  if (inFence || inCode) return undefined
  if (link) return { before, image: !!link[1], text: link[2] ?? '', close: ')' }
  return { before, image: true, text: match[1] ?? '', close: ref ? ']' : undefined }
}

/** Streaming Markdown without a trailing marker line or link destination still being typed. */
export function holdTrailingMarker(text: string, live: boolean): string {
  if (!live) return text
  const held = text.replace(TRAILING_MARKER, '$1')
  const link = openLink(held)
  return link ? link.before + (link.image ? '' : link.text) : held
}

/**
 * How many of the `queued` chars after `shown` would only lengthen a link destination or
 * image reference held from view: shown at once, they cost the typewriter no time. Up to
 * and with its ")" (or an image reference's "]").
 */
export function heldLinkDestination(shown: string, queued: readonly string[]): number {
  const link = queued.length ? openLink(shown) : undefined
  if (!link) return 0
  // An image waiting for its "(" or "[" stays held through whichever comes next.
  const opened = link.close ? undefined : queued[0]
  const close = link.close ?? (opened === '(' ? ')' : opened === '[' ? ']' : undefined)
  if (!close) return 0
  for (let i = opened ? 1 : 0; i < queued.length; i++) {
    const char = queued[i]
    if (char === undefined) continue
    if (char === close) return i + 1
    if (/\s/.test(char)) return i
  }
  return queued.length
}
