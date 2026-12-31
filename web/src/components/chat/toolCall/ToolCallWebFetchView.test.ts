import { nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { installMockImage, type MockImageController } from '@/test/mockImage'
import ToolCallWebFetchView from './ToolCallWebFetchView.vue'
import { webFetchIconCacheBustKey } from './webFetchIconCache'
import type { FriendlyWebFetchView } from './toolCallFriendly'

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

describe('ToolCallWebFetchView favicon loading', () => {
  const pixelRatioDescriptor = Object.getOwnPropertyDescriptor(window, 'devicePixelRatio')
  let mockImage: MockImageController

  beforeEach(() => {
    mockImage = installMockImage()
    Object.defineProperty(window, 'devicePixelRatio', {
      configurable: true,
      value: 2,
    })
  })

  afterEach(() => {
    mockImage.restore()
    if (pixelRatioDescriptor) {
      Object.defineProperty(window, 'devicePixelRatio', pixelRatioDescriptor)
    } else {
      Reflect.deleteProperty(window, 'devicePixelRatio')
    }
  })

  it('renders the local Globe fallback when both favicon and host are empty', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch({ host: '', favicon: '' }) },
    })
    await nextTick()

    expect(mockImage.mockImages).toHaveLength(0)
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('svg').exists()).toBe(true)
  })

  it('loads the backend-provided favicon when present and falls back to Globe on error', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: {
        webFetch: makeWebFetch({
          favicon: 'https://www.cloudwego.io/favicons/favicon-32x32.png',
        }),
      },
    })

    mockImage.imageBySrc('favicon-32x32.png').triggerLoad(32)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain('favicon-32x32.png')

    mockImage.imageBySrc('favicon-32x32.png').triggerError()
    await nextTick()
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('svg').exists()).toBe(true)
  })

  it('replaces the icon when backend metadata provides a new favicon', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: {
        webFetch: makeWebFetch({
          favicon: 'https://www.cloudwego.io/favicons/favicon-16x16.png',
        }),
      },
    })

    mockImage.imageBySrc('favicon-16x16.png').triggerLoad(16)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain('favicon-16x16.png')

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-64x64.png',
      }),
    })

    mockImage.imageBySrc('favicon-64x64.png').triggerLoad(64)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('favicon-64x64.png')
  })

  it('shows cravatar before backend metadata arrives', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    mockImage.imageBySrc('cn.cravatar.com/favicon/api/index.php').triggerLoad(32)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('cn.cravatar.com/favicon/api/index.php')
  })

  it('keeps a 64px favicon.im icon when backend metadata later gives a 16px icon', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    mockImage.imageBySrc('favicon.im/www.cloudwego.io').triggerLoad(64)
    await nextTick()

    const frontendIcon = wrapper.get('img').attributes('src')
    expect(frontendIcon).toContain('favicon.im/www.cloudwego.io')

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-16x16.png',
      }),
    })

    mockImage.imageBySrc('favicon-16x16.png').triggerLoad(16)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toBe(frontendIcon)
  })

  it('upgrades a 32px duckduckgo icon when backend metadata later gives a 64px icon', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    mockImage.imageBySrc('icons.duckduckgo.com/ip3/www.cloudwego.io.ico').triggerLoad(32)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain(
      'icons.duckduckgo.com/ip3/www.cloudwego.io.ico'
    )

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-64x64.png',
      }),
    })

    mockImage.imageBySrc('favicon-64x64.png').triggerLoad(64)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('favicon-64x64.png')
  })

  it('upgrades a 32px duckduckgo icon when backend metadata later gives an svg icon', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    mockImage.imageBySrc('icons.duckduckgo.com/ip3/www.cloudwego.io.ico').triggerLoad(32)
    await nextTick()

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicon.svg',
      }),
    })

    mockImage.imageBySrc('favicon.svg').triggerLoad(16)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain('favicon.svg')
  })

  it('falls back to a loaded aggregator icon when a winning backend favicon errors or changes to a broken URL', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    mockImage.imageBySrc('icons.duckduckgo.com/ip3/www.cloudwego.io.ico').triggerLoad(32)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain(
      'icons.duckduckgo.com/ip3/www.cloudwego.io.ico'
    )

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-64x64.png',
      }),
    })

    mockImage.imageBySrc('favicon-64x64.png').triggerLoad(64)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain('favicon-64x64.png')

    await wrapper.get('img').trigger('error')
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain(
      'icons.duckduckgo.com/ip3/www.cloudwego.io.ico'
    )

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-96x96.png',
      }),
    })
    mockImage.imageBySrc('favicon-96x96.png').triggerLoad(96)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain('favicon-96x96.png')

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/broken.png',
      }),
    })
    mockImage.imageBySrc('broken.png').triggerError()
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toContain(
      'icons.duckduckgo.com/ip3/www.cloudwego.io.ico'
    )
  })

  it('ignores a stale error from an earlier request when favicon switches A -> B -> A', async () => {
    const faviconA = 'https://www.cloudwego.io/favicons/a.png'
    const faviconB = 'https://www.cloudwego.io/favicons/b.png'

    const wrapper = mount(ToolCallWebFetchView, {
      props: {
        webFetch: makeWebFetch({ favicon: faviconA }),
      },
    })

    const firstA = mockImage.imageBySrc('favicons/a.png')

    await wrapper.setProps({
      webFetch: makeWebFetch({ favicon: faviconB }),
    })
    await wrapper.setProps({
      webFetch: makeWebFetch({ favicon: faviconA }),
    })

    const aRequests = mockImage.imagesBySrc('favicons/a.png')
    expect(aRequests).toHaveLength(2)
    const secondA = aRequests[1]!
    expect(secondA).not.toBe(firstA)

    secondA.triggerLoad(64)
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toBe(faviconA)

    firstA.triggerError()
    await nextTick()
    expect(wrapper.get('img').attributes('src')).toBe(faviconA)
  })

  it('applies the debug cache-bust key to favicon requests', async () => {
    const cacheBust = ref('test-cache-bust')
    const wrapper = mount(ToolCallWebFetchView, {
      props: {
        webFetch: makeWebFetch({
          favicon: 'https://www.cloudwego.io/favicons/favicon-32x32.png',
        }),
      },
      global: {
        provide: {
          [webFetchIconCacheBustKey as symbol]: cacheBust,
        },
      },
    })

    expect(mockImage.imageBySrc('cn.cravatar.com/favicon/api/index.php').src).toContain(
      '__debug_icon_cache_bust=test-cache-bust'
    )
    mockImage.imageBySrc('favicon-32x32.png').triggerLoad(32)
    await nextTick()

    expect(wrapper.get('img').attributes('src')).toContain(
      '__debug_icon_cache_bust=test-cache-bust'
    )
  })

  it('sets no-referrer on preloaded images and only preloads the new favicon when metadata arrives', async () => {
    const wrapper = mount(ToolCallWebFetchView, {
      props: { webFetch: makeWebFetch() },
    })

    expect(mockImage.mockImages).toHaveLength(3)
    expect(mockImage.mockImages.every((image) => image.referrerPolicy === 'no-referrer')).toBe(true)

    await wrapper.setProps({
      webFetch: makeWebFetch({
        favicon: 'https://www.cloudwego.io/favicons/favicon-64x64.png',
      }),
    })

    expect(mockImage.mockImages).toHaveLength(4)
    expect(mockImage.mockImages[3]?.src).toBe('https://www.cloudwego.io/favicons/favicon-64x64.png')
    expect(mockImage.mockImages[3]?.referrerPolicy).toBe('no-referrer')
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
