import { formatAttachmentUri, formatSpaceUri, parseResourceUri } from './resourceUri'

export type DeliverableUri =
  | { kind: 'attachment'; canonical: string; node: string; idx: number }
  | { kind: 'space'; canonical: string; path: string; name: string }
  | { kind: 'env'; canonical: string; path: string; absolute: boolean; name: string }

const DELIVERABLE_HINT = /(?:attachment|space):\/|\]\(|^\s*\[[^\]\n]+\]:|<(?:a|img)\b/im
const WINDOWS_DRIVE_FILE = /^\/?([A-Za-z]):(?:[\\/]|%5[Cc])(.+)$/
const WINDOWS_SEP = /[\\/]|%5[Cc]/
const WINDOWS_DRIVE_PREFIX = /^\/?[A-Za-z]:/
const FILE_WITH_EXT = /^[^.].*\.[A-Za-z0-9][A-Za-z0-9_-]{0,15}$/
const VERSION_TOKEN = /^v?\d+(?:\.\d+)+$/i
const DOMAIN_HOST = /^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.([A-Za-z]{2,15})$/
const FORBIDDEN_POSIX_ROOTS = new Set(['api', 'proc', 'sys', 'dev'])
const BARE_DOMAIN_TLDS = new Set([
  'com',
  'org',
  'net',
  'io',
  'dev',
  'app',
  'ai',
  'cn',
  'co',
  'edu',
  'gov',
  'me',
  'info',
  'biz',
  'xyz',
  'top',
  'site',
  'online',
  'tech',
  'cloud',
  'gg',
  'tv',
  'uk',
  'jp',
  'de',
  'fr',
  'ru',
  'kr',
  'au',
  'ca',
  'eu',
  'hk',
  'tw',
  'sg',
])
const KNOWN_EXTENSIONLESS_NAMES = new Set([
  'makefile',
  'dockerfile',
  'containerfile',
  'vagrantfile',
  'procfile',
  'gemfile',
  'rakefile',
  'justfile',
  'brewfile',
  'taskfile',
  'caddyfile',
  'jenkinsfile',
  'readme',
  'license',
  'licence',
  'changelog',
  'authors',
  'notice',
  'contributing',
  'codeowners',
  'todo',
  'version',
  '.env',
  '.gitignore',
  '.dockerignore',
  '.editorconfig',
  '.npmrc',
  '.nvmrc',
])

/** Whether a File Space path falls under the protected `.agents` prefix. */
export const isAgentsSpacePath = (rawPath: string): boolean => {
  const clean = rawPath.replace(/^\/+/, '')
  return clean === '.agents' || clean.startsWith('.agents/')
}

/** Quick check ahead of Markdown parsing or streaming sanitizer cache reuse checks. */
export const mayHoldDeliverableUri = (text: string): boolean => DELIVERABLE_HINT.test(text)

function hasControlChar(text: string): boolean {
  for (const ch of text) {
    const code = ch.codePointAt(0) ?? 0
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) return true
  }
  return false
}

const escapeEnvPath = (path: string): string =>
  path.replace(/[%#?]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)

function decodeEnvSegment(segment: string): string | undefined {
  if (!segment) return undefined
  let decoded = segment
  if (segment.includes('%')) {
    try {
      decoded = decodeURIComponent(segment)
    } catch {
      decoded = segment
    }
  }
  if (!decoded || decoded.includes('/') || decoded.includes('\\') || hasControlChar(decoded)) {
    return undefined
  }
  return decoded
}

function decodeEnvSegments(rawSegments: readonly string[]): string[] | undefined {
  const decoded: string[] = []
  for (const seg of rawSegments) {
    const next = decodeEnvSegment(seg)
    if (!next) return undefined
    decoded.push(next)
  }
  const lastRaw = decoded.at(-1)
  if (!lastRaw || lastRaw === '.' || lastRaw === '..') return undefined
  return decoded
}

function collapseDotSegments(segments: readonly string[]): string[] {
  const out: string[] = []
  for (const seg of segments) {
    if (seg === '' || seg === '.') continue
    if (seg === '..') {
      out.pop()
      continue
    }
    out.push(seg)
  }
  return out
}

function isBareDomainSegment(segment: string): boolean {
  const match = DOMAIN_HOST.exec(segment)
  if (!match?.[1]) return false
  return BARE_DOMAIN_TLDS.has(match[1].toLowerCase())
}

function parseEnvFilePath(raw: string): Extract<DeliverableUri, { kind: 'env' }> | undefined {
  if (!raw || raw.trim() !== raw || hasControlChar(raw)) return undefined
  if (
    raw.startsWith('#') ||
    raw.startsWith('?') ||
    raw.startsWith('//') ||
    raw.startsWith('\\\\') ||
    raw.includes('#') ||
    raw.includes('?')
  ) {
    return undefined
  }
  if (raw.endsWith('/') || raw.endsWith('\\')) return undefined

  const winMatch = WINDOWS_DRIVE_FILE.exec(raw)
  if (winMatch) {
    const drive = winMatch[1]
    const rest = winMatch[2]
    if (!drive || !rest) return undefined
    const decoded = decodeEnvSegments(rest.split(WINDOWS_SEP))
    if (!decoded) return undefined
    const collapsed = collapseDotSegments(decoded)
    const name = collapsed.at(-1)
    if (!name) return undefined
    const path = `/${drive}:/${collapsed.join('/')}`
    return { kind: 'env', canonical: escapeEnvPath(path), path, absolute: true, name }
  }
  if (WINDOWS_DRIVE_PREFIX.test(raw)) return undefined

  if (raw.startsWith('/')) {
    if (raw === '/' || raw.includes('\\')) return undefined
    const decoded = decodeEnvSegments(raw.slice(1).split('/'))
    if (!decoded) return undefined
    const collapsed = collapseDotSegments(decoded)
    const first = collapsed[0]
    const name = collapsed.at(-1)
    if (!first || !name || FORBIDDEN_POSIX_ROOTS.has(first.toLowerCase())) return undefined
    const path = `/${collapsed.join('/')}`
    return { kind: 'env', canonical: escapeEnvPath(path), path, absolute: true, name }
  }

  // Relative execution-environment path (`./out/report.pdf`, `docs/spec.md`, `README.md`, `Makefile`).
  if (raw === '.' || raw === '..') return undefined
  const decoded = decodeEnvSegments(raw.split(/[\\/]/))
  if (!decoded) return undefined
  const first = decoded[0]
  const name = decoded.at(-1)
  if (!first || !name) return undefined
  const explicitDotRelative = first === '.' || first === '..'
  if (!explicitDotRelative) {
    if (decoded.length === 1) {
      if (VERSION_TOKEN.test(name) || isBareDomainSegment(name)) return undefined
      if (!FILE_WITH_EXT.test(name) && !KNOWN_EXTENSIONLESS_NAMES.has(name.toLowerCase())) {
        return undefined
      }
    } else if (isBareDomainSegment(first)) {
      return undefined
    }
  }
  const path = decoded.join('/')
  return { kind: 'env', canonical: escapeEnvPath(path), path, absolute: false, name }
}

/**
 * Resolves a parsed or raw execution-environment file path against an active `work_dir`
 * into a canonical slash-separated absolute path (`/workspace/...` or `/C:/...`).
 */
export function resolveEnvAbsolutePath(envPath: string, workDir?: string): string {
  const slashPath = envPath.replaceAll('\\', '/')
  const directWin = /^\/?([A-Za-z]):\/(.*)$/.exec(slashPath)
  if (directWin) {
    const drive = directWin[1]
    const body = collapseDotSegments((directWin[2] ?? '').split('/'))
    return `/${drive}:/${body.join('/')}`
  }
  if (slashPath.startsWith('/')) {
    const body = collapseDotSegments(slashPath.slice(1).split('/'))
    return `/${body.join('/')}`
  }
  const rawBase = (workDir?.trim() || '/workspace').replaceAll('\\', '/')
  const baseWithSlash = rawBase.startsWith('/') ? rawBase : `/${rawBase}`
  const baseWin = /^\/([A-Za-z]):(?:\/(.*))?$/.exec(baseWithSlash)
  if (baseWin) {
    const drive = baseWin[1]
    const baseSegs = (baseWin[2] ?? '').split('/').filter(Boolean)
    const relSegs = slashPath.split('/').filter(Boolean)
    const merged = collapseDotSegments([...baseSegs, ...relSegs])
    return `/${drive}:/${merged.join('/')}`
  }
  const baseSegs = baseWithSlash.slice(1).split('/').filter(Boolean)
  const relSegs = slashPath.split('/').filter(Boolean)
  const merged = collapseDotSegments([...baseSegs, ...relSegs])
  return `/${merged.join('/')}`
}

/**
 * Parses a deliverable resource URI:
 * - `attachment:/<node>/<idx>` (conversation attachment)
 * - `space:/<path>` (File Space file; rejects dirs and `.agents`)
 * - Valid execution-environment file paths (POSIX absolute, Windows drive, explicit relative)
 */
export function parseDeliverableUri(raw: string | undefined): DeliverableUri | undefined {
  if (!raw) return undefined
  const parsed = parseResourceUri(raw)
  if (parsed.kind === 'attachment') {
    return {
      kind: 'attachment',
      canonical: formatAttachmentUri({ node: parsed.node, idx: parsed.idx }),
      node: parsed.node,
      idx: parsed.idx,
    }
  }
  if (parsed.kind === 'space') {
    if (parsed.dir || !parsed.path || isAgentsSpacePath(parsed.path)) return undefined
    const cut = parsed.path.lastIndexOf('/')
    const name = cut >= 0 ? parsed.path.slice(cut + 1) : parsed.path
    return {
      kind: 'space',
      canonical: formatSpaceUri(parsed.path),
      path: parsed.path,
      name,
    }
  }
  if (parsed.kind === 'path') {
    return parseEnvFilePath(parsed.path)
  }
  return undefined
}
