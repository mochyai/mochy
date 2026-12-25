import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { describe, expect, it } from 'vitest'
import ToolCallBubble from './ToolCallBubble.vue'
import ToolCallEnvironmentListView from './ToolCallEnvironmentListView.vue'
import type {
  FriendlyEnvironmentInfo,
  FriendlyEnvironmentListView,
} from './environmentTools/environmentToolView'

function env(overrides: Partial<FriendlyEnvironmentInfo> = {}): FriendlyEnvironmentInfo {
  return {
    id: 'm-1',
    isMachine: true,
    name: 'MacBook Pro',
    platform: 'darwin/arm64',
    workDir: '/Users/me',
    state: 'mounted',
    ...overrides,
  }
}

function view(overrides: Partial<FriendlyEnvironmentListView> = {}): FriendlyEnvironmentListView {
  return {
    kind: 'environment-list',
    displayName: '查看环境',
    environmentId: '',
    allSessions: false,
    environments: [env()],
    hasResult: true,
    ...overrides,
  }
}

const mountView = (list: FriendlyEnvironmentListView) =>
  mount(ToolCallEnvironmentListView, { props: { list } })

describe('ToolCallEnvironmentListView', () => {
  it('shows each environment with its platform and state', () => {
    const wrapper = mountView(
      view({
        environments: [
          env(),
          env({ id: 'm-2', name: 'Desktop', platform: 'windows/amd64', state: 'offline' }),
          env({ id: 'c-1', isMachine: false, name: '', platform: 'alpine:3.20', state: '' }),
        ],
      })
    )
    const rows = wrapper.findAll('li')
    expect(rows.map((row) => row.findAll('span').map((part) => part.text()))).toEqual([
      ['MacBook Pro', 'darwin/arm64', '已挂载'],
      ['Desktop', 'windows/amd64', '离线'],
      ['c-1', 'alpine:3.20'],
    ])
    expect(rows[0]?.find('[data-icon="laptop"]').exists()).toBe(true)
    expect(rows[2]?.find('[data-icon="server"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('共 3 个')
  })

  it('keeps the current environment visible beyond the row limit', () => {
    const environments = Array.from({ length: 10 }, (_, i) =>
      env({ id: 'm-' + i, name: 'Computer ' + i })
    )
    const wrapper = mount(ToolCallEnvironmentListView, {
      props: { list: view({ currentId: 'm-9', environments }) },
    })
    const rows = wrapper.findAll('li')
    // Resting folded mounts 5 rows (4 whole + half-peek 5th), with currentId hoisted first.
    expect(rows).toHaveLength(5)
    expect(
      rows.some((row) => row.text().includes('Computer 9') && row.text().includes('当前'))
    ).toBe(true)
    expect(wrapper.text()).toContain('共 10 个 · +6')
  })

  it('folds rows past 4 and expands all on click', async () => {
    const environments = Array.from({ length: 10 }, (_, i) => env({ id: `m-${i}`, name: `pc${i}` }))
    const wrapper = mountView(view({ environments }))
    expect(wrapper.findAll('li')).toHaveLength(5)
    expect(wrapper.text()).toContain('共 10 个 · +6')
    await wrapper.get('[aria-label="展开全部内容"]').trigger('click')
    expect(wrapper.findAll('li')).toHaveLength(10)
    expect(wrapper.text()).not.toContain('+6')
  })

  it('says when the session or the account has no environment', () => {
    expect(mountView(view({ environments: [] })).text()).toBe('这个会话还没有环境')
    expect(mountView(view({ environments: [], allSessions: true })).text()).toBe('还没有任何环境')
  })
})

describe('ToolCallBubble query_environments', () => {
  const mountBubble = (args: Record<string, unknown>, result?: unknown) =>
    mount(ToolCallBubble, {
      props: {
        toolCall: {
          id: 'q1',
          name: 'query_environments',
          args,
          status: result === undefined ? 'running' : 'done',
          ...(result === undefined ? {} : { result: JSON.stringify(result) }),
        },
        expandDetails: true,
      },
      global: { plugins: [createPinia()] },
    })

  it('names the scope in the header and keeps a pending query on one line', () => {
    const wrapper = mountBubble({ scope: 'all' })
    expect(wrapper.get('.tool-header').text()).toContain('查看环境')
    expect(wrapper.get('.tool-header').text()).toContain('全部会话')
    expect(wrapper.get('.tool-header').find('[data-icon="layers"]').exists()).toBe(true)
    expect(wrapper.find('.tool-friendly--single-line').exists()).toBe(true)
    expect(wrapper.find('[data-tool-details]').exists()).toBe(false)
  })

  it('shows a failed query as its error, not as an empty list', () => {
    const wrapper = mountBubble({ scope: 'all' }, { error: 'db down' })
    expect(wrapper.get('[data-status]').attributes('data-status')).toBe('error')
    expect(wrapper.find('[data-tool-details]').exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toBe('db down')
  })

  it('lists the environments in the details', () => {
    const wrapper = mountBubble(
      {},
      {
        count: 1,
        environments: [
          {
            ID: 'm-1',
            Kind: 'user_machine',
            Meta: { name: 'MacBook Pro', os: 'darwin', arch: 'arm64', mounted: 'false' },
          },
        ],
      }
    )
    expect(wrapper.get('.tool-details').text()).toContain('MacBook Pro')
    expect(wrapper.get('.tool-details').text()).toContain('未挂载')
  })
})
