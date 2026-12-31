import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { installMockImage, type MockImageController } from '@/test/mockImage'
import ToolCallWebSearchView from './ToolCallWebSearchView.vue'
import type { FriendlyWebSearchView } from './toolCallFriendly'

function makeWebSearch(overrides: Partial<FriendlyWebSearchView> = {}): FriendlyWebSearchView {
  return {
    kind: 'web-search',
    displayName: 'Web Search',
    query: 'eino',
    allowedDomains: [],
    blockedDomains: [],
    results: [
      {
        id: '0-https://redirect.example/a',
        title: 'CloudWeGo Eino',
        url: 'https://redirect.example/a',
        host: 'cloudwego.io',
        snippet: 'Framework docs',
      },
    ],
    resultCount: 1,
    noResults: false,
    ...overrides,
  }
}

describe('ToolCallWebSearchView favicon rendering', () => {
  let mockImage: MockImageController

  beforeEach(() => {
    mockImage = installMockImage()
  })

  afterEach(() => {
    mockImage.restore()
  })

  it('passes result.host to ToolCallFavicon and renders the loaded icon', async () => {
    const wrapper = mount(ToolCallWebSearchView, {
      props: { webSearch: makeWebSearch() },
    })

    const link = wrapper.get('a')
    expect(link.attributes('href')).toBe('https://redirect.example/a')
    expect(link.find('img').exists()).toBe(false)
    expect(link.find('svg').exists()).toBe(true)

    mockImage.imageBySrc('cn.cravatar.com/favicon/api/index.php?url=cloudwego.io').triggerLoad(32)
    await nextTick()

    const img = link.get('img')
    expect(img.attributes('src')).toContain(
      'cn.cravatar.com/favicon/api/index.php?url=cloudwego.io'
    )

    await img.trigger('error')
    await nextTick()
    expect(link.find('img').exists()).toBe(false)
    expect(link.find('svg').exists()).toBe(true)
  })

  it('strips a port suffix from result.host when building favicon candidates', async () => {
    const wrapper = mount(ToolCallWebSearchView, {
      props: {
        webSearch: makeWebSearch({
          results: [
            {
              id: '0-https://example.com:8443/docs',
              title: 'Docs',
              url: 'https://example.com:8443/docs',
              host: 'example.com:8443',
              snippet: '',
            },
          ],
        }),
      },
    })

    mockImage.imageBySrc('icons.duckduckgo.com/ip3/example.com.ico').triggerLoad(32)
    await nextTick()

    expect(wrapper.get('a img').attributes('src')).toBe(
      'https://icons.duckduckgo.com/ip3/example.com.ico'
    )
  })
})
