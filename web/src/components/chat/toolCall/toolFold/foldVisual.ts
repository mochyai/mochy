import type { CSSProperties } from 'vue'

/**
 * Smooth S-curve opacity mask fading text into a soft fold pocket before the clip edge.
 * Returns an empty object once fully open (`edge >= 1`).
 */
export function foldMaskStyle(
  edge: number,
  options: { pin?: 'top' | 'bottom'; depth?: string } = {}
): CSSProperties {
  if (edge >= 1) return {}
  const direction = options.pin === 'bottom' ? 'to top' : 'to bottom'
  const depth = options.depth ?? '1.3rem'
  const e = edge
  const s1 = +(0.78 + 0.22 * e).toFixed(3)
  const s2 = +(0.32 + 0.68 * e).toFixed(3)
  const s3 = +e.toFixed(3)
  const gradient = `linear-gradient(${direction}, black calc(100% - ${depth}), rgb(0 0 0 / ${s1}) calc(100% - 0.65 * ${depth}), rgb(0 0 0 / ${s2}) calc(100% - 0.3 * ${depth}), rgb(0 0 0 / ${s3}) 100%)`
  return { maskImage: gradient, WebkitMaskImage: gradient }
}

/** Opacity style for the single-sided `.tool-fold-pocket` shadow, inverted from `edge`. */
export function foldPocketStyle(edge: number): CSSProperties {
  return { opacity: String(+(1 - edge).toFixed(3)) }
}
