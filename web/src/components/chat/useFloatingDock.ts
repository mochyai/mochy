import { onBeforeUnmount, watch, type Ref } from 'vue'

/** The composer floats over the conversation, so the scroll area reserves its
 * height instead of ending above it. Publishes two sizes on `host`:
 * `--dock-height` (whole dock: activity row + composer) and `--composer-height`
 * (the composer alone, where messages finish fading out).
 * A growing composer keeps a pinned conversation pinned via `onResize`. */
export function useFloatingDock(
  dock: Ref<HTMLElement | null>,
  host: Ref<HTMLElement | null>,
  composer: () => HTMLElement | null | undefined,
  onResize: () => void,
  active?: Ref<boolean>
) {
  let observer: ResizeObserver | undefined
  let dockHeight = -1
  let composerHeight = -1

  function clear() {
    dockHeight = composerHeight = -1
    host.value?.style.removeProperty('--dock-height')
    host.value?.style.removeProperty('--composer-height')
  }

  function measure() {
    if (active && !active.value) return
    const root = dock.value
    const target = host.value
    if (!root || !target) return
    const nextDock = Math.round(root.offsetHeight)
    const input = composer()
    const nextComposer = input ? Math.round(nextDock - input.offsetTop) : nextDock
    if (nextDock === dockHeight && nextComposer === composerHeight) return
    const first = dockHeight < 0
    dockHeight = nextDock
    composerHeight = nextComposer
    target.style.setProperty('--dock-height', `${nextDock}px`)
    target.style.setProperty('--composer-height', `${nextComposer}px`)
    if (!first) onResize()
  }

  watch(
    [dock, () => (active ? active.value : true)],
    ([root, isActive]) => {
      observer?.disconnect()
      observer = undefined
      if (!root || !isActive) {
        clear()
        return
      }
      dockHeight = composerHeight = -1
      measure()
      if (typeof ResizeObserver === 'undefined') return
      observer = new ResizeObserver(measure)
      observer.observe(root)
    },
    { flush: 'post' }
  )

  onBeforeUnmount(() => observer?.disconnect())
}
