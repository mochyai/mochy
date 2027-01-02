import { describe, expect, it } from 'vitest'
import { createSha256Hasher, sha256File, sha256Hex } from './sha256'

describe('sha256Hex', () => {
  it('matches standard FIPS 180-4 test vectors', () => {
    expect(sha256Hex('')).toBe('e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855')
    expect(sha256Hex('abc')).toBe(
      'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'
    )
    expect(sha256Hex('abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq')).toBe(
      '248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1'
    )
  })

  it('handles block boundary lengths and multibyte UTF-8 text', () => {
    // 55, 56, 63, 64, 65 bytes exercise single-block vs padded two-block boundaries.
    expect(sha256Hex('a'.repeat(55))).toBe(
      '9f4390f8d30c2dd92ec9f095b65e2b9ae9b0a925a5258e241c9f1e910f734318'
    )
    expect(sha256Hex('a'.repeat(56))).toBe(
      'b35439a4ac6f0948b6d6f9e3c6af0f5f590ce20f1bde7090ef7970686ec6738a'
    )
    expect(sha256Hex('a'.repeat(64))).toBe(
      'ffe054fe7ae0cb6dc65c3af9b61d5209f439851db43d0ba5997337df154668eb'
    )
    expect(sha256Hex('你是一个有帮助的助手')).toBe(
      'eadbff13cd97e211aa2e1d841dca11129196d49ac01b3a0a69a0d634e781fb11'
    )
    expect(sha256Hex('🚀🎉\nline2')).toBe(
      '5000d92461f42d8a4c22338d889498fea18af6040ffb628f5fd6704e3e30f3b2'
    )
  })

  it('streams incremental chunks across arbitrary block boundaries identically to one-shot sha256Hex', () => {
    const encoder = new TextEncoder()
    const payload = 'abcdefghij'.repeat(13) + 'tail'
    const bytes = encoder.encode(payload)
    const hasher = createSha256Hasher()
    for (const [start, end] of [
      [0, 3],
      [3, 63],
      [63, 64],
      [64, 127],
      [127, bytes.length],
    ] as const) {
      hasher.update(bytes.subarray(start, end))
    }
    expect(hasher.digest()).toBe(sha256Hex(payload))
  })
})

describe('sha256File', () => {
  const abc = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'

  it('hashes a blob', async () => {
    expect(await sha256File(new Blob(['abc']))).toBe(abc)
  })

  it('reads a blob through FileReader where Blob.arrayBuffer is missing', async () => {
    const blob = new Blob(['abc'])
    Object.defineProperty(blob, 'arrayBuffer', { value: undefined })
    expect(await sha256File(blob)).toBe(abc)
  })
})
