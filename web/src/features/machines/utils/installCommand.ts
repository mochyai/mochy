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
 * Resolves the base URL hosting install.sh / install.ps1.
 * GitHub Releases only publish release binaries and SHA256SUMS, so install
 * scripts are fetched from the matching repository branch/tag on raw.githubusercontent.com,
 * while custom or intranet mirrors continue serving scripts beside binaries.
 */
export function resolveClientScriptBaseUrl(dl: string): string {
  const latestMatch = dl.match(
    /^https:\/\/github\.com\/([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+)\/releases\/latest\/download$/i
  )
  if (latestMatch) {
    return `https://raw.githubusercontent.com/${latestMatch[1]}/main/scripts/client`
  }
  const tagMatch = dl.match(
    /^https:\/\/github\.com\/([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+)\/releases\/download\/([A-Za-z0-9_.-]+)$/i
  )
  if (tagMatch) {
    return `https://raw.githubusercontent.com/${tagMatch[1]}/${tagMatch[2]}/scripts/client`
  }
  return dl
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
  const scriptBase = resolveClientScriptBaseUrl(dl)
  if (windows) {
    const scriptUrl = quotePowerShell(`${scriptBase}/install.ps1`)
    return `& ([scriptblock]::Create((irm ${scriptUrl}))) -Server ${quotePowerShell(server)} -DownloadUrl ${quotePowerShell(dl)}`
  }
  const scriptUrl = quotePosixShell(`${scriptBase}/install.sh`)
  return `curl -fsSL ${scriptUrl} | sh -s -- --server ${quotePosixShell(server)} --download-url ${quotePosixShell(dl)}`
}
