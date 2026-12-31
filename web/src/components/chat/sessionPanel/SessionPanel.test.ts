import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createHttpStatusError } from '@/shared/api/errors'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchSessionMachine: vi.fn(),
  putSessionMachine: vi.fn(),
  mountBranchEnvironment: vi.fn(),
  unmountBranchMachine: vi.fn(),
  putBranchFocus: vi.fn(),
  putBranchEnvLock: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  putDefaultMachine: vi.fn(),
  fetchHostMachine: vi.fn(),
}))
vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...api,
}))

import SessionPanel from './SessionPanel.vue'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useContainerInspectorStore } from '@/features/container-inspector'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { summarizeUsage } from '@/features/chat/usage'
import type { DraftConfig } from '@/features/agent/sessionTypes'
import type { SessionResource } from './sessionResources'
import type { MonitorRow } from './sessionMonitors'
import { draft as makeDraft, machine } from './testSupport'

const tools = [
  { id: 'web', name: '联网搜索', description: '' },
  { id: 'runner', name: '工作环境', description: '' },
]
const skills = [{ name: 'deploy-check', description: '' }]
const usage = summarizeUsage(
  [
    {
      id: 'a',
      conversationId: 'c',
      role: 'assistant',
      content: '',
      timestamp: 0,
      status: 'sent',
      usage: { prompt: 60_000, cached: 30_000, completion: 4_000 },
    },
  ],
  128_000
)

const item = (
  key: string,
  title: string,
  extra: Partial<SessionResource> = {}
): SessionResource => ({
  key,
  kind: 'task',
  title,
  detail: '后台任务',
  running: true,
  stopping: false,
  ...extra,
})
// What the host derives (useSessionResources); here, set by each test.
const resources = (
  running: SessionResource[] = [
    item('task:t1', 'bun run build', { taskId: 't1' }),
    item('agent:s1', '查网关 504 日志', { kind: 'agent', sessionId: 's1' }),
  ],
  ended: SessionResource[] = [item('task:t0', 'go test ./...', { running: false })]
) => ({ running, ended, monitors: { active: [] as MonitorRow[], ended: [] as MonitorRow[] } })
const monitorRow = (id: string, title: string, extra: Partial<MonitorRow> = {}): MonitorRow => ({
  id,
  title,
  schedule: '每 10 分钟 · 下次 14:32',
  detail: '带检查命令 · 已触发 3 次',
  cancelFailed: false,
  active: true,
  stopping: false,
  ...extra,
})
const monitors = (
  active: MonitorRow[] = [monitorRow('m1', 'CI 状态', { error: 'exit 2: timeout' })],
  ended: MonitorRow[] = [
    monitorRow('m0', '部署', {
      schedule: '已过期 · 每 1 小时',
      detail: '无检查命令 · 已触发 1 次',
      active: false,
    }),
  ]
) => ({ monitors: { active, ended } })

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

async function render(props: Record<string, unknown> = {}, { loaded = true } = {}) {
  let model: DraftConfig = makeDraft()
  wrapper = mount(SessionPanel, {
    attachTo: document.body,
    props: {
      open: true,
      conversationId: 'thread-1',
      mode: 'agent',
      tools,
      skills,
      usage,
      canShare: true,
      manageLabel: '管理 Agent',
      ...resources(),
      draft: model,
      onUpdateTools: (toolsNext: string[]) => {
        model = { ...model, tools: toolsNext }
        void wrapper!.setProps({ draft: model })
      },
      onUpdateSkills: (skillsNext: string[]) => {
        model = { ...model, skills: skillsNext }
        void wrapper!.setProps({ draft: model })
      },
      ...props,
    },
  })
  if (loaded) {
    const machines = useMachineStore()
    await machines.load()
    await machines.loadDefault()
    await machines.loadMount('thread-1')
  }
  await flushPromises()
  return { w: wrapper, draft: () => model }
}
const tile = (w: VueWrapper, label: string) =>
  w.findAll('.session-tile').find((t) => t.find('.tile-label').text() === label)!
const button = (w: VueWrapper, text: string) =>
  w.findAll('button').find((b) => b.text().includes(text))!

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  api.fetchMachines.mockResolvedValue([
    machine(),
    machine({ id: 'm-2', name: '台式机', online: false }),
  ])
  api.fetchSessionMachine.mockResolvedValue('m-1')
  api.putSessionMachine.mockImplementation(async (_id: string, machineId: string) => machineId)
  api.mountBranchEnvironment.mockResolvedValue(undefined)
  api.unmountBranchMachine.mockResolvedValue(undefined)
  api.putBranchFocus.mockResolvedValue(undefined)
  api.putBranchEnvLock.mockResolvedValue(undefined)
  // A server with a sandbox: no computer is a choice too.
  api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
  api.fetchHostMachine.mockResolvedValue({
    pairing: false,
    host: machine({ id: 'm-host', name: '', hostname: '', online: true }),
  })
  api.putDefaultMachine.mockImplementation(async (machineId: string) => machineId)
})

describe('SessionPanel tiles behavior', () => {
  it('tops the panel with environment, lock, capabilities and skills, each saying its state', async () => {
    const { w } = await render()
    expect(tile(w, '环境').text()).toContain('MacBook Pro')
    expect(tile(w, '锁定环境').text()).toContain('未锁定')
    expect(tile(w, '能力').text()).toContain('1 项已开')
    expect(tile(w, '技能').text()).toContain('未开启')
  })

  it('switches capabilities and skills on the draft', async () => {
    const { w, draft } = await render()
    await tile(w, '能力').trigger('click')
    await w.get('[role="switch"][aria-label="工作环境"]').trigger('click')
    expect(draft().tools).toEqual(['web', 'runner'])
    await w.get('[role="switch"][aria-label="联网搜索"]').trigger('click')
    expect(draft().tools).toEqual(['runner'])
    await w.get('[aria-label="返回"]').trigger('click')
    await tile(w, '技能').trigger('click')
    await button(w, 'deploy-check').trigger('click')
    expect(draft().skills).toEqual(['deploy-check'])
  })

  it('unmounts a mounted computer of a saved conversation and switches focus to workspace', async () => {
    const { w } = await render()
    api.fetchSessionMachine.mockClear()
    api.fetchSessionMachine.mockResolvedValue('')
    await tile(w, '环境').trigger('click')
    await w.get('[aria-label="移除 MacBook Pro"]').trigger('click')
    await flushPromises()
    expect(api.unmountBranchMachine).toHaveBeenCalledWith('thread-1', 'm-1')
    await w.get('[aria-label="返回"]').trigger('click')
    expect(tile(w, '环境').text()).toContain('工作区')
  })

  it('stages multiple mounted computers and a single focus on a new conversation without changing the global default', async () => {
    api.fetchDefaultMachine.mockResolvedValue({
      machineId: 'm-host',
      hostId: 'm-host',
      sandbox: true,
    })
    const { w } = await render({ conversationId: null })
    expect(tile(w, '环境').text()).toContain('本机')
    await tile(w, '环境').trigger('click')
    expect(w.get('[data-mounted-env="machine:m-host"]').attributes('data-focused')).toBe('true')
    const hostFocusBtn = w.get('[data-mounted-env="machine:m-host"] [aria-current="true"]')
    expect(hostFocusBtn.text()).toContain('当前焦点')
    expect(hostFocusBtn.find('svg').exists()).toBe(false)
    expect(w.text()).toContain('可预先挂载多个环境并点选当前焦点')

    // Mounting a second computer adds it to the session without stealing focus or mutating global default.
    await w.get('[aria-label="挂载 MacBook Pro"]').trigger('click')
    await flushPromises()
    expect(api.putDefaultMachine).not.toHaveBeenCalled()
    expect(api.mountBranchEnvironment).not.toHaveBeenCalled()
    expect(w.get('[data-mounted-env="machine:m-host"]').attributes('data-focused')).toBe('true')
    expect(w.get('[data-mounted-env="machine:m-1"]').attributes('data-focused')).toBe('false')

    // Clicking the newly mounted computer switches focus to it while keeping the first mounted.
    await w.get('[data-mounted-env="machine:m-1"] button').trigger('click')
    await flushPromises()
    expect(w.get('[data-mounted-env="machine:m-1"]').attributes('data-focused')).toBe('true')
    expect(w.get('[data-mounted-env="machine:m-host"]').attributes('data-focused')).toBe('false')

    // Removing the focused computer falls back to the remaining mounted computer.
    await w.get('[aria-label="移除 MacBook Pro"]').trigger('click')
    await flushPromises()
    expect(w.get('[data-mounted-env="machine:m-host"]').attributes('data-focused')).toBe('true')
    expect(api.putDefaultMachine).not.toHaveBeenCalled()
  })

  // A fork (a branch run before its 202) shows over its conversation, which stays open.
  it('under a fork shows its conversation’s mount, and removing unmounts that conversation', async () => {
    useChatStore().showView({ sourceId: 'thread-1', session: 'thread-1', path: [], messages: [] })
    const { w } = await render()
    expect(tile(w, '环境').text()).toContain('MacBook Pro')
    await tile(w, '环境').trigger('click')
    await w.get('[aria-label="移除 MacBook Pro"]').trigger('click')
    await flushPromises()
    expect(api.unmountBranchMachine).toHaveBeenCalledWith('thread-1', 'm-1')
    expect(api.putDefaultMachine).not.toHaveBeenCalled()
  })

  it('offers the host to a saved conversation as an addable mount without stealing active focus', async () => {
    api.fetchDefaultMachine.mockResolvedValue({
      machineId: 'm-host',
      hostId: 'm-host',
      sandbox: true,
    })
    const { w } = await render()
    await tile(w, '环境').trigger('click')
    await w.get('[aria-label="挂载 本机"]').trigger('click')
    await flushPromises()
    expect(api.mountBranchEnvironment).toHaveBeenCalledWith('thread-1', { machine_id: 'm-host' })
    expect(api.putBranchFocus).not.toHaveBeenCalled()
    expect(api.putDefaultMachine).not.toHaveBeenCalled()
    expect(w.get('[data-mounted-env="machine:m-1"]').attributes('data-focused')).toBe('true')
    expect(w.get('[data-mounted-env="machine:m-host"]').attributes('data-focused')).toBe('false')
  })

  it('keeps the environment tile in place, without blur, where this server’s own host is the only place to work', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockResolvedValue({
      machineId: 'm-host',
      hostId: 'm-host',
      sandbox: false,
    })
    const { w } = await render()
    const envTile = tile(w, '环境')
    expect(envTile.text()).toContain('仅本机')
    expect(envTile.attributes('disabled')).toBeDefined()
    expect(w.find('[class*="veil"]').exists()).toBe(false)
    expect(tile(w, '能力')).toBeDefined()
    expect(tile(w, '技能')).toBeDefined()
  })

  it('names the workspace, not a lack of devices, where a sandbox is the only place to work', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    const { w } = await render()
    const envTile = tile(w, '环境')
    expect(envTile.text()).toContain('仅工作区')
    expect(envTile.text()).not.toContain('没有设备')
  })

  it('enables the environment tile for pure-cloud users with multiple persistent workspaces', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    const { w } = await render()
    const containerStore = useContainerInspectorStore()
    containerStore.containers = [
      { id: 'w-1', world_id: 'w-1', name: 'Project A', lifecycle: 'persistent_workspace' },
      { id: 'w-2', world_id: 'w-2', name: 'Project B', lifecycle: 'persistent_workspace' },
    ] as never
    await flushPromises()
    const envTile = tile(w, '环境')
    expect(envTile.text()).not.toContain('仅工作区')
    expect(envTile.attributes('disabled')).toBeUndefined()
  })

  it('shows the environment tile as usual until the devices and the server are read', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockReturnValue(new Promise(() => {}))
    const { w } = await render({}, { loaded: false })
    expect(tile(w, '环境').attributes('disabled')).toBeUndefined()
    const machines = useMachineStore()
    await machines.load()
    void machines.loadDefault()
    await flushPromises()
    const envTile = tile(w, '环境')
    expect(envTile.text()).not.toContain('没有设备')
    expect(envTile.attributes('disabled')).toBeUndefined()
  })

  it('requests the default sandbox explicitly and keeps the computer on denial', async () => {
    const { w } = await render()
    await tile(w, '环境').trigger('click')
    api.putBranchFocus.mockRejectedValueOnce(
      createHttpStatusError(403, 'denied', { code: 'sandbox_locked' })
    )
    api.fetchDefaultMachine.mockResolvedValueOnce({
      machineId: '',
      hostId: '',
      sandbox: false,
      sandboxLocked: true,
    })
    await w.get('[data-mounted-env="base_sandbox"] button').trigger('click')
    await flushPromises()
    expect(api.putBranchFocus).toHaveBeenCalledWith('thread-1', { kind: 'sandbox' })
    expect(w.get('[data-mounted-env="machine:m-1"]').attributes('data-focused')).toBe('true')
    expect(w.text()).toContain('当前账号暂不可用云端沙箱')
    expect(w.find('[data-mounted-env="base_sandbox"]').exists()).toBe(false)
  })

  it('shows workspace row only where a sandbox runs', async () => {
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: false })
    const { w } = await render()
    await tile(w, '环境').trigger('click')
    expect(w.find('[data-mounted-env="machine:m-1"]').exists()).toBe(true)
    expect(w.find('[data-mounted-env="base_sandbox"]').exists()).toBe(false)
  })

  it('says a conversation without a sandbox has yet to pick an environment, not that it uses none', async () => {
    api.fetchSessionMachine.mockResolvedValue('')
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: false })
    const { w } = await render()
    expect(tile(w, '环境').text()).toContain('未选择')
  })

  it('offers no host row where the server has none', async () => {
    const { w } = await render({ conversationId: null })
    await tile(w, '环境').trigger('click')
    expect(w.find('[aria-label="挂载 本机"]').exists()).toBe(false)
  })

  it('allows pre-mounting an offline computer while keeping its focus button disabled, and says why an unmount failed', async () => {
    const { w } = await render()
    await tile(w, '环境').trigger('click')
    expect(w.get('[aria-label="挂载 台式机"]').attributes('disabled')).toBeUndefined()
    await w.get('[aria-label="挂载 台式机"]').trigger('click')
    await flushPromises()
    expect(api.mountBranchEnvironment).toHaveBeenCalledWith('thread-1', { machine_id: 'm-2' })
    expect(api.putBranchFocus).not.toHaveBeenCalled()
    expect(w.get('[data-mounted-env="machine:m-2"] button').attributes('disabled')).toBeDefined()
    api.unmountBranchMachine.mockRejectedValue(createHttpStatusError(403, 'forbidden'))
    await w.get('[aria-label="移除 MacBook Pro"]').trigger('click')
    await flushPromises()
    expect(w.find('[role="alert"]').exists()).toBe(true)
    await w.get('[aria-label="返回"]').trigger('click')
    expect(tile(w, '环境').text()).toContain('MacBook Pro')
  })

  it('lists what runs and asks the host to stop or open one', async () => {
    const { w } = await render()
    await tile(w, '运行中').trigger('click')
    expect(w.findAll('[data-resource]').map((r) => r.attributes('data-resource'))).toEqual([
      'task:t1',
      'agent:s1',
    ])
    // Only a sub-agent has a conversation to open.
    expect(w.find('[aria-label="打开 bun run build"]').exists()).toBe(false)
    await w.get('[aria-label="停止 bun run build"]').trigger('click')
    expect(w.emitted('stop')?.[0]?.[0]).toMatchObject({ key: 'task:t1' })
    await w.get('[aria-label="打开 查网关 504 日志"]').trigger('click')
    expect(w.emitted('open')?.[0]?.[0]).toMatchObject({ key: 'agent:s1' })
  })

  it('offers no Stop for a sub-agent with nothing yet to stop it through', async () => {
    const { w } = await render(resources([item('call:a1', '整理清单', { kind: 'agent' })], []))
    await tile(w, '运行中').trigger('click')
    expect(w.find('[aria-label="停止 整理清单"]').exists()).toBe(false)
  })

  it('shows a stop under way and takes no second press', async () => {
    const { w } = await render(
      resources([item('task:t1', 'build', { taskId: 't1', stopping: true })], [])
    )
    await tile(w, '运行中').trigger('click')
    expect(w.get('[data-resource="task:t1"]').text()).toContain('正在停止')
    expect(w.get('[aria-label="停止 build"]').attributes('disabled')).toBeDefined()
  })

  it('folds the ended away until asked', async () => {
    const { w } = await render()
    await tile(w, '运行中').trigger('click')
    expect(w.find('[data-resource="task:t0"]').exists()).toBe(false)
    await button(w, '已结束 1').trigger('click')
    expect(w.get('[data-resource="task:t0"]').classes()).toContain('is-ended')
  })

  it('lists each active monitor with its cadence, command, fires and last error', async () => {
    const { w } = await render(monitors())
    await tile(w, '监控').trigger('click')
    const row = w.get('[data-monitor="m1"]')
    for (const text of ['CI 状态', '每 10 分钟 · 下次 14:32', '带检查命令 · 已触发 3 次'])
      expect(row.text()).toContain(text)
    expect(row.get('[title="exit 2: timeout"]').text()).toBe('exit 2: timeout')
  })

  it('cancels a monitor from its row, once, while the cancel is under way', async () => {
    const { w } = await render(monitors())
    await tile(w, '监控').trigger('click')
    await w.get('[aria-label="取消 CI 状态"]').trigger('click')
    expect(w.emitted('cancel-monitor')).toEqual([[expect.objectContaining({ id: 'm1' })]])
    await w.setProps(
      monitors([monitorRow('m1', 'CI 状态', { stopping: true, detail: '正在取消…' })], [])
    )
    expect(w.get('[aria-label="取消 CI 状态"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-monitor="m1"]').text()).toContain('正在取消…')
  })

  it('folds the ended monitors under 已结束, with why each ended', async () => {
    const { w } = await render({ ...resources([], []), ...monitors() })
    await tile(w, '监控').trigger('click')
    expect(w.find('[data-monitor="m0"]').exists()).toBe(false)
    await button(w, '已结束 1').trigger('click')
    const row = w.get('[data-monitor="m0"]')
    expect(row.text()).toContain('已过期 · 每 1 小时')
    expect(row.find('[aria-label="取消 部署"]').exists()).toBe(false)
  })

  it('says when no monitor is active on its tiles page', async () => {
    const { w } = await render(monitors([], []))
    await tile(w, '监控').trigger('click')
    expect(w.text()).toContain('没有运行中的监控')
  })

  it('shows the conversation’s real usage, or says there is none yet', async () => {
    const { w } = await render()
    await tile(w, '上下文').trigger('click')
    expect(w.text()).toContain('128k')
    await w.setProps({ usage: undefined })
    expect(w.text()).toContain('还没有用量数据')
  })

  it('rests computer, capabilities and skills together in Chat mode and hides save-as-Agent', async () => {
    const { w } = await render()
    expect(button(w, '存为 Agent')).toBeDefined()
    await tile(w, '能力').trigger('click')
    await w.setProps({ mode: 'chat' })
    expect(w.find('[data-testid="session-tile-grid"]').exists()).toBe(true)
    for (const label of ['环境', '锁定环境', '能力', '技能'])
      expect(tile(w, label).attributes('disabled')).toBeDefined()
    expect(w.text()).toContain('Chat 模式只对话')
    expect(button(w, '存为 Agent')).toBeUndefined()
    expect(tile(w, '截图')).toBeDefined()
    expect(button(w, '管理 Agent')).toBeDefined()
  })

  it('shares, saves and manages from tiles and foot; sharing needs a message', async () => {
    const { w } = await render({ canShare: false })
    expect(tile(w, '截图').attributes('disabled')).toBeDefined()
    await w.setProps({ canShare: true })
    await tile(w, '截图').trigger('click')
    await button(w, '存为 Agent').trigger('click')
    await button(w, '管理 Agent').trigger('click')
    expect(Object.keys(w.emitted())).toEqual(expect.arrayContaining(['share', 'save', 'manage']))
  })

  it('shows the 管理 text it is given', async () => {
    const { w } = await render({ manageLabel: '管理模型' })
    await button(w, '管理模型').trigger('click')
    expect(w.emitted('manage')).toHaveLength(1)
  })

  it('closes on Escape from the top tile grid', async () => {
    const { w } = await render()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(w.emitted('close')).toHaveLength(1)
  })

  it('refreshes the devices and the default each time it opens', async () => {
    const { w } = await render({ open: false })
    api.fetchMachines.mockClear()
    api.fetchDefaultMachine.mockClear()
    await w.setProps({ open: true })
    expect(api.fetchMachines).toHaveBeenCalledTimes(1)
    expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
  })
})

describe('SessionPanel tiles', () => {
  it('renders only while open', async () => {
    const { w } = await render({ open: false })
    expect(w.find('[role="dialog"]').exists()).toBe(false)
    await w.setProps({ open: true })
    expect(w.find('[role="dialog"]').exists()).toBe(true)
  })

  it('shows every area as a tile, the first running item named', async () => {
    const { w } = await render()
    const labels = w.findAll('.tile-label').map((l) => l.text())
    expect(labels).toEqual([
      '环境',
      '锁定环境',
      '能力',
      '技能',
      '截图',
      '监控',
      '运行中',
      '上下文',
      '文件',
    ])
    expect(tile(w, '运行中').text()).toContain('bun run build 等 2 个')
    expect(tile(w, '上下文').text()).toContain('64k · 50%')
  })

  it('drills into a tile and comes back with the back button or Escape', async () => {
    const { w } = await render()
    await tile(w, '上下文').trigger('click')
    expect(w.get('h2').text()).toContain('用量')
    await w.get('[aria-label="返回"]').trigger('click')
    expect(w.find('[data-testid="session-tile-grid"]').exists()).toBe(true)
    await tile(w, '运行中').trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(w.find('[data-testid="session-tile-grid"]').exists()).toBe(true)
    expect(w.emitted('close')).toBeUndefined()
  })

  it('slides a page in from the right, and back to the grid from the left', async () => {
    const { w } = await render()
    // The view coming in carries the direction's transition classes.
    const entering = () => w.get('.tiles-view[class*="-enter-active"]').classes()
    await tile(w, '运行中').trigger('click')
    expect(entering()).toContain('drill-in-enter-active')
    await w.get('[aria-label="返回"]').trigger('click')
    expect(entering()).toContain('drill-out-enter-active')
  })

  it('closes on a click outside, not on the capsule that toggles it', async () => {
    const { w } = await render()
    const capsule = document.createElement('button')
    capsule.dataset.sessionCapsule = ''
    document.body.append(capsule)
    capsule.click()
    expect(w.emitted('close')).toBeUndefined()
    document.body.click()
    expect(w.emitted('close')).toHaveLength(1)
    capsule.remove()
  })

  it('stays open when a tile drills in, though the tile leaves the page', async () => {
    const { w } = await render()
    tile(w, '运行中').element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flushPromises()
    expect(w.get('h2').text()).toContain('运行中')
    expect(w.emitted('close')).toBeUndefined()
  })

  it('starts again from the grid when reopened', async () => {
    const { w } = await render()
    await tile(w, '上下文').trigger('click')
    await w.setProps({ open: false })
    await w.setProps({ open: true })
    expect(w.find('[aria-label="返回"]').exists()).toBe(false)
  })

  it('opens the live files page from its tile and emits open-file on selection', async () => {
    const files = [
      {
        key: 'f_up',
        id: 'f_up',
        fileId: 'f_up',
        name: 'data.xlsx',
        path: 'Uploads/分析/data.xlsx',
        mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        size: 2048,
        source: 'uploaded' as const,
        sourceLabel: '上传',
        detail: '上传 · Uploads · 2.0 KB',
        deleted: false,
        previewKind: 'unsupported' as const,
        previewable: false,
      },
    ]
    const { w } = await render({ files })
    const filesTile = tile(w, '文件')
    expect(filesTile.text()).toContain('1 个')
    expect(filesTile.attributes('disabled')).toBeUndefined()
    await filesTile.trigger('click')
    expect(w.get('[data-session-file="f_up"]').text()).toContain('data.xlsx')
    await w.get('[data-session-file="f_up"]').trigger('click')
    expect(w.emitted('open-file')).toEqual([[files[0]]])
  })

  it('counts the active monitors on its tile, or says none', async () => {
    const { w } = await render({ ...monitors() })
    expect(tile(w, '监控').text()).toContain('1 个运行中')
    expect(tile(w, '监控').attributes('disabled')).toBeUndefined()
    await w.setProps(monitors([monitorRow('m1', 'CI 状态'), monitorRow('m2', '部署')], []))
    expect(tile(w, '监控').text()).toContain('2 个运行中')
    await w.setProps(monitors([], []))
    expect(tile(w, '监控').text()).toContain('无')
  })

  it('opens the Monitor page from its tile and cancels there', async () => {
    const { w } = await render({ ...monitors() })
    await tile(w, '监控').trigger('click')
    expect(w.get('[data-monitor="m1"]').text()).toContain('每 10 分钟 · 下次 14:32')
    await w.get('[aria-label="取消 CI 状态"]').trigger('click')
    expect(w.emitted('cancel-monitor')).toHaveLength(1)
  })

  it('dims the share tile with no message to share', async () => {
    const { w } = await render({ canShare: false })
    expect(tile(w, '截图').attributes('disabled')).toBeDefined()
  })

  it('hides save-as-Agent when in Chat mode while keeping manage visible', async () => {
    const { w } = await render({ mode: 'agent', manageLabel: '管理 Agent' })
    expect(button(w, '存为 Agent')).toBeDefined()
    await w.setProps({ mode: 'chat', manageLabel: '管理模型' })
    expect(button(w, '存为 Agent')).toBeUndefined()
    expect(button(w, '管理模型')).toBeDefined()
  })
})

describe('SessionPanel environment lock', () => {
  it('offers one-tap environment lock tile for new conversations when sandboxes are available', async () => {
    const { w } = await render({ conversationId: null, envLocked: false })
    const capabilities = useCapabilitiesStore()
    capabilities.sandboxes = ['docker']
    capabilities.loaded = true
    await flushPromises()

    const lockTile = w.get('[data-testid="session-lock-tile"]')
    expect(lockTile.attributes('aria-pressed')).toBe('false')
    expect(lockTile.text()).toContain('未锁定')
    await lockTile.trigger('click')
    expect(w.emitted('toggle-lock')).toEqual([[true]])
  })

  it('toggles live environment lock via API on persisted conversations and shows calm lock note', async () => {
    const { w } = await render({ envLocked: false })
    await w.get('[data-testid="session-lock-tile"]').trigger('click')
    await flushPromises()
    expect(api.putBranchEnvLock).toHaveBeenCalledWith('thread-1', true)
    expect(w.emitted('toggle-lock')).toEqual([[true]])

    await w.setProps({ envLocked: true })
    await tile(w, '环境').trigger('click')
    const note = w.get('[data-testid="env-lock-note"]')
    expect(note.attributes('data-state')).toBe('locked')
    expect(note.text()).toContain('文件空间只读')
    expect(note.text()).toContain('新建临时沙箱')
    // Even while locked, the mounted environment list remains visible for manual adjustments.
    expect(w.find('[data-mounted-env="machine:m-1"]').exists()).toBe(true)
  })

  it('retains manual mounts without suggesting sandbox creation on a restricted account', async () => {
    api.fetchMachines.mockResolvedValue([machine()])
    api.fetchDefaultMachine.mockResolvedValue({
      machineId: '',
      hostId: '',
      sandbox: false,
      sandboxLocked: true,
    })
    const { w } = await render({ envLocked: true })
    expect(tile(w, '环境').attributes('disabled')).toBeUndefined()
    await tile(w, '环境').trigger('click')
    expect(w.text()).toContain('当前账号暂不可用云端沙箱')
    expect(w.get('[data-testid="env-lock-note"]').text()).not.toContain('新建临时沙箱')
    expect(w.find('[aria-label="移除 MacBook Pro"]').exists()).toBe(true)
    expect(w.find('[data-mounted-env="base_sandbox"]').exists()).toBe(false)
  })

  it('shows calm sandbox notice when locked preset is selected without sandbox capability', async () => {
    const { w } = await render({ conversationId: null, envLocked: true, presetLocked: true })
    const capabilities = useCapabilitiesStore()
    capabilities.sandboxes = []
    capabilities.loaded = true
    await flushPromises()

    const notice = w.get('[data-testid="lock-unavailable-notice"]')
    expect(notice.attributes('role')).toBe('status')
    expect(notice.text()).toContain('默认锁定环境需要沙箱部署')
  })
})
