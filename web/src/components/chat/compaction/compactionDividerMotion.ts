import { MOTION } from '@/shared/motion/tokens'

// Live arrival of the compaction divider, played after its row starts opening in layout:
// the label fades in, then the lines draw outward from it. History renders it statically.
export function revealCompactionDivider(row: Element) {
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
  row.querySelector('[data-cd-label]')?.animate?.([{ opacity: 0 }, { opacity: 1 }], {
    duration: MOTION.fade.duration,
    delay: 120,
    easing: MOTION.fade.easing,
    fill: 'backwards',
  })
  for (const line of row.querySelectorAll('[data-cd-line]')) {
    line.animate?.([{ transform: 'scaleX(0)' }, { transform: 'scaleX(1)' }], {
      duration: MOTION.layout.duration,
      delay: 160,
      easing: MOTION.layout.easing,
      fill: 'backwards',
    })
  }
}
