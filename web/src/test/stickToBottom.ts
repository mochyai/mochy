import { afterEach, beforeEach, vi } from 'vitest'
import { defineComponent, h, inject, shallowRef, type Ref } from 'vue'
import { mount } from '@vue/test-utils'
import {
  captureBottomAnchorKey,
  detachFromBottomKey,
  useStickToBottom,
  type UseStickToBottomResult,
} from '@/components/chat/messageBubble/useStickToBottom'

// ---------------------------------------------------------------------------
// Controllable RAF — tests drive frames manually.
// ---------------------------------------------------------------------------
let rafCallbacks = new Map<number, (ts: number) => void>()
let nextRafId = 0
let clock = 0

export const flushFrame = () => {
  clock += 16
  const pending = rafCallbacks
  rafCallbacks = new Map()
  pending.forEach((cb) => cb(clock))
}

/** Frames run only on flushFrame, for every test of the file that calls this. */
export function useManualFrames() {
  beforeEach(() => {
    rafCallbacks = new Map()
    nextRafId = 0
    clock = 0
    vi.stubGlobal('requestAnimationFrame', ((cb: (ts: number) => void) => {
      const id = ++nextRafId
      rafCallbacks.set(id, cb)
      return id
    }) as typeof requestAnimationFrame)
    vi.stubGlobal('cancelAnimationFrame', (id: number) => {
      rafCallbacks.delete(id)
    })
  })

  afterEach(() => {
    rafCallbacks.clear()
    vi.unstubAllGlobals()
  })
}

// ---------------------------------------------------------------------------
// Fake scrollable element: tracks scrollTop writes and a scroll listener.
// ---------------------------------------------------------------------------
export interface FakeEl {
  scrollTop: number
  scrollHeight: number
  clientHeight: number
  scrollRangeFraction: number
  style: { overflowY: string }
  writes: number[]
  scrollToCalls: Array<{ top: number; behavior?: string }>
  _listener: (() => void) | null
  inputListeners: Map<string, Set<(event: Event) => void>>
  addEventListener: (type: string, fn: (event: Event) => void) => void
  removeEventListener: (type: string, fn: (event: Event) => void) => void
  scrollTo: (o: { top: number; behavior?: string }) => void
  /** Simulate the browser firing a scroll event for the current scrollTop. */
  fireScroll: () => void
  /** Simulate a user input event (wheel, touchstart, pointerdown...) on `target`. */
  fireInput: (type: string, target?: unknown, init?: Record<string, unknown>) => void
  /** Simulate a manual scroll: input event first, then the resulting scroll. */
  userScroll: (top: number) => void
}

export function makeEl(scrollHeight = 1000, clientHeight = 500, scrollTop = 500): FakeEl {
  const el: FakeEl = {
    scrollTop,
    scrollHeight,
    clientHeight,
    scrollRangeFraction: 0,
    style: { overflowY: '' },
    writes: [],
    scrollToCalls: [],
    _listener: null,
    inputListeners: new Map(),
    addEventListener(type, fn) {
      if (type === 'scroll') this._listener = fn as () => void
      else this.inputListeners.set(type, (this.inputListeners.get(type) ?? new Set()).add(fn))
    },
    removeEventListener(type, fn) {
      if (type === 'scroll') this._listener = null
      else this.inputListeners.get(type)?.delete(fn)
    },
    fireInput(type, target = el, init = {}) {
      const event = {
        type,
        target,
        pointerType: 'mouse',
        button: 0,
        pointerId: 1,
        clientX: 0,
        clientY: 100,
        touches: [{ clientY: 100 }],
        ...init,
      } as unknown as Event
      this.inputListeners.get(type)?.forEach((fn) => fn(event))
    },
    userScroll(top) {
      this.fireInput('wheel', el, { deltaY: top - this.scrollTop || 1 })
      this.scrollTop = top
      this.fireScroll()
    },
    scrollTo(o) {
      this.scrollToCalls.push(o)
      this.scrollTop = o.top
    },
    fireScroll() {
      this._listener?.()
    },
  }
  // Intercept scrollTop assignments to record programmatic writes.
  let _top = scrollTop
  Object.defineProperty(el, 'scrollTop', {
    get: () => _top,
    set: (v: number) => {
      _top = Math.max(0, Math.min(v, el.scrollHeight - el.clientHeight + el.scrollRangeFraction))
      el.writes.push(_top)
    },
  })
  return el
}

/** useStickToBottom on `el`, with what it provides to the rows inside it. */
export function mountStickToBottom(
  el: FakeEl,
  isGenerating: Ref<boolean>,
  isMobile: Ref<boolean>,
  followRoom = 0,
  followsGrowth?: () => boolean,
  followRows?: () => ArrayLike<Element>
) {
  let api!: UseStickToBottomResult
  let captureAnchor!: () => () => void
  let detach!: () => void
  const Child = defineComponent({
    setup() {
      captureAnchor = inject(captureBottomAnchorKey, () => () => {})
      detach = inject(detachFromBottomKey, () => {})
      return () => null
    },
  })
  const Comp = defineComponent({
    setup() {
      // A template ref holds the raw element (DOM nodes are never proxied).
      const scrollRef = shallowRef(el as unknown as HTMLElement)
      api = useStickToBottom({
        scrollRef,
        isGenerating,
        isMobile,
        followRoom,
        followsGrowth,
        followRows,
      })
      return () => h(Child)
    },
  })
  const wrapper = mount(Comp)
  return { api, wrapper, captureAnchor, detach }
}
