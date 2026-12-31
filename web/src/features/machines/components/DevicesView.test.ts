import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createHttpStatusError } from '@/shared/api/errors'
import { browserLoginPath, restoreLoginReturn, takeLoginPair } from '@/shared/lib/loginReturn'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'
import type { UserMachine } from '../types'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  renameMachine: vi.fn(),
  revokeMachine: vi.fn(),
  fetchPairPreview: vi.fn(),
  confirmPair: vi.fn(),
  fetchPairPreviewByToken: vi.fn(),
  confirmPairByToken: vi.fn(),
  fetchDownloadURL: vi.fn(),
  fetchHostMachine: vi.fn(),
  fetchDefaultMachine: vi.fn(),
}))
// A stand-in route whose query the view reads and replaces.
const nav = vi.hoisted(() => ({
  route: { query: {} as Record<string, string> },
  replace: vi.fn(),
}))
vi.mock('vue-router', async () => {
  const { reactive } = await import('vue')
  nav.route = reactive(nav.route)
  return { useRoute: () => nav.route, useRouter: () => ({ replace: nav.replace }) }
})
vi.mock('../api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api/machineApi')>()),
  ...api,
}))
vi.mock('@/shared/api/base', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/shared/api/base')>()),
  getRuntimeApiOrigin: () => 'https://devops.example.com',
}))

import DevicesView from './DevicesView.vue'
import DeviceOsTag from './DeviceOsTag.vue'

const machine = (overrides: Partial<UserMachine> = {}): UserMachine => ({
  id: 'm-1',
  name: 'Laptop',
  os: 'darwin',
  arch: 'arm64',
  hostname: 'mbp',
  fingerprint: 'SHA256:abc',
  client_version: '0.1.0',
  online: true,
  created_at: '2026-09-01T00:00:00Z',
  last_seen_at: null,
  ...overrides,
})

const preview = {
  code: 'ABCD-EFGH',
  hostname: 'studio.local',
  os: 'linux',
  arch: 'amd64',
  fingerprint: 'SHA256:xyz',
  client_version: '0.1.0',
  expires_at: '2026-09-30T00:10:00Z',
}

const DL = 'https://dl.example.com/mochy/latest'

const mountedWrappers = new Set<VueWrapper>()
const unmountView = (wrapper: VueWrapper) => {
  if (!mountedWrappers.delete(wrapper)) return
  wrapper.unmount()
}
const mountView = async () => {
  const wrapper = mount(DevicesView, { attachTo: document.body })
  mountedWrappers.add(wrapper)
  await flushPromises()
  return wrapper
}
const button = (wrapper: VueWrapper, text: string) =>
  wrapper.findAll('button').find((b) => b.text().includes(text))

type DisposablePinia = ReturnType<typeof createPinia> & { _e?: { stop: () => void } }
let activePinia: DisposablePinia | undefined
const resetPinia = () => {
  activePinia?._e?.stop()
  activePinia = createPinia() as DisposablePinia
  setActivePinia(activePinia)
  return activePinia
}

describe('DevicesView', () => {
  beforeEach(() => {
    resetPinia()
    vi.clearAllMocks()
    nav.route.query = {}
    // Reinstalled per test because vitest.config.ts sets mockReset: true.
    nav.replace.mockImplementation(({ query }: { query: Record<string, string> }) => {
      nav.route.query = query
      return Promise.resolve()
    })
    api.fetchDownloadURL.mockResolvedValue(DL)
    api.fetchHostMachine.mockResolvedValue({ pairing: true, host: null })
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
  })
  afterEach(() => {
    for (const wrapper of [...mountedWrappers]) unmountView(wrapper)
    activePinia?._e?.stop()
    activePinia = undefined
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  it('shows an empty state when no device is paired', async () => {
    api.fetchMachines.mockResolvedValue([])
    const wrapper = await mountView()
    expect(wrapper.find('[data-testid="devices-empty"]').text()).toContain('还没有配对的设备')
  })

  it('shows this computer read-only, and no pairing, where no other computer can connect', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchHostMachine.mockResolvedValue({
      pairing: false,
      host: machine({ id: 'm-host', name: '', hostname: 'studio' }),
    })
    const wrapper = await mountView()
    const host = wrapper.get('[data-testid="host-device"]')
    expect(host.text()).toContain('studio')
    expect(host.text()).toContain('本机')
    expect(host.text()).toContain('在线')
    expect(host.text()).toContain('macOS · arm64')
    expect(host.findAll('button')).toHaveLength(0)
    expect(button(wrapper, '添加设备')).toBeUndefined()
    expect(wrapper.find('[data-testid="devices-empty"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('不能配对其他电脑')
  })

  it('offers pairing, and no host row, where other computers can connect', async () => {
    api.fetchMachines.mockResolvedValue([])
    const wrapper = await mountView()
    expect(button(wrapper, '添加设备')).toBeDefined()
    expect(wrapper.find('[data-testid="host-device"]').exists()).toBe(false)
  })

  it('says so when this computer cannot be read, and offers no pairing it cannot vouch for', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchHostMachine.mockRejectedValue(new Error('down'))
    const wrapper = await mountView()
    expect(wrapper.find('[role="alert"]').text()).toContain('本机信息加载失败')
    expect(button(wrapper, '添加设备')).toBeUndefined()
    expect(wrapper.find('[data-testid="devices-empty"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('配对后的电脑')
  })

  it('keeps saying this computer cannot be read after the device list answers', async () => {
    let list!: (v: UserMachine[]) => void
    api.fetchMachines.mockReturnValue(new Promise((resolve) => (list = resolve)))
    api.fetchHostMachine.mockRejectedValue(new Error('down'))
    const wrapper = await mountView()
    expect(wrapper.find('[role="alert"]').text()).toContain('本机信息加载失败')

    list([])
    await flushPromises()
    expect(wrapper.find('[role="alert"]').text()).toContain('本机信息加载失败')
    expect(button(wrapper, '添加设备')).toBeUndefined()
  })

  it('shows nothing about pairing until the server says whether it pairs', async () => {
    api.fetchMachines.mockResolvedValue([])
    let answer!: (v: { pairing: boolean; host: UserMachine | null }) => void
    api.fetchHostMachine.mockReturnValue(new Promise((resolve) => (answer = resolve)))
    const wrapper = await mountView()
    expect(button(wrapper, '添加设备')).toBeUndefined()
    expect(wrapper.find('[data-testid="devices-empty"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('配对后的电脑')
    expect(wrapper.text()).not.toContain('不能配对其他电脑')

    answer({ pairing: false, host: machine({ id: 'm-host' }) })
    await flushPromises()
    expect(wrapper.text()).toContain('不能配对其他电脑')
    expect(button(wrapper, '添加设备')).toBeUndefined()
    expect(wrapper.find('[data-testid="devices-empty"]').exists()).toBe(false)
  })

  it('lists devices with platform, online state and last seen', async () => {
    api.fetchMachines.mockResolvedValue([
      machine(),
      machine({
        id: 'm-2',
        name: '',
        hostname: 'nas',
        os: 'windows',
        arch: 'amd64',
        online: false,
        last_seen_at: new Date(Date.now() - 5 * 60000).toISOString(),
      }),
    ])
    const wrapper = await mountView()
    const rows = wrapper.findAll('li')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.text()).toContain('Laptop')
    expect(rows[0]?.text()).toContain('macOS · arm64')
    expect(rows[0]?.text()).toContain('在线')
    // The system tag is drawn from each device's own os and arch fields.
    expect(rows[0]?.findComponent(DeviceOsTag).props()).toEqual({ os: 'darwin', arch: 'arm64' })
    expect(rows[1]?.findComponent(DeviceOsTag).props()).toEqual({ os: 'windows', arch: 'amd64' })
    expect(rows[1]?.text()).toContain('Windows · amd64')
    expect(rows[1]?.text()).toContain('nas')
    expect(rows[1]?.text()).toContain('离线')
    expect(rows[1]?.text()).toContain('5 分钟前')
  })

  it('shows one install command: download from the deployment, pair with this server', async () => {
    api.fetchMachines.mockResolvedValue([])
    const wrapper = await mountView()
    await button(wrapper, '添加设备')?.trigger('click')
    await flushPromises()
    const command = () => wrapper.find('[data-testid="install-command"]').text()
    expect(command()).toBe(
      `curl -fsSL '${DL}/install.sh' | sh -s -- --server 'https://devops.example.com' --download-url '${DL}'`
    )
    await wrapper.find('[data-testid="install-os-toggle"]').trigger('click')
    expect(command()).toBe(
      `& ([scriptblock]::Create((irm '${DL}/install.ps1'))) -Server 'https://devops.example.com' -DownloadUrl '${DL}'`
    )
    expect(wrapper.text()).toContain('PowerShell')
    // The private release page and manual install steps are gone.
    expect(wrapper.find('a[href*="github.com"]').exists()).toBe(false)

    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    await wrapper.find('[data-testid="copy-install-command"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(command())
    expect(wrapper.find('[data-testid="copy-install-command"]').attributes('aria-label')).toBe(
      '已复制'
    )
  })

  it('says so when the install command cannot be read, and keeps the code box', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDownloadURL.mockRejectedValue(createHttpStatusError(500, 'boom'))
    const wrapper = await mountView()
    await button(wrapper, '添加设备')?.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="install-command"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').text()).toContain('读取安装命令失败')
    expect(wrapper.find('#pair-code').exists()).toBe(true)
  })

  it('refuses an invalid download URL instead of rendering an unsafe install command', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchDownloadURL.mockResolvedValue('javascript:alert(1)')
    const wrapper = await mountView()
    await button(wrapper, '添加设备')?.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="install-command"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').text()).toContain('读取安装命令失败')
  })

  it('says before pairing the first computer of a server without a sandbox that commands run on it by default', async () => {
    api.fetchPairPreview.mockResolvedValue(preview)
    for (const { sandbox, sandboxLocked = false, machines, shown } of [
      { sandbox: false, machines: [], shown: true },
      { sandbox: false, sandboxLocked: true, machines: [], shown: false },
      { sandbox: true, machines: [], shown: false },
      { sandbox: false, machines: [machine()], shown: false },
    ]) {
      setActivePinia(createPinia())
      api.fetchMachines.mockResolvedValue(machines)
      api.fetchDefaultMachine.mockResolvedValue({
        machineId: '',
        hostId: '',
        sandbox,
        sandboxLocked,
      })
      const wrapper = await mountView()
      await button(wrapper, '添加设备')?.trigger('click')
      await wrapper.find('#pair-code').setValue('abcdefgh')
      await button(wrapper, '下一步')?.trigger('submit')
      await flushPromises()
      const note = wrapper.find('[data-testid="pair-no-sandbox"]')
      expect(note.exists()).toBe(shown)
      if (shown) expect(note.text()).toBe('这台服务端没有沙箱，Agent 默认在这台电脑上执行命令。')
      unmountView(wrapper)
    }
  })

  it('waits until machines finish loading before showing the no-sandbox default banner on link pair', async () => {
    let resolveMachines!: (list: UserMachine[]) => void
    api.fetchMachines.mockImplementation(
      () =>
        new Promise<UserMachine[]>((resolve) => {
          resolveMachines = resolve
        })
    )
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: false })
    api.fetchPairPreviewByToken.mockResolvedValue(preview)
    nav.route.query = { pair: 'tok-slow' }
    const wrapper = await mountView()
    expect(wrapper.text()).toContain('studio.local')
    expect(wrapper.find('[data-testid="pair-no-sandbox"]').exists()).toBe(false)

    resolveMachines([machine()])
    await flushPromises()
    expect(wrapper.find('[data-testid="pair-no-sandbox"]').exists()).toBe(false)
  })

  it('walks the typed-code fallback: code → preview → confirm → waits for the terminal', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreview.mockResolvedValue(preview)
    api.confirmPair.mockResolvedValue({ status: 'confirmed' })
    const wrapper = await mountView()

    await button(wrapper, '添加设备')?.trigger('click')
    await wrapper.find('#pair-code').setValue('abcdefgh')
    await button(wrapper, '下一步')?.trigger('submit')
    await flushPromises()
    expect(api.fetchPairPreview).toHaveBeenCalledWith('ABCD-EFGH')
    expect(wrapper.text()).toContain('studio.local')
    expect(wrapper.text()).toContain('Linux · amd64')
    expect(wrapper.text()).toContain('SHA256:xyz')
    expect(wrapper.find('[data-testid="pair-link-warning"]').exists()).toBe(false)

    await wrapper.find('#pair-name').setValue('Studio')
    await button(wrapper, '确认添加')?.trigger('submit')
    await flushPromises()
    expect(api.confirmPair).toHaveBeenCalledWith('ABCD-EFGH', 'Studio')
    expect(wrapper.text()).toContain('请在电脑终端中确认配对')

    // The device shows up after the CLI finalizes; polling ends the flow,
    // and the default is read again, as a new device can change it.
    api.fetchMachines.mockResolvedValue([machine({ id: 'm-new', name: 'Studio' })])
    const defaultReads = api.fetchDefaultMachine.mock.calls.length
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(api.fetchDefaultMachine.mock.calls.length).toBe(defaultReads + 1)
    expect(wrapper.text()).not.toContain('请在电脑终端中确认配对')
    expect(wrapper.findAll('li')).toHaveLength(1)
    expect(wrapper.find('[data-testid="pair-added"]').text()).toContain('已添加 Studio')
  })

  it('opens the link mochy put in the browser: preview at once, confirm by token', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    api.fetchMachines.mockResolvedValue([machine()])
    api.fetchPairPreviewByToken.mockResolvedValue(preview)
    api.confirmPairByToken.mockResolvedValue({ status: 'confirmed' })
    nav.route.query = { pair: 'tok123', other: 'kept' }
    const wrapper = await mountView()

    // The token leaves the URL right away; other query params stay.
    expect(nav.replace).toHaveBeenCalledWith({ query: { other: 'kept' } })
    expect(api.fetchPairPreviewByToken).toHaveBeenCalledWith('tok123')
    expect(api.fetchPairPreview).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('studio.local')
    expect(wrapper.find('[data-testid="pair-link-warning"]').text()).toContain(
      '刚刚在这台电脑上运行了 mochy'
    )

    await button(wrapper, '确认添加')?.trigger('submit')
    await flushPromises()
    expect(api.confirmPairByToken).toHaveBeenCalledWith('tok123', 'studio.local')
    expect(api.confirmPair).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('正在连接')
    expect(wrapper.text()).not.toContain('请在电脑终端中确认配对')

    api.fetchMachines.mockResolvedValue([
      machine(),
      machine({ id: 'm-new', name: '', hostname: 'studio.local' }),
    ])
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(wrapper.find('[data-testid="pair-added"]').text()).toContain('已添加 studio.local')
  })

  it('falls back to typing the code when the link is used up or expired', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreviewByToken.mockRejectedValue(createHttpStatusError(404, 'nf'))
    nav.route.query = { pair: 'stale' }
    const wrapper = await mountView()
    expect(nav.replace).toHaveBeenCalledWith({ query: {} })
    expect(wrapper.find('[role="alert"]').text()).toContain('确认链接已失效')
    expect(wrapper.find('#pair-code').exists()).toBe(true)
  })

  it('previews a returned pairing once without exposing it in the URL or approving it', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreviewByToken.mockResolvedValue(preview)
    const login = browserLoginPath('/chat/settings/devices?pair=fixture')
    const target = new URL(login, window.location.origin).searchParams.get('return_to')
    window.history.replaceState(null, '', target)
    restoreLoginReturn()
    expect(window.location.search).toBe('')
    await mountView()
    expect(api.fetchPairPreviewByToken).toHaveBeenCalledExactlyOnceWith('fixture')
    expect(api.confirmPairByToken).not.toHaveBeenCalled()
    expect(takeLoginPair()).toBe('')
    window.history.replaceState(null, '', '/')
  })

  it('strips ?pair= immediately and opens pairing only after loadHost confirms pairing is enabled', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreviewByToken.mockResolvedValue(preview)
    let resolveHost!: (value: { pairing: boolean; host: UserMachine | null }) => void
    api.fetchHostMachine.mockReturnValueOnce(new Promise((resolve) => (resolveHost = resolve)))
    nav.route.query = { pair: 'tok-wait', keep: '1' }

    const wrapper = await mountView()
    expect(nav.replace).toHaveBeenCalledWith({ query: { keep: '1' } })
    expect(api.fetchPairPreviewByToken).not.toHaveBeenCalled()
    expect(api.fetchDownloadURL).not.toHaveBeenCalled()
    expect(wrapper.find('#pair-code').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('studio.local')

    resolveHost({ pairing: true, host: null })
    await flushPromises()
    expect(api.fetchPairPreviewByToken).toHaveBeenCalledWith('tok-wait')
    expect(wrapper.text()).toContain('studio.local')
  })

  it('strips ?pair= without opening pairing when pairing is disabled or loadHost fails', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchHostMachine.mockResolvedValueOnce({
      pairing: false,
      host: machine({ id: 'm-host', hostname: 'studio' }),
    })
    nav.route.query = { pair: 'tok-disabled' }
    const disabledWrapper = await mountView()
    expect(nav.replace).toHaveBeenCalledWith({ query: {} })
    expect(api.fetchPairPreviewByToken).not.toHaveBeenCalled()
    expect(api.fetchDownloadURL).not.toHaveBeenCalled()
    expect(disabledWrapper.find('#pair-code').exists()).toBe(false)
    expect(disabledWrapper.text()).toContain('不能配对其他电脑')
    unmountView(disabledWrapper)

    setActivePinia(createPinia())
    vi.clearAllMocks()
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    api.fetchHostMachine.mockRejectedValueOnce(new Error('down'))
    nav.route.query = { pair: 'tok-failed' }
    const failedWrapper = await mountView()
    expect(nav.replace).toHaveBeenCalledWith({ query: {} })
    expect(api.fetchPairPreviewByToken).not.toHaveBeenCalled()
    expect(api.fetchDownloadURL).not.toHaveBeenCalled()
    expect(failedWrapper.find('#pair-code').exists()).toBe(false)
    expect(failedWrapper.find('[role="alert"]').text()).toContain('本机信息加载失败')
  })

  it('shows the expired-code error and stays on the code step', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreview.mockRejectedValue(createHttpStatusError(404, 'nf'))
    const wrapper = await mountView()
    await button(wrapper, '添加设备')?.trigger('click')
    await wrapper.find('#pair-code').setValue('ABCD-EFGH')
    await button(wrapper, '下一步')?.trigger('submit')
    await flushPromises()
    expect(wrapper.find('[role="alert"]').text()).toContain('无效或已过期')
    expect(wrapper.find('#pair-code').exists()).toBe(true)
  })

  it('revokes only after the inline confirmation, never via window.confirm', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm')
    api.fetchMachines.mockResolvedValue([machine()])
    api.revokeMachine.mockResolvedValue(undefined)
    const wrapper = await mountView()

    await wrapper.find('button[aria-label="撤销 Laptop"]').trigger('click')
    expect(api.revokeMachine).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('撤销后该设备会立即断开')

    await button(wrapper, '取消')?.trigger('click')
    expect(wrapper.find('[data-testid="confirm-revoke"]').exists()).toBe(false)

    await wrapper.find('button[aria-label="撤销 Laptop"]').trigger('click')
    await wrapper.find('[data-testid="confirm-revoke"]').trigger('click')
    await flushPromises()
    expect(api.revokeMachine).toHaveBeenCalledWith('m-1')
    expect(wrapper.find('[data-testid="devices-empty"]').exists()).toBe(true)
    expect(confirmSpy).not.toHaveBeenCalled()
  })

  it('renames inline', async () => {
    api.fetchMachines.mockResolvedValue([machine()])
    api.renameMachine.mockResolvedValue(machine({ name: 'Work' }))
    const wrapper = await mountView()
    await wrapper.find('button[aria-label="重命名 Laptop"]').trigger('click')
    await wrapper.find('#rename-m-1').setValue('Work')
    await wrapper.find('button[aria-label="保存名称"]').trigger('submit')
    await flushPromises()
    expect(api.renameMachine).toHaveBeenCalledWith('m-1', 'Work')
    expect(wrapper.find('#rename-m-1').exists()).toBe(false)
    expect(wrapper.text()).toContain('Work')
  })

  it('finishes pairing immediately when a machine push updates the store during waiting', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    api.fetchMachines.mockResolvedValue([])
    api.fetchPairPreview.mockResolvedValue(preview)
    api.confirmPair.mockResolvedValue({ status: 'confirmed' })
    const wrapper = await mountView()

    await button(wrapper, '添加设备')?.trigger('click')
    await wrapper.find('#pair-code').setValue('abcdefgh')
    await button(wrapper, '下一步')?.trigger('submit')
    await flushPromises()
    await wrapper.find('#pair-name').setValue('Studio')
    await button(wrapper, '确认添加')?.trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('请在电脑终端中确认配对')

    // Push triggers store.load() right away; pairing completes without waiting for the 3s fallback poll.
    api.fetchMachines.mockResolvedValue([machine({ id: 'm-push', name: 'Studio' })])
    notifyMachinesChanged({ resync: false })
    await flushPromises()
    expect(wrapper.text()).not.toContain('请在电脑终端中确认配对')
    expect(wrapper.find('[data-testid="pair-added"]').text()).toContain('已添加 Studio')

    // Advancing past the 3s poll interval does not re-poll or duplicate completion.
    const listCalls = api.fetchMachines.mock.calls.length
    const defaultCalls = api.fetchDefaultMachine.mock.calls.length
    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()
    expect(api.fetchMachines.mock.calls.length).toBe(listCalls)
    expect(api.fetchDefaultMachine.mock.calls.length).toBe(defaultCalls)
  })
})
