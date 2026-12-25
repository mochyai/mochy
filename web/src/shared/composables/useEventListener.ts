import { isRef, onBeforeUnmount, onMounted, watch, type Ref } from 'vue'

type MaybeRef<T> = T | Ref<T>
type MaybeTarget<T extends EventTarget> =
  | MaybeRef<T | null | undefined>
  | (() => T | null | undefined)

/**
 * 在 Vue 生命周期里安全地绑定/解绑事件监听。
 *
 * - 默认在 onMounted 时绑定，onBeforeUnmount 时自动解绑
 * - target 如果是 ref，会在 ref 变化时自动重新绑定
 * - target 如果是函数，只会在 mounted 时取一次（适合 () => document 这种 SSR 安全写法）
 */
export function useEventListener<E extends Event = Event, T extends EventTarget = EventTarget>(
  target: MaybeTarget<T>,
  type: string,
  handler: (event: E) => void,
  options?: boolean | AddEventListenerOptions
): { stop: () => void } {
  let cleanup: (() => void) | undefined
  let stopWatch: (() => void) | undefined
  let stopped = false

  const unbind = () => {
    if (cleanup) {
      cleanup()
      cleanup = undefined
    }
  }

  const stop = () => {
    stopped = true
    if (stopWatch) {
      stopWatch()
      stopWatch = undefined
    }
    unbind()
  }

  const bind = (resolvedTarget: T | null | undefined) => {
    unbind()
    if (!resolvedTarget) return

    resolvedTarget.addEventListener(type, handler as EventListener, options)
    cleanup = () => {
      resolvedTarget.removeEventListener(type, handler as EventListener, options)
    }
  }

  onMounted(() => {
    if (stopped) return
    if (typeof target === 'function') {
      bind(target())
      return
    }

    if (isRef(target)) {
      stopWatch = watch(
        target,
        (newTarget) => {
          bind(newTarget as T | null | undefined)
        },
        { immediate: true }
      )
      return
    }

    bind(target as T | null | undefined)
  })

  onBeforeUnmount(() => {
    stop()
  })

  return { stop }
}
