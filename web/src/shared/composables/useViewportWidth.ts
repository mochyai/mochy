import { onScopeDispose, readonly, ref, type Ref } from 'vue'

const listeners = new Set<() => void>()
const width = ref(typeof window === 'undefined' ? 0 : window.innerWidth)

const handleResize = () => {
  width.value = window.innerWidth
  for (const listener of [...listeners]) {
    listener()
  }
}

/**
 * Subscribe to viewport resize events backed by a single shared `window` listener.
 * The underlying DOM listener attaches when the first subscriber joins and detaches
 * once the last subscriber leaves.
 */
export function subscribeViewportResize(listener: () => void): () => void {
  if (typeof window === 'undefined') return () => {}
  if (listeners.size === 0) {
    window.addEventListener('resize', handleResize)
  }
  listeners.add(listener)
  let active = true
  return () => {
    if (!active) return
    active = false
    listeners.delete(listener)
    if (listeners.size === 0) {
      window.removeEventListener('resize', handleResize)
    }
  }
}

/** Subscribe to viewport resizes for the lifetime of the current Vue effect scope. */
export function onViewportResize(listener: () => void): void {
  const stop = subscribeViewportResize(listener)
  onScopeDispose(stop)
}

/** Reactive viewport innerWidth backed by the shared window resize listener. */
export function useViewportWidth(): Readonly<Ref<number>> {
  if (typeof window !== 'undefined') {
    width.value = window.innerWidth
    onViewportResize(() => {})
  }
  return readonly(width)
}
