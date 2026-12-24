import { nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ToolCallWebFetchView from './ToolCallWebFetchView.vue'
import { webFetchIconCacheBustKey } from './webFetchIconCache'
import type { FriendlyWebFetchView } from './toolCallFriendly'

class MockImage {
  decoding = 'auto'
  height = 0
  naturalHeight = 0
  naturalWidth = 0
  onerror: (() => void) | null = null
  onload: (() => void) | null = null
  width = 0
  private srcValue = ''

  get src(): string {
    return this.srcValue
  }

  set src(value: string) {
    this.srcValue = value
    mockImages.push(this)
  }

  triggerLoad(width: number, height = width): void {
    this.width = width
    this.height = height
    this.naturalWidth = width
    this.naturalHeight = height
    this.onload?.()
  }

  triggerError(): void {
    this.onerror?.()
  }
}

let mockImages: MockImage[] = []

function makeWebFetch(overrides: Partial<FriendlyWebFetchView> = {}): FriendlyWebFetchView {
  return {
    kind: 'web-fetch',
    displayName: '访问网页',
    url: 'https://www.cloudwego.io/docs/eino/',
    host: 'www.cloudwego.io',
    prompt: '',
    title: 'CloudWeGo Eino',
    favicon: '',
    content: 'body',
    excerpt: 'body',
    noContent: false,
    ...overrides,
  }
}

function imageBySrc(srcPart: string): MockImage {
  const image = mockImages.find((item) => item.src.includes(srcPart))
  if (!image) throw new Error(`Missing preloaded image for ${srcPart}`)
  return image
}

describe('ToolCallWebFetchView favicon loading', () => {
  const pixelRatioDescriptor = Object.getOwnPropertyDescriptor(window, 'devicePixelRatio')

  beforeEach(() => {
    mockImages = []
    vi.stubGlobal('Image', MockImage)
    Object.defineProperty(window, 'devicePixelRatio', {
      configurable: true,
      value: 2,
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    if (pixelRatioDescriptor) {
      Object.defineProperty(window, 'devicePixelRatio', pixelRatioDescriptor)
    } else {
      Reflect.deleteProperty(window, 'devicePixelRatio')
    }
  })

  it('shows the frontend-fetched favicon when it loads before backend metadata arrives', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    imageBySrc('cn.cravatar.com/favicon/api/index.php').triggerLoad(32)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('cn.cravatar.com/favicon/api/index.php')
  })

  it('keeps the larger loaded favicon when backend metadata later provides a smaller one', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    imageBySrc('favicon.im/www.cloudwego.io').triggerLoad(64)
    await nextTick()

    const frontendIcon = wrapper.get('img').attributes('src')
    expect(frontendIcon).toContain('favicon.im/www.cloudwego.io')

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-16x16.png',
      }),
    })

    imageBySrc('favicon-16x16.png').triggerLoad(16)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toBe(frontendIcon)
  })

  it('allows a larger backend favicon to replace the frontend-fetched icon', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    imageBySrc('icons.duckduckgo.com/ip3/www.cloudwego.io.ico').triggerLoad(32)
    await nextTick()

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-64x64.png',
      }),
    })

    imageBySrc('favicon-64x64.png').triggerLoad(64)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('favicon-64x64.png')
  })

  it('applies the debug cache-bust key to favicon requests', async () => {
    const cacheBust = ref('test-cache-bust')
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
      global: {
        provide: {
          [webFetchIconCacheBustKey as symbol]: cacheBust,
        },
      },
    })

    imageBySrc('cn.cravatar.com/favicon/api/index.php').triggerLoad(32)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain(
      '__debug_icon_cache_bust=test-cache-bust'
    )
  })
})

describe('ToolCallWebFetchView layout', () => {
  it('places pageName and prompt on one line directly above the excerpt', () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: {
        webFetch: makeWebFetch({
          title: 'Retry & Backoff Guide',
          prompt: '提取指数退避与抖动配置建议',
          excerpt: 'Use truncated exponential backoff with full jitter.',
        }),
      },
    })
    const link = wrapper.get('a')
    const prompt = wrapper.get('[title="提取指数退避与抖动配置建议"]')
    expect(link.text()).toBe('Retry & Backoff Guide')
    expect(prompt.element.parentElement).toBe(link.element.parentElement)
    expect(link.element.parentElement?.textContent).toContain('·')
    expect(wrapper.get('p').text()).toBe('Use truncated exponential backoff with full jitter.')
  })
})
