export interface SignedTransferTarget {
  url: string
  mode?: 'direct' | 'proxy' | (string & {})
  expiresIn?: number
}

/** Parses raw URL against window.location and allows only credential-free http(s) URLs. */
export function parseSafeHttpUrl(raw: string): URL | null {
  if (!raw) return null
  try {
    const base = typeof window !== 'undefined' ? window.location.href : undefined
    const parsed = base ? new URL(raw, base) : new URL(raw)
    if (!/^https?:$/.test(parsed.protocol) || parsed.username || parsed.password) return null
    return parsed
  } catch {
    return null
  }
}

/**
 * Returns true when a signed URL target should be fetched directly from storage
 * (unexpired, safe http(s), and either explicitly `mode === 'direct'` or an
 * external / non-`/api/` URL when `mode` is omitted).
 */
export function isDirectSignedTarget(target: SignedTransferTarget, parsed?: URL | null): boolean {
  if (target.expiresIn !== undefined && target.expiresIn <= 0) return false
  if (target.mode === 'proxy') return false
  const resolved = parsed ?? parseSafeHttpUrl(target.url)
  if (!resolved) return false
  if (target.mode === 'direct') return true
  return resolved.origin !== window.location.origin || !resolved.pathname.startsWith('/api/')
}

/** Parses a credential-free `https:` URL and returns its canonical origin, or `''` if invalid. */
export function parseHttpsOrigin(value: unknown): string {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim()
  if (!/^https:\/\//i.test(trimmed)) return ''
  const parsed = parseSafeHttpUrl(trimmed)
  return parsed && parsed.protocol === 'https:' ? parsed.origin : ''
}

/**
 * Idempotently appends `<link rel="preconnect" href="...">` to `document.head`
 * for a valid external `https:` storage origin, warming the connection pool for
 * progressive `<img src>` loads and `302` download navigations.
 */
export function preconnectStorageOrigin(origin?: string): void {
  if (typeof document === 'undefined' || !document.head) return
  const href = parseHttpsOrigin(origin)
  if (!href) return
  if (typeof window !== 'undefined' && href === window.location.origin) return

  const existing = document.head.querySelectorAll('link[rel="preconnect"]')
  for (const link of existing) {
    if (link.getAttribute('href') === href) return
  }

  const link = document.createElement('link')
  link.rel = 'preconnect'
  link.href = href
  document.head.appendChild(link)
}
