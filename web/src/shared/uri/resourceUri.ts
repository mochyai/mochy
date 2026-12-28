// The application resource URIs the server and the model use: <scheme>:/<path>,
// one registered scheme per addressing root, a single slash and no authority
// (internal/resourceuri, docs/decisions.md). Anything without a scheme is a
// native path of the active environment; an unregistered scheme is an error,
// never a path. internal/resourceuri/testdata/cases.json holds the examples
// this parser and the server's both check.

export type ParsedResourceUri =
  | { kind: 'path'; path: string }
  // path is decoded, without leading or trailing '/', '' for the root.
  | { kind: 'space'; path: string; dir: boolean }
  | { kind: 'attachment'; node: string; idx: number }
  // hint is the canonical form when the input names one.
  | { kind: 'error'; err: 'malformed' | 'unknown'; hint?: string }

const SPACE = 'space'
const ATTACHMENT = 'attachment'
export const SCHEME_ATTACHMENT = ATTACHMENT
// Schemes an earlier release wrote, and the scheme that replaced each.
const RETIRED = new Map([
  ['files', SPACE],
  ['image', ATTACHMENT],
])

const SCHEME = /^([A-Za-z][A-Za-z0-9+.-]*):/
const NODE_ID = /^[A-Za-z0-9_-]{1,128}$/
const INDEX = /^(?:0|[1-9][0-9]*)$/
const MAX_INDEX = 2 ** 31 - 1
const BAD_ESCAPE = /%(?![0-9A-Fa-f]{2})/

// An error naming the form to use instead, when that form is itself valid.
function withHint(err: 'malformed' | 'unknown', hint: string): ParsedResourceUri {
  return parseResourceUri(hint).kind === 'error'
    ? { kind: 'error', err }
    : { kind: 'error', err, hint }
}

const malformed = (name: string, rest: string) => withHint('malformed', `${name}:/${rest}`)

// The same three steps as the server: "<scheme>://" is always an error, a
// one-letter scheme is a Windows drive, any other scheme must be registered.
export function parseResourceUri(raw: string): ParsedResourceUri {
  const match = SCHEME.exec(raw)
  if (!match) return { kind: 'path', path: raw }
  const scheme = match[1] ?? ''
  const name = scheme.toLowerCase()
  const rest = raw.slice(match[0].length)
  if (rest.startsWith('//')) {
    const after = rest.slice(2).replace(/^\/+/, '')
    if (name === SPACE || name === ATTACHMENT) return malformed(name, after)
    const to = RETIRED.get(name)
    if (!to) return { kind: 'error', err: 'unknown' }
    // A retired files:// suffix was a raw path, so the hint escapes it.
    const path = to === SPACE ? escapeSpacePath(after) : after
    return withHint('unknown', `${to}:/${path}`)
  }
  if (scheme.length === 1) return { kind: 'path', path: raw }
  if (name === SPACE) return parseSpace(rest)
  if (name === ATTACHMENT) return parseAttachment(rest)
  return { kind: 'error', err: 'unknown' }
}

// The bytes a space reference cannot carry raw, escaped as the server's
// EscapeSpacePath does.
export const escapeSpacePath = (path: string): string =>
  path.replace(/[%#?]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)

/** Formats a File Space path into its canonical `space:/<escaped>` URI. */
export const formatSpaceUri = (path: string): string =>
  `${SPACE}:/${escapeSpacePath(path.replace(/^\/+/, ''))}`

function parseSpace(rest: string): ParsedResourceUri {
  if (!rest.startsWith('/')) return malformed(SPACE, rest)
  let body = rest.slice(1)
  if (/[?#]/.test(body)) return { kind: 'error', err: 'malformed' }
  if (body === '') return { kind: 'space', path: '', dir: true }
  const dir = body.endsWith('/')
  if (dir) body = body.slice(0, -1)
  const segments: string[] = []
  for (const segment of body.split('/')) {
    const decoded = decodeSegment(segment)
    if (decoded === undefined) return { kind: 'error', err: 'malformed' }
    segments.push(decoded)
  }
  return { kind: 'space', path: segments.join('/'), dir }
}

// One space segment decoded, or undefined when it is not a valid one.
function decodeSegment(segment: string): string | undefined {
  if (BAD_ESCAPE.test(segment)) return undefined
  let decoded: string
  try {
    decoded = decodeURIComponent(segment)
  } catch {
    return undefined // an escape that is not UTF-8
  }
  if (decoded === '' || decoded === '.' || decoded === '..') return undefined
  if (decoded.includes('/') || [...decoded].some(isControl)) return undefined
  return decoded
}

// C0 and C1 controls, as Go's unicode.IsControl.
function isControl(char: string): boolean {
  const code = char.codePointAt(0) ?? 0
  return code <= 0x1f || (code >= 0x7f && code <= 0x9f)
}

function parseAttachment(rest: string): ParsedResourceUri {
  if (!rest.startsWith('/')) return malformed(ATTACHMENT, rest)
  const body = rest.slice(1)
  const cut = body.indexOf('/')
  const node = cut < 0 ? '' : body.slice(0, cut)
  const n = cut < 0 ? '' : body.slice(cut + 1)
  if (!NODE_ID.test(node) || !INDEX.test(n) || Number(n) > MAX_INDEX) {
    return { kind: 'error', err: 'malformed' }
  }
  return { kind: 'attachment', node, idx: Number(n) }
}

/** A conversation attachment: the idx-th binary part (0-based) of message node `node`. */
export interface AttachmentRef {
  node: string
  idx: number
}

/** The attachment a reference names, or undefined when it is not a valid attachment:/ reference. */
export function parseAttachmentUri(raw: string | undefined): AttachmentRef | undefined {
  if (!raw) return undefined
  const parsed = parseResourceUri(raw)
  return parsed.kind === 'attachment' ? { node: parsed.node, idx: parsed.idx } : undefined
}

export const isAttachmentUri = (raw: string | undefined): boolean => !!parseAttachmentUri(raw)

const ATTACHMENT_SCHEME = new RegExp(`${ATTACHMENT}:`, 'i')

/**
 * Whether text may hold an attachment reference somewhere: a quick test ahead of parsing
 * it, which reads the scheme in any case as parsing does.
 */
export const mayHoldAttachmentUri = (text: string): boolean => ATTACHMENT_SCHEME.test(text)

/** The canonical reference of an attachment, as the server writes it. */
export const formatAttachmentUri = (ref: AttachmentRef): string =>
  `${SCHEME_ATTACHMENT}:/${ref.node}/${ref.idx}`
