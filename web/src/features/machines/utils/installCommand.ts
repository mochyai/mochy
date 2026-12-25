function hasControlOrWhitespace(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x20 || code === 0x7f) return true
  }
  return /\s/.test(value)
}

/**
 * Validates and normalizes an http(s) base URL used in pairing/install commands.
 * Rejects non-http(s) schemes, whitespace/control chars, embedded credentials,
 * query strings, and fragments.
 */
export function normalizePairingUrl(raw: string): string | null {
  if (!raw || hasControlOrWhitespace(raw)) return null
  let parsed: URL
  try {
    parsed = new URL(raw)
  } catch {
    return null
  }
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return null
  if (!parsed.hostname || parsed.username || parsed.password) return null
  if (parsed.search || parsed.hash || parsed.href.includes('?') || parsed.href.includes('#'))
    return null
  // URL.href guarantees ASCII percent-encoding, neutralizing Unicode quote
  // characters that PowerShell treats as single-quote delimiters.
  return parsed.href.replace(/\/+$/, '')
}

/** Single-quotes a value for POSIX sh, escaping embedded single quotes. */
export function quotePosixShell(value: string): string {
  return `'${value.replace(/'/g, "'\\''")}'`
}

/** Single-quotes a value for PowerShell, doubling embedded single quotes. */
export function quotePowerShell(value: string): string {
  return `'${value.replace(/'/g, "''")}'`
}

/**
 * Builds the POSIX sh or PowerShell pairing install command with validated URLs
 * and safe single-quoting. Returns null when either URL fails validation.
 */
export function buildInstallCommand(
  downloadUrl: string,
  serverUrl: string,
  windows: boolean
): string | null {
  const dl = normalizePairingUrl(downloadUrl)
  const server = normalizePairingUrl(serverUrl)
  if (!dl || !server) return null
  if (windows) {
    const scriptUrl = quotePowerShell(`${dl}/install.ps1`)
    return `& ([scriptblock]::Create((irm ${scriptUrl}))) -Server ${quotePowerShell(server)} -DownloadUrl ${quotePowerShell(dl)}`
  }
  const scriptUrl = quotePosixShell(`${dl}/install.sh`)
  return `curl -fsSL ${scriptUrl} | sh -s -- --server ${quotePosixShell(server)} --download-url ${quotePosixShell(dl)}`
}
