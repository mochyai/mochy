// @vitest-environment node
import { describe, expect, it, vi } from 'vitest'
import { sha256File } from '@/shared/lib/sha256'
import { runPool } from './pool'
import { hashFile } from './hashFile'

describe('runPool', () => {
  it('runs every item with bounded concurrency and survives failures', async () => {
    let inFlight = 0
    let peak = 0
    const seen: number[] = []
    await runPool([1, 2, 3, 4, 5, 6, 7], 3, async (n) => {
      inFlight++
      peak = Math.max(peak, inFlight)
      await new Promise((r) => setTimeout(r, 2))
      inFlight--
      if (n === 2) throw new Error('boom')
      seen.push(n)
    })
    expect(peak).toBe(3)
    expect(seen.sort()).toEqual([1, 3, 4, 5, 6, 7])
  })

  it('handles empty input', async () => {
    await expect(runPool([], 4, async () => undefined)).resolves.toBeUndefined()
  })
})

describe('hashFile', () => {
  it('computes md5 and sha256 in a single chunked pass for empty, small, split, and multi-chunk files', async () => {
    expect(await hashFile(new Blob([]))).toEqual({
      md5: 'd41d8cd98f00b204e9800998ecf8427e',
      sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
    })
    expect(await hashFile(new Blob(['hello']))).toEqual({
      md5: '5d41402abc4b2a76b9719d911017c592',
      sha256: '2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824',
    })

    const big = new Uint8Array(9 << 20).fill(97)
    const blob = new Blob([big])
    const sliceSpy = vi.spyOn(blob, 'slice')
    const digests = await hashFile(blob)
    expect(sliceSpy).toHaveBeenCalledTimes(3)
    expect(digests.md5).toMatch(/^[0-9a-f]{32}$/)
    const split = await hashFile(new Blob([big.subarray(0, 5), big.subarray(5)]))
    expect(digests).toEqual(split)
    expect(digests.sha256).toBe(await sha256File(new Blob([big])))
  })
})
