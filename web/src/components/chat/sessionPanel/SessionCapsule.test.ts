import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchSessionMachine: vi.fn(),
  putSessionMachine: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  fetchHostMachine: vi.fn(),
}))
vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...api,
}))

import SessionCapsule from './SessionCapsule.vue'
import { machine } from './testSupport'

const render = async (conversationId: string | null = 'thread-1', running = 3) => {
  const wrapper = mount(SessionCapsule, { props: { conversationId, open: false, running } })
  await flushPromises()
  return wrapper
}
const capsule = (w: Awaited<ReturnType<typeof render>>) => w.get('[data-session-capsule]')

describe('SessionCapsule: the header says what the session holds', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    api.fetchMachines.mockResolvedValue([machine()])
    api.fetchSessionMachine.mockResolvedValue('m-1')
    // A server with a sandbox: a computer is a choice, so its mount shows.
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    api.fetchHostMachine.mockResolvedValue({
      pairing: false,
      host: machine({ id: 'm-host', name: '', hostname: '', online: true }),
    })
  })

  it('reads only the current mount once a parked chat becomes active', async () => {
    const w = mount(SessionCapsule, {
      props: { conversationId: 'thread-1', active: false, open: false, running: 0 },
    })
    await w.setProps({ conversationId: 'thread-2' })
    await flushPromises()
    expect(api.fetchMachines).not.toHaveBeenCalled()
    expect(api.fetchDefaultMachine).not.toHaveBeenCalled()
    expect(api.fetchSessionMachine).not.toHaveBeenCalled()

    await w.setProps({ active: true })
    await flushPromises()
    expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
    expect(api.fetchSessionMachine).toHaveBeenCalledExactlyOnceWith('thread-2')
    expect(capsule(w).attributes('aria-label')).toContain('已挂载 MacBook Pro')
  })

  it('shows a mounted, online computer and how many things run', async () => {
    const w = await render()
    expect(capsule(w).find('.ms-lamp-ok').exists()).toBe(true)
    expect(capsule(w).find('.running').text()).toBe('3')
    expect(capsule(w).attributes('aria-label')).toBe('会话面板，已挂载 MacBook Pro，3 个运行中')
  })

  it('marks a mounted computer that went offline', async () => {
    api.fetchMachines.mockResolvedValue([machine({ online: false })])
    const w = await render()
    expect(capsule(w).find('.ms-lamp-off').exists()).toBe(true)
    expect(capsule(w).attributes('aria-label')).toContain('已挂载 MacBook Pro（离线）')
  })

  it('falls back to a plain panel icon with no computer and nothing running', async () => {
    api.fetchSessionMachine.mockResolvedValue('')
    const w = await render('thread-1', 0)
    expect(capsule(w).classes()).toContain('header-island-btn-icon')
    expect(capsule(w).find('.running').exists()).toBe(false)
    expect(capsule(w).attributes('aria-label')).toBe('会话面板')
  })

  it('reads the devices and the mount of a saved conversation, again when it changes', async () => {
    const w = await render('thread-1')
    expect(api.fetchMachines).toHaveBeenCalledTimes(1)
    expect(api.fetchSessionMachine).toHaveBeenCalledWith('thread-1')
    await w.setProps({ conversationId: 'thread-2' })
    await flushPromises()
    expect(api.fetchSessionMachine).toHaveBeenLastCalledWith('thread-2')
  })

  it('does not ask the server about a draft, which is no conversation yet', async () => {
    await render(null)
    expect(api.fetchSessionMachine).not.toHaveBeenCalled()
  })

  it('shows the owner’s default machine on a new conversation, offline or the host', async () => {
    api.fetchMachines.mockResolvedValue([machine({ online: false })])
    api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-1', hostId: 'm-host' })
    const w = await render(null, 0)
    expect(capsule(w).attributes('aria-label')).toBe('会话面板，已挂载 MacBook Pro（离线）')

    setActivePinia(createPinia())
    api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-host', hostId: 'm-host' })
    const host = await render(null, 0)
    expect(capsule(host).attributes('aria-label')).toBe('会话面板，已挂载 本机')
  })

  it('shows the host mounted on a saved conversation', async () => {
    api.fetchSessionMachine.mockResolvedValue('m-host')
    api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-host', hostId: 'm-host' })
    const w = await render('thread-1', 0)
    expect(capsule(w).attributes('aria-label')).toBe('会话面板，已挂载 本机')
  })

  it('shows no computer where this server’s own host is the only place to work', async () => {
    api.fetchMachines.mockResolvedValue([])
    api.fetchSessionMachine.mockResolvedValue('m-host')
    api.fetchDefaultMachine.mockResolvedValue({
      machineId: 'm-host',
      hostId: 'm-host',
      sandbox: false,
    })
    const w = await render('thread-1', 0)
    expect(capsule(w).classes()).toContain('header-island-btn-icon')
    expect(capsule(w).attributes('aria-label')).toBe('会话面板')
  })

  it('says it is open', async () => {
    const w = await render()
    await w.setProps({ open: true })
    expect(capsule(w).attributes('aria-expanded')).toBe('true')
  })

  it('shows calm locked state and focus name when envLocked is enabled', async () => {
    const w = mount(SessionCapsule, {
      props: { conversationId: 'thread-1', open: false, running: 0, envLocked: true },
    })
    await flushPromises()
    expect(capsule(w).attributes('data-state')).toBe('locked')
    expect(capsule(w).attributes('aria-label')).toContain('已锁定环境 · MacBook Pro')
    expect(capsule(w).text()).toContain('MacBook Pro')
  })
})
