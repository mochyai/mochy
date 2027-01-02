// Synchronous pure-JS SHA-256 (FIPS 180-4) with incremental streaming support
// so hashing works in bounded memory and without crypto.subtle in non-HTTPS
// contexts and jsdom tests.

const K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
])

const encoder = new TextEncoder()
const SHA256_CHUNK_BYTES = 4 << 20

const rotr = (value: number, shift: number): number => (value >>> shift) | (value << (32 - shift))

export interface Sha256Hasher {
  update(chunk: Uint8Array): void
  digest(): string
}

export function createSha256Hasher(): Sha256Hasher {
  let h0 = 0x6a09e667
  let h1 = 0xbb67ae85
  let h2 = 0x3c6ef372
  let h3 = 0xa54ff53a
  let h4 = 0x510e527f
  let h5 = 0x9b05688c
  let h6 = 0x1f83d9ab
  let h7 = 0x5be0cd19

  const w = new Uint32Array(64)
  const tail = new Uint8Array(64)
  let tailLen = 0
  let totalBytes = 0

  const compress = (block: Uint8Array, offset: number) => {
    for (let i = 0; i < 16; i++) {
      const j = offset + i * 4
      w[i] =
        (((block[j] ?? 0) << 24) |
          ((block[j + 1] ?? 0) << 16) |
          ((block[j + 2] ?? 0) << 8) |
          (block[j + 3] ?? 0)) >>>
        0
    }
    for (let i = 16; i < 64; i++) {
      const w15 = w[i - 15] ?? 0
      const w2 = w[i - 2] ?? 0
      const s0 = rotr(w15, 7) ^ rotr(w15, 18) ^ (w15 >>> 3)
      const s1 = rotr(w2, 17) ^ rotr(w2, 19) ^ (w2 >>> 10)
      w[i] = ((w[i - 16] ?? 0) + s0 + (w[i - 7] ?? 0) + s1) >>> 0
    }

    let a = h0
    let b = h1
    let c = h2
    let d = h3
    let e = h4
    let f = h5
    let g = h6
    let h = h7

    for (let i = 0; i < 64; i++) {
      const s1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)
      const ch = (e & f) ^ (~e & g)
      const temp1 = (h + s1 + ch + (K[i] ?? 0) + (w[i] ?? 0)) >>> 0
      const s0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)
      const maj = (a & b) ^ (a & c) ^ (b & c)
      const temp2 = (s0 + maj) >>> 0

      h = g
      g = f
      f = e
      e = (d + temp1) >>> 0
      d = c
      c = b
      b = a
      a = (temp1 + temp2) >>> 0
    }

    h0 = (h0 + a) >>> 0
    h1 = (h1 + b) >>> 0
    h2 = (h2 + c) >>> 0
    h3 = (h3 + d) >>> 0
    h4 = (h4 + e) >>> 0
    h5 = (h5 + f) >>> 0
    h6 = (h6 + g) >>> 0
    h7 = (h7 + h) >>> 0
  }

  const update = (chunk: Uint8Array) => {
    if (chunk.byteLength === 0) return
    totalBytes += chunk.byteLength
    let offset = 0
    if (tailLen > 0) {
      const take = Math.min(64 - tailLen, chunk.byteLength)
      tail.set(chunk.subarray(0, take), tailLen)
      tailLen += take
      offset += take
      if (tailLen === 64) {
        compress(tail, 0)
        tailLen = 0
      }
    }
    while (offset + 64 <= chunk.byteLength) {
      compress(chunk, offset)
      offset += 64
    }
    if (offset < chunk.byteLength) {
      tail.set(chunk.subarray(offset), 0)
      tailLen = chunk.byteLength - offset
    }
  }

  const digest = (): string => {
    const finalBlock = new Uint8Array(tailLen < 56 ? 64 : 128)
    finalBlock.set(tail.subarray(0, tailLen), 0)
    finalBlock[tailLen] = 0x80
    const view = new DataView(finalBlock.buffer)
    view.setUint32(finalBlock.length - 8, Math.floor(totalBytes / 0x20000000), false)
    view.setUint32(finalBlock.length - 4, (totalBytes << 3) >>> 0, false)
    compress(finalBlock, 0)
    if (finalBlock.length === 128) {
      compress(finalBlock, 64)
    }
    return [h0, h1, h2, h3, h4, h5, h6, h7].map((n) => n.toString(16).padStart(8, '0')).join('')
  }

  return { update, digest }
}

export function sha256Bytes(bytes: Uint8Array): string {
  const hasher = createSha256Hasher()
  hasher.update(bytes)
  return hasher.digest()
}

export function sha256Hex(input: string): string {
  return sha256Bytes(encoder.encode(input))
}

// Blob.arrayBuffer is missing from older WebKit and from jsdom; FileReader reads the same bytes.
export function readBlobBuffer(file: Blob): Promise<ArrayBuffer> {
  if (typeof file.arrayBuffer === 'function') return file.arrayBuffer()
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result as ArrayBuffer)
    reader.onerror = () => reject(reader.error ?? new Error('read failed'))
    reader.readAsArrayBuffer(file)
  })
}

export async function digestSha256Buffer(buffer: ArrayBuffer): Promise<string> {
  if (typeof crypto !== 'undefined' && crypto.subtle) {
    try {
      const digest = await crypto.subtle.digest('SHA-256', buffer)
      return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('')
    } catch {
      // Fallback to pure JS in non-secure or restricted environments.
    }
  }
  return sha256Bytes(new Uint8Array(buffer))
}

export async function sha256File(file: Blob): Promise<string> {
  if (file.size <= SHA256_CHUNK_BYTES) {
    const buffer = await readBlobBuffer(file)
    return digestSha256Buffer(buffer)
  }
  const hasher = createSha256Hasher()
  for (let offset = 0; offset < file.size; offset += SHA256_CHUNK_BYTES) {
    const buffer = await readBlobBuffer(file.slice(offset, offset + SHA256_CHUNK_BYTES))
    hasher.update(new Uint8Array(buffer))
  }
  return hasher.digest()
}
