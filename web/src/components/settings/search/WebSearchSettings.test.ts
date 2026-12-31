import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useModelCatalogStore, type CatalogModel } from '@/features/provider'
import {
  fetchSearchSettings,
  updateSearchSettings,
  type SearchSettings,
  type SearchSettingsUpdate,
} from '@/features/settings/search/searchSettingsApi'
import WebSearchSettings from './WebSearchSettings.vue'

vi.mock('@/features/settings/search/searchSettingsApi', () => ({
  fetchSearchSettings: vi.fn(),
  updateSearchSettings: vi.fn(),
}))

const model = (id: string, name: string): CatalogModel => ({
  id,
  name,
  description: '',
  providerPriorityEnabled: false,
  thinkingLevels: null,
  officialThinkingLevels: null,
  position: 0,
  createdAt: '',
  updatedAt: '',
})

const settings = (over: Partial<SearchSettings> = {}): SearchSettings => ({
  method: 'auto',
  model: '',
  provider: '',
  fetch_method: 'auto',
  fetch_provider: '',
  keys: { brave: false, deepseek: false, exa: false, firecrawl: false, jina: false, tavily: false },
  deployment: '',
  deployment_fetch: '',
  providers: ['brave', 'deepseek', 'exa', 'firecrawl', 'tavily'],
  fetch_providers: ['deepseek', 'exa', 'firecrawl', 'jina', 'tavily'],
  ...over,
})
const noKeys = {
  brave: false,
  deepseek: false,
  exa: false,
  firecrawl: false,
  jina: false,
  tavily: false,
}
// The rest of a PUT body: the fetch choice of a user who never chose.
const autoFetch = { fetch_method: 'auto', fetch_provider: '' }

// The server keeps what it is sent and answers with whether each key is saved, never the key.
function serve(start: SearchSettings) {
  let held = start
  vi.mocked(fetchSearchSettings).mockImplementation(async () => structuredClone(held))
  vi.mocked(updateSearchSettings).mockImplementation(async (body: SearchSettingsUpdate) => {
    const keys = { ...held.keys }
    for (const [p, k] of Object.entries(body.keys ?? {})) keys[p] = k !== ''
    const { method, model, provider, fetch_method, fetch_provider } = body
    held = { ...held, method, model, provider, fetch_method, fetch_provider, keys }
    return structuredClone(held)
  })
}

let wrapper: VueWrapper | undefined
beforeEach(() => {
  vi.clearAllMocks()
  setActivePinia(createPinia())
  useModelCatalogStore().models = [
    model('grok-5', 'Grok 5'),
    model('claude-opus-5-5', 'Claude Opus 5.5'),
  ]
})
afterEach(() => wrapper?.unmount())

async function open(start: SearchSettings) {
  serve(start)
  wrapper = mount(WebSearchSettings)
  await flushPromises()
  return wrapper
}

function found<T>(v: T | undefined, what: string): T {
  if (v === undefined) throw new Error(`no ${what}`)
  return v
}

const headingId = (w: VueWrapper, title: string) =>
  found(
    w.findAll('h3').find((h) => h.text() === title),
    `heading ${title}`
  ).attributes('id')
const group = (w: VueWrapper, title: string) =>
  w.find(`section[aria-labelledby="${headingId(w, title)}"]`)
const radios = (w: VueWrapper, title: string) => group(w, title).findAll('[role=radio]')
const option = (w: VueWrapper, title: string, label: string) =>
  found(
    radios(w, title).find((r) => r.text().startsWith(label)),
    `option ${label}`
  )
const checked = (w: VueWrapper, title: string) =>
  radios(w, title)
    .filter((r) => r.attributes('aria-checked') === 'true')
    .map((r) => r.text())
const disabled = (w: VueWrapper, title: string) =>
  (group(w, title).find('fieldset').element as HTMLFieldSetElement).disabled
const keyInput = (w: VueWrapper, title: string) =>
  group(w, title).find<HTMLInputElement>('input[type=password]')
const button = (w: VueWrapper, title: string, label: string) =>
  found(
    group(w, title)
      .findAll('button')
      .find((b) => b.text() === label),
    `button ${label}`
  )

it('loads the settings and shows them: the method, the providers with saved keys', async () => {
  const w = await open(
    settings({
      method: 'provider',
      provider: 'exa',
      keys: { ...noKeys, exa: true },
    })
  )
  expect(fetchSearchSettings).toHaveBeenCalledOnce()
  expect(checked(w, '搜索方式')).toEqual([expect.stringContaining('搜索提供商')])
  expect(checked(w, '搜索提供商')).toEqual([expect.stringContaining('Exa')])
  expect(radios(w, '搜索提供商').map((r) => r.text())).toEqual([
    'Brave',
    'DeepSeek',
    'Exa已保存',
    'Firecrawl',
    'Tavily',
  ])
  expect(checked(w, '搜索模型')).toEqual(['当前对话的模型'])
  expect(checked(w, '抓取方式')).toEqual([expect.stringContaining('自动')])
})

it('says what the deployment searches with by default, or that it has none', async () => {
  let w = await open(settings({ deployment: 'firecrawl' }))
  expect(w.text()).toContain('部署默认：Firecrawl')
  w.unmount()
  w = await open(settings())
  expect(w.text()).toContain('部署未配置默认提供商，自动方式将使用当前对话模型自带的搜索')
})

it('says what the deployment fetches with by default, or that the server fetches itself', async () => {
  let w = await open(settings({ deployment_fetch: 'jina' }))
  expect(group(w, '抓取方式').text()).toContain('部署默认：Jina')
  w.unmount()
  w = await open(settings())
  expect(w.text()).toContain('部署未配置抓取提供商，自动方式将由服务端直接抓取')
})

it('disables in place the controls the chosen method does not use', async () => {
  const w = await open(settings())
  expect(disabled(w, '搜索模型')).toBe(true)
  expect(disabled(w, '搜索提供商')).toBe(true)
  // Still on the page, not removed: the layout does not jump.
  expect(option(w, '搜索模型', 'Grok 5').exists()).toBe(true)
  expect(keyInput(w, '搜索提供商').exists()).toBe(true)
  expect(disabled(w, '抓取提供商')).toBe(true)
  expect(keyInput(w, '抓取提供商').exists()).toBe(true)

  await option(w, '搜索方式', '模型搜索').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'model',
    model: '',
    provider: '',
    ...autoFetch,
  })
  expect(disabled(w, '搜索模型')).toBe(false)
  expect(disabled(w, '搜索提供商')).toBe(true)
})

it('saves 搜索提供商 only once a provider is picked', async () => {
  const w = await open(settings())
  await option(w, '搜索方式', '搜索提供商').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).not.toHaveBeenCalled()
  expect(disabled(w, '搜索提供商')).toBe(false)
  expect(w.text()).toContain('选择一家提供商后生效')

  await option(w, '搜索提供商', 'Brave').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'provider',
    model: '',
    provider: 'brave',
    ...autoFetch,
  })
  expect(checked(w, '搜索提供商')).toEqual(['Brave'])
})

it('sends the id of the model picked to search', async () => {
  const w = await open(settings({ method: 'model' }))
  await option(w, '搜索模型', 'Claude Opus 5.5').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'model',
    model: 'claude-opus-5-5',
    provider: '',
    ...autoFetch,
  })
  expect(checked(w, '搜索模型')).toEqual(['Claude Opus 5.5'])
})

it('saves a key for the chosen provider, then says 已保存 without showing the key', async () => {
  const w = await open(settings({ method: 'provider', provider: 'tavily' }))
  expect(w.text()).toContain('尚未保存 Tavily 的 API Key')
  await keyInput(w, '搜索提供商').setValue('tvly-secret')
  await group(w, '搜索提供商').find('form').trigger('submit')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'provider',
    model: '',
    provider: 'tavily',
    ...autoFetch,
    keys: { tavily: 'tvly-secret' },
  })
  expect(keyInput(w, '搜索提供商').element.value).toBe('')
  expect(w.html()).not.toContain('tvly-secret')
  expect(group(w, '搜索提供商').find('form').element.nextElementSibling?.textContent).toContain(
    '已保存'
  )
})

it('clears the chosen provider’s key, leaving the other providers’ keys', async () => {
  const w = await open(
    settings({
      method: 'provider',
      provider: 'exa',
      keys: { ...noKeys, brave: true, exa: true },
    })
  )
  await button(w, '搜索提供商', '清除').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'provider',
    model: '',
    provider: 'exa',
    ...autoFetch,
    keys: { exa: '' },
  })
  expect(w.text()).toContain('尚未保存 Exa 的 API Key')
  expect(option(w, '搜索提供商', 'Brave').text()).toContain('已保存')
})

it('says a failed save and leaves the choice as it was', async () => {
  const w = await open(settings())
  vi.mocked(updateSearchSettings).mockRejectedValueOnce(new Error('boom'))
  await option(w, '搜索方式', '模型搜索').trigger('click')
  await flushPromises()
  expect(w.find('[role=alert]').text()).toContain('未能保存')
  expect(checked(w, '搜索方式')).toEqual([expect.stringContaining('自动')])
  expect(disabled(w, '搜索模型')).toBe(true)
})

it('chooses how pages are fetched on its own, keeping the search choice', async () => {
  const w = await open(settings({ method: 'provider', provider: 'brave' }))
  await option(w, '抓取方式', '直接抓取').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'provider',
    model: '',
    provider: 'brave',
    fetch_method: 'direct',
    fetch_provider: '',
  })
  expect(checked(w, '抓取方式')).toEqual([expect.stringContaining('直接抓取')])
  expect(checked(w, '搜索提供商')).toEqual(['Brave'])
})

it('offers the providers that fetch, and saves 抓取提供商 only once one is picked', async () => {
  const w = await open(settings())
  expect(radios(w, '抓取提供商').map((r) => r.text())).toEqual([
    'DeepSeek',
    'Exa',
    'Firecrawl',
    'Jina',
    'Tavily',
  ])
  await option(w, '抓取方式', '抓取提供商').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).not.toHaveBeenCalled()
  expect(disabled(w, '抓取提供商')).toBe(false)

  await option(w, '抓取提供商', 'Jina').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'auto',
    model: '',
    provider: '',
    fetch_method: 'provider',
    fetch_provider: 'jina',
  })
  expect(checked(w, '抓取提供商')).toEqual(['Jina'])
})

it('keeps one key per provider: saved under 抓取提供商, it shows saved under 搜索提供商 too', async () => {
  const w = await open(
    settings({
      method: 'provider',
      provider: 'exa',
      fetch_method: 'provider',
      fetch_provider: 'exa',
    })
  )
  await keyInput(w, '抓取提供商').setValue('exa-secret')
  await group(w, '抓取提供商').find('form').trigger('submit')
  await flushPromises()
  expect(updateSearchSettings).toHaveBeenLastCalledWith({
    method: 'provider',
    model: '',
    provider: 'exa',
    fetch_method: 'provider',
    fetch_provider: 'exa',
    keys: { exa: 'exa-secret' },
  })
  expect(option(w, '搜索提供商', 'Exa').text()).toContain('已保存')
  expect(w.html()).not.toContain('exa-secret')
})

it('canceling an unsaved provider pick back to the current method sends no PUT', async () => {
  const w = await open(settings())
  await option(w, '搜索方式', '搜索提供商').trigger('click')
  await option(w, '搜索方式', '自动').trigger('click')
  await option(w, '抓取方式', '抓取提供商').trigger('click')
  await option(w, '抓取方式', '自动').trigger('click')
  await flushPromises()
  expect(updateSearchSettings).not.toHaveBeenCalled()
})

it('does not claim the chosen model was deleted when the catalog failed to load', async () => {
  const catalog = useModelCatalogStore()
  catalog.models = []
  catalog.loadFailed = true
  const w = await open(settings({ method: 'model', model: 'claude-opus-5-5' }))
  expect(w.text()).not.toContain('指定的模型已删除')
})

it('disables write controls while a save is in flight and re-enables them after', async () => {
  const w = await open(
    settings({
      method: 'provider',
      provider: 'exa',
      fetch_method: 'provider',
      fetch_provider: 'exa',
      keys: { ...noKeys, exa: true },
    })
  )
  let finish!: (s: SearchSettings) => void
  vi.mocked(updateSearchSettings).mockImplementationOnce(
    () => new Promise<SearchSettings>((resolve) => (finish = resolve))
  )

  await option(w, '抓取方式', '直接抓取').trigger('click')
  await flushPromises()

  expect(radios(w, '搜索方式').every((r) => (r.element as HTMLButtonElement).disabled)).toBe(true)
  expect(radios(w, '抓取方式').every((r) => (r.element as HTMLButtonElement).disabled)).toBe(true)
  expect(disabled(w, '搜索提供商')).toBe(true)
  expect(disabled(w, '抓取提供商')).toBe(true)

  finish(
    settings({
      method: 'provider',
      provider: 'exa',
      fetch_method: 'direct',
      fetch_provider: 'exa',
      keys: { ...noKeys, exa: true },
    })
  )
  await flushPromises()

  expect(radios(w, '搜索方式').every((r) => !(r.element as HTMLButtonElement).disabled)).toBe(true)
  expect(radios(w, '抓取方式').every((r) => !(r.element as HTMLButtonElement).disabled)).toBe(true)
  expect(disabled(w, '搜索提供商')).toBe(false)
})

it('shows brand avatars for catalog models and a neutral avatar for 当前对话的模型', async () => {
  const w = await open(settings({ method: 'model' }))
  const modelRadios = radios(w, '搜索模型')
  expect(modelRadios).toHaveLength(3)
  for (const radio of modelRadios) {
    expect(radio.find('[data-agent-icon-root="true"]').exists()).toBe(true)
  }

  const currentAvatar = option(w, '搜索模型', '当前对话的模型').find(
    '[data-agent-icon-root="true"]'
  )
  expect(currentAvatar.find('svg').exists()).toBe(false)

  for (const label of ['Grok 5', 'Claude Opus 5.5']) {
    const avatar = option(w, '搜索模型', label).find('[data-agent-icon-root="true"]')
    expect(avatar.find('svg').exists()).toBe(true)
  }
})
