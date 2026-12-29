// Local URL normalization and exclusive key-prefix inference for custom channels.

export interface NormalizedCustomUrl {
  baseUrl: string
  formats?: string[]
}

const TAIL_RULES: { pattern: RegExp; strip: boolean; format: string }[] = [
  { pattern: /\/chat\/completions$/i, strip: true, format: 'openai' },
  { pattern: /\/responses$/i, strip: true, format: 'openairesponses' },
  { pattern: /\/v1\/messages$/i, strip: true, format: 'anthropic' },
  { pattern: /\/anthropic$/i, strip: false, format: 'anthropic' },
  // Only match Gemini native /v1beta or /v1beta/models/... tails, never /v1beta/openai.
  { pattern: /\/v1beta(?:\/models(?:\/.*)?)?$/i, strip: true, format: 'google' },
  { pattern: /\/gemini$/i, strip: false, format: 'google' },
]

/**
 * Strips explicit endpoint tails from a pasted custom channel URL and infers
 * the matching request format. Returns the trimmed URL unchanged when no
 * protocol-specific tail is present.
 */
export const normalizeCustomBaseUrl = (raw: string): NormalizedCustomUrl => {
  const trimmed = raw.trim()
  if (!trimmed) return { baseUrl: '' }
  let u: URL
  try {
    u = new URL(trimmed)
  } catch {
    return { baseUrl: trimmed }
  }
  const path = u.pathname.replace(/\/+$/, '')
  for (const rule of TAIL_RULES) {
    if (!rule.pattern.test(path)) continue
    const nextPath = rule.strip ? path.replace(rule.pattern, '') : path
    return {
      baseUrl: `${u.origin}${nextPath}`,
      formats: [rule.format],
    }
  }
  return { baseUrl: trimmed }
}

const EXCLUSIVE_KEY_PREFIXES: { prefix: string; format: string }[] = [
  { prefix: 'sk-ant-', format: 'anthropic' },
  { prefix: 'AIza', format: 'google' },
]

/** Infers a request format only from unambiguous provider-exclusive key prefixes. */
export const inferKeyFormat = (key: string): string | null => {
  const k = key.trim()
  if (!k) return null
  for (const rule of EXCLUSIVE_KEY_PREFIXES) {
    if (k.startsWith(rule.prefix)) return rule.format
  }
  return null
}

/** Reports whether a URL targets a local loopback service (e.g. Ollama / local vLLM). */
export const isLoopbackUrl = (raw: string): boolean => {
  try {
    const host = new URL(raw.trim()).hostname.toLowerCase()
    return (
      host === 'localhost' ||
      host === '127.0.0.1' ||
      host === '::1' ||
      host === '[::1]' ||
      host === '0.0.0.0' ||
      host.startsWith('127.')
    )
  } catch {
    return false
  }
}
