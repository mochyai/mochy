import { describe, expect, it } from 'vitest'
import {
  buildInstallCommand,
  normalizePairingUrl,
  quotePosixShell,
  quotePowerShell,
  resolveClientScriptBaseUrl,
} from './installCommand'

describe('installCommand', () => {
  it('accepts valid http/https URLs and trims trailing slashes', () => {
    expect(normalizePairingUrl('https://dl.example.com/mochy/latest/')).toBe(
      'https://dl.example.com/mochy/latest'
    )
    expect(normalizePairingUrl('http://127.0.0.1:8080/')).toBe('http://127.0.0.1:8080')
  })

  it('rejects unsafe schemes, whitespace, control characters, credentials, queries, and fragments', () => {
    for (const bad of [
      '',
      'javascript:alert(1)',
      'file:///etc/passwd',
      'data:text/plain,hi',
      'ftp://dl.example.com/mochy',
      'https://dl.example.com/path with space',
      'https://dl.example.com/path\nwhoami',
      'https://dl.example.com/path\r\nid',
      'https://dl.example.com/path\tid',
      'https://user:pass@dl.example.com/mochy',
      'https://dl.example.com/mochy?x=1',
      'https://dl.example.com/mochy?',
      'https://dl.example.com/mochy#frag',
      'https://dl.example.com/mochy#',
      'not-a-url',
    ]) {
      expect(normalizePairingUrl(bad), bad).toBeNull()
    }
  })

  it('quotes POSIX shell and PowerShell arguments safely, including embedded single quotes', () => {
    expect(quotePosixShell("https://dl.example.com/a'b;id")).toBe(
      "'https://dl.example.com/a'\\''b;id'"
    )
    expect(quotePowerShell("https://dl.example.com/a'b;$(whoami)")).toBe(
      "'https://dl.example.com/a''b;$(whoami)'"
    )
  })

  it('builds single-quoted POSIX and PowerShell install commands and neutralizes metacharacters', () => {
    const dl = "https://dl.example.com/r'e;id$(x)`y`"
    const srv = 'https://app.example.com:8443'

    const posix = buildInstallCommand(dl, srv, false)
    expect(posix).toBe(
      "curl -fsSL 'https://dl.example.com/r'\\''e;id$(x)%60y%60/install.sh' | sh -s -- --server 'https://app.example.com:8443' --download-url 'https://dl.example.com/r'\\''e;id$(x)%60y%60'"
    )

    const ps = buildInstallCommand(dl, srv, true)
    expect(ps).toBe(
      "& ([scriptblock]::Create((irm 'https://dl.example.com/r''e;id$(x)%60y%60/install.ps1'))) -Server 'https://app.example.com:8443' -DownloadUrl 'https://dl.example.com/r''e;id$(x)%60y%60'"
    )
  })

  it('percent-encodes Unicode curly quotes in URLs so PowerShell cannot terminate the single-quoted literal', () => {
    const dl = 'https://dl.example.com/a\u2019;calc'
    const ps = buildInstallCommand(dl, 'https://app.example.com', true)
    expect(ps).not.toBeNull()
    expect(ps).not.toContain('\u2019')
    expect(ps).toContain('%E2%80%99')
  })

  it('resolves GitHub Releases download URLs to raw.githubusercontent.com scripts while preserving --download-url', () => {
    const latestDl = 'https://github.com/mochyai/mochy/releases/latest/download'
    expect(resolveClientScriptBaseUrl(latestDl)).toBe(
      'https://raw.githubusercontent.com/mochyai/mochy/main/scripts/client'
    )
    expect(buildInstallCommand(latestDl, 'https://app.example.com', false)).toBe(
      "curl -fsSL 'https://raw.githubusercontent.com/mochyai/mochy/main/scripts/client/install.sh' | sh -s -- --server 'https://app.example.com' --download-url 'https://github.com/mochyai/mochy/releases/latest/download'"
    )
    expect(buildInstallCommand(latestDl, 'https://app.example.com', true)).toBe(
      "& ([scriptblock]::Create((irm 'https://raw.githubusercontent.com/mochyai/mochy/main/scripts/client/install.ps1'))) -Server 'https://app.example.com' -DownloadUrl 'https://github.com/mochyai/mochy/releases/latest/download'"
    )

    const taggedDl = 'https://github.com/mochyai/mochy/releases/download/v0.7.3'
    expect(resolveClientScriptBaseUrl(taggedDl)).toBe(
      'https://raw.githubusercontent.com/mochyai/mochy/v0.7.3/scripts/client'
    )
    expect(buildInstallCommand(taggedDl, 'https://app.example.com', false)).toBe(
      "curl -fsSL 'https://raw.githubusercontent.com/mochyai/mochy/v0.7.3/scripts/client/install.sh' | sh -s -- --server 'https://app.example.com' --download-url 'https://github.com/mochyai/mochy/releases/download/v0.7.3'"
    )
    expect(buildInstallCommand(taggedDl, 'https://app.example.com', true)).toBe(
      "& ([scriptblock]::Create((irm 'https://raw.githubusercontent.com/mochyai/mochy/v0.7.3/scripts/client/install.ps1'))) -Server 'https://app.example.com' -DownloadUrl 'https://github.com/mochyai/mochy/releases/download/v0.7.3'"
    )

    const customMirror = 'https://mirror.example.com/mochy/client'
    expect(resolveClientScriptBaseUrl(customMirror)).toBe(customMirror)
    expect(buildInstallCommand(customMirror, 'https://app.example.com', false)).toBe(
      "curl -fsSL 'https://mirror.example.com/mochy/client/install.sh' | sh -s -- --server 'https://app.example.com' --download-url 'https://mirror.example.com/mochy/client'"
    )
    expect(buildInstallCommand(customMirror, 'https://app.example.com', true)).toBe(
      "& ([scriptblock]::Create((irm 'https://mirror.example.com/mochy/client/install.ps1'))) -Server 'https://app.example.com' -DownloadUrl 'https://mirror.example.com/mochy/client'"
    )
  })

  it('returns null when either downloadUrl or serverUrl fails validation', () => {
    expect(buildInstallCommand('javascript:alert(1)', 'https://app.example.com', false)).toBeNull()
    expect(
      buildInstallCommand('https://dl.example.com', 'https://app.example.com;id\n', true)
    ).toBeNull()
  })
})
