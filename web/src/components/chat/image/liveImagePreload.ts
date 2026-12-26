import { onAccountReset } from '@/shared/lib/accountReset'

/**
 * A picture that arrives while its reply is being made takes its place once its bytes are
 * fetched and decoded, at its own size. Laid out before then, it sits in a 48px frame and
 * jumps to its size when the bytes land, and the placeholder it replaced collapses to that
 * frame in between: near the bottom of a conversation that pinned view lurches twice.
 * Pictures from history never come here; they load lazily, as any image does.
 */
export interface ImageSize {
  width: number
  height: number
}

// Network pictures decoded here, for a row that remounts while its turn still runs. Inline
// ones (data:, blob:) are not kept: such a URL is the picture's bytes, often megabytes.
const MAX_KEPT = 64
const kept = new Map<string, ImageSize>()
const decoding = new Map<string, Promise<ImageSize | null>>()
let accountEpoch = 0

const keeps = (src: string) => !/^(data|blob):/i.test(src)

function keep(src: string, size: ImageSize) {
  if (!keeps(src)) return
  kept.delete(src)
  kept.set(src, size)
  if (kept.size > MAX_KEPT) {
    const oldest = kept.keys().next().value
    if (oldest !== undefined) kept.delete(oldest)
  }
}

/**
 * The picture's natural size once decoded: at once when that is known, else a promise.
 * null when it cannot be decoded ahead (no HTMLImageElement.decode) or the decode failed:
 * the picture then loads in place like any other, and a failed load shows its own error.
 * A failure is not remembered, so the next request tries again.
 */
export function decodeLiveImage(src: string): ImageSize | null | Promise<ImageSize | null> {
  const known = kept.get(src)
  if (known) return known
  if (typeof HTMLImageElement === 'undefined' || !HTMLImageElement.prototype.decode) return null
  const pending = decoding.get(src)
  if (pending) return pending
  const epoch = accountEpoch
  const img = new Image()
  img.decoding = 'async'
  img.src = src
  const done = img
    .decode()
    .then(
      () => {
        const size = { width: img.naturalWidth, height: img.naturalHeight }
        if (epoch === accountEpoch) keep(src, size)
        return size
      },
      () => null
    )
    .finally(() => {
      if (decoding.get(src) === done) decoding.delete(src)
    })
  decoding.set(src, done)
  return done
}

/** Forgets every picture: on account reset and in tests. */
export function resetLiveImages() {
  accountEpoch++
  kept.clear()
  decoding.clear()
}

onAccountReset(resetLiveImages)
