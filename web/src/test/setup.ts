import { ReadableStream } from 'node:stream/web'
import { config } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, vi } from 'vitest'
import { initLocale, setLocalePreference } from '@/shared/i18n'
import { getAppStorageKey, resetAppStorageMigrationForTest } from '@/shared/lib/storage/appStorage'

// jsdom has no web streams, and the vmThreads pool does not leak Node's in.
globalThis.ReadableStream ??= ReadableStream as typeof globalThis.ReadableStream

// Global stub common external components
config.global.stubs = {
  RouterLink: true,
  RouterView: true,
  Teleport: true,
}

// (Re)install mocked browser APIs. Must run in beforeEach because the vitest
// config sets `mockReset: true`, which strips mock IMPLEMENTATIONS before each
// test — leaving e.g. matchMedia() returning undefined and crashing any
// component that reads matchMedia(q).matches (useMediaQuery).
const installBrowserApiMocks = () => {
  if (typeof navigator !== 'undefined') {
    Object.defineProperty(navigator, 'language', {
      configurable: true,
      value: 'zh-CN',
    })
    Object.defineProperty(navigator, 'languages', {
      configurable: true,
      value: ['zh-CN', 'zh'],
    })
  }
  if (typeof window !== 'undefined') {
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    })
  }

  ;(globalThis as unknown as Record<string, unknown>).ResizeObserver = vi
    .fn()
    .mockImplementation(() => ({
      observe: vi.fn(),
      unobserve: vi.fn(),
      disconnect: vi.fn(),
    }))
  ;(globalThis as unknown as Record<string, unknown>).IntersectionObserver = vi
    .fn()
    .mockImplementation(() => ({
      observe: vi.fn(),
      unobserve: vi.fn(),
      disconnect: vi.fn(),
    }))
}

// jsdom has no layout: every box measures 0. The chat list is virtualized and mounts
// nothing for a 0-tall viewport, so its scroller gets a viewport of one screen; rows
// measure 1px and all fit in it, as all rendered before virtualization (a 0px row on
// the viewport's edge is not on screen). A test exercising virtualization gives rows a
// height with setChatLayout().
const nativeOffsetHeight =
  typeof HTMLElement === 'undefined'
    ? undefined
    : Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
const chatLayout = { viewport: 800, row: 1 }
export const setChatLayout = (layout: Partial<typeof chatLayout>) =>
  Object.assign(chatLayout, layout)
const installLayoutMocks = () => {
  chatLayout.viewport = 800
  chatLayout.row = 1
  if (!nativeOffsetHeight?.get) return
  const nativeGet = nativeOffsetHeight.get
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get(this: HTMLElement) {
      if (this.hasAttribute('data-keyboard-scroll')) return chatLayout.viewport
      if (this.classList.contains('chat-share-message-row')) return chatLayout.row
      return nativeGet.call(this)
    },
  })
}

const resetTestLocale = () => {
  if (typeof localStorage !== 'undefined') {
    localStorage.removeItem(getAppStorageKey('locale'))
  }
  initLocale()
  if (typeof navigator === 'undefined') {
    setLocalePreference('zh-CN')
  }
  resetAppStorageMigrationForTest()
}

const stopActivePinia = () => {
  ;(getActivePinia() as { _e?: { stop: () => void } } | undefined)?._e?.stop()
}

// Reset Pinia + reinstall browser API mocks before each test.
beforeEach(() => {
  if (typeof sessionStorage !== 'undefined') sessionStorage.clear()
  stopActivePinia()
  setActivePinia(createPinia())
  installBrowserApiMocks()
  resetTestLocale()
  installLayoutMocks()
})

afterEach(() => {
  stopActivePinia()
  setActivePinia(undefined)
})

// Install once up-front too, for module-load-time access.
installBrowserApiMocks()
resetTestLocale()
installLayoutMocks()
