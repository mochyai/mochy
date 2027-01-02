import { afterEach, describe, expect, it } from 'vitest'
import {
  isDirectSignedTarget,
  parseHttpsOrigin,
  parseSafeHttpUrl,
  preconnectStorageOrigin,
} from './signedUrl'

describe('signedUrl helpers', () => {
  afterEach(() => {
    for (const link of document.head.querySelectorAll('link[rel="preconnect"]')) {
      link.remove()
    }
  })

  it('accepts credential-free http(s) URLs and rejects unsafe schemes or credentials', () => {
    expect(parseSafeHttpUrl('https://storage.example.com/obj?sig=1')).not.toBeNull()
    expect(parseSafeHttpUrl('/api/blob/obj?sig=1')).not.toBeNull()
    expect(parseSafeHttpUrl('javascript:void(0)')).toBeNull()
    expect(parseSafeHttpUrl('https://user:pass@storage.example.com/obj')).toBeNull()
    expect(parseSafeHttpUrl('')).toBeNull()
  })

  it('extracts canonical https origins and rejects non-https or malformed values', () => {
    expect(parseHttpsOrigin(' https://storage.example.com:8443/bucket?x=1 ')).toBe(
      'https://storage.example.com:8443'
    )
    expect(parseHttpsOrigin('http://storage.example.com')).toBe('')
    expect(parseHttpsOrigin('https://user:pass@storage.example.com')).toBe('')
    expect(parseHttpsOrigin('/relative')).toBe('')
    expect(parseHttpsOrigin(null)).toBe('')
  })

  it('distinguishes direct storage targets from proxy, expired, and unsafe targets', () => {
    expect(
      isDirectSignedTarget({
        url: 'https://storage.example.com/obj?sig=1',
        mode: 'direct',
        expiresIn: 60,
      })
    ).toBe(true)
    expect(
      isDirectSignedTarget({
        url: 'https://storage.example.com/obj?sig=1',
        expiresIn: 60,
      })
    ).toBe(true)
    expect(
      isDirectSignedTarget({
        url: '/api/blob/obj?sig=1',
        expiresIn: 60,
      })
    ).toBe(false)
    expect(
      isDirectSignedTarget({
        url: 'https://storage.example.com/obj?sig=1',
        mode: 'proxy',
        expiresIn: 60,
      })
    ).toBe(false)
    expect(
      isDirectSignedTarget({
        url: 'https://storage.example.com/obj?sig=1',
        mode: 'direct',
        expiresIn: 0,
      })
    ).toBe(false)
    expect(
      isDirectSignedTarget({
        url: 'javascript:alert(1)',
        mode: 'direct',
        expiresIn: 60,
      })
    ).toBe(false)
  })

  it('appends a single preconnect link for a valid external https origin and ignores invalid or same-origin inputs', () => {
    preconnectStorageOrigin('')
    preconnectStorageOrigin(undefined)
    preconnectStorageOrigin('http://storage.example.com')
    preconnectStorageOrigin('https://user:pass@storage.example.com')
    preconnectStorageOrigin('/relative/path')
    preconnectStorageOrigin(window.location.origin)
    expect(document.head.querySelectorAll('link[rel="preconnect"]')).toHaveLength(0)

    preconnectStorageOrigin('https://storage.example.com/bucket?x=1')
    preconnectStorageOrigin('https://storage.example.com')
    const links = document.head.querySelectorAll('link[rel="preconnect"]')
    expect(links).toHaveLength(1)
    expect(links[0]?.getAttribute('href')).toBe('https://storage.example.com')
  })
})
