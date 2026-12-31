import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { setLocalePreference } from '@/shared/i18n'
import { useContainerTerminalStore } from '@/features/container-terminal'

const xtermState = vi.hoisted(() => ({
  onData: undefined as ((data: string) => void) | undefined,
  onBinary: undefined as ((data: string) => void) | undefined,
  writes: [] as Array<string | Uint8Array>,
  disposed: false,
  focused: false,
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    cols = 80
    rows = 24
    parser = { registerOscHandler: vi.fn(() => ({ dispose: vi.fn() })) }
    loadAddon = vi.fn()
    open = vi.fn()
    onData(callback: (data: string) => void) {
      xtermState.onData = callback
      return { dispose: vi.fn() }
    }
    onBinary(callback: (data: string) => void) {
      xtermState.onBinary = callback
      return { dispose: vi.fn() }
    }
    write(data: string | Uint8Array) {
      xtermState.writes.push(data)
    }
    writeln(data: string) {
      xtermState.writes.push(data)
    }
    focus() {
      xtermState.focused = true
    }
    dispose() {
      xtermState.disposed = true
    }
  },
}))

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = vi.fn()
  },
}))

class MockWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSED = 3
  static instances: MockWebSocket[] = []
  readonly url: string
  readonly protocol: string
  readyState = MockWebSocket.CONNECTING
  binaryType = ''
  sent: Array<string | ArrayBufferLike | Blob | ArrayBufferView> = []
  close = vi.fn(() => {
    this.readyState = MockWebSocket.CLOSED
  })
  private listeners = new Map<string, Array<(event: MessageEvent) => void>>()

  constructor(url: string, protocol: string) {
    this.url = url
    this.protocol = protocol
    MockWebSocket.instances.push(this)
  }

  addEventListener(type: string, listener: (event: MessageEvent) => void) {
    const listeners = this.listeners.get(type) ?? []
    listeners.push(listener)
    this.listeners.set(type, listeners)
  }

  removeEventListener(type: string, listener: (event: MessageEvent) => void) {
    const listeners = this.listeners.get(type)
    if (!listeners) return
    this.listeners.set(
      type,
      listeners.filter((fn) => fn !== listener)
    )
  }

  send(data: string | ArrayBufferLike | Blob | ArrayBufferView) {
    this.sent.push(data)
  }

  emit(type: string, data?: unknown) {
    if (type === 'open') this.readyState = MockWebSocket.OPEN
    for (const listener of this.listeners.get(type) ?? []) {
      listener({ data } as MessageEvent)
    }
  }
}

describe('ContainerTerminalView', () => {
  beforeEach(() => {
    MockWebSocket.instances = []
    xtermState.onData = undefined
    xtermState.onBinary = undefined
    xtermState.writes = []
    xtermState.disposed = false
    xtermState.focused = false
    vi.stubGlobal('WebSocket', MockWebSocket)
  })

  afterEach(() => {
    setLocalePreference('zh-CN')
    vi.unstubAllGlobals()
  })

  it('connects with terminal.v1, transports UTF-8 bytes, resizes, and disposes', async () => {
    const store = useContainerTerminalStore()
    store.tabs.push({
      containerId: 'container/id',
      label: 'container',
      status: 'connecting',
      error: '',
      exitCode: null,
      generation: 0,
    })
    store.activeContainerId = 'container/id'
    const component = (await import('./ContainerTerminalView.vue')).default
    const wrapper = mount(component, { props: { containerId: 'container/id' } })
    await flushPromises()

    const socket = MockWebSocket.instances[0]
    expect(socket?.protocol).toBe('terminal.v1')
    expect(socket?.url).toContain('/api/environments/container%2Fid/terminal?cols=80&rows=24')
    socket?.emit('open')
    socket?.emit('message', JSON.stringify({ type: 'ready' }))
    expect(store.activeTab?.status).toBe('ready')
    expect(socket?.sent).toContain(JSON.stringify({ type: 'resize', cols: 80, rows: 24 }))

    xtermState.onData?.('你好')
    const bytes = socket?.sent.find((item) => ArrayBuffer.isView(item)) as Uint8Array
    expect(bytes).toBeDefined()
    expect(new TextDecoder().decode(bytes)).toBe('你好')

    socket?.emit('message', new TextEncoder().encode('output').buffer)
    expect(new TextDecoder().decode(xtermState.writes[0] as Uint8Array)).toBe('output')
    await wrapper.trigger('pointerdown')
    expect(xtermState.focused).toBe(true)

    wrapper.unmount()
    expect(socket?.close).toHaveBeenCalledWith(1000, 'terminal tab closed')
    expect(xtermState.disposed).toBe(true)
  })

  it('maps server exit, error, and unexpected close states without reconnecting old shells', async () => {
    const store = useContainerTerminalStore()
    store.tabs.push({
      containerId: 'c1',
      label: 'c1',
      status: 'connecting',
      error: '',
      exitCode: null,
      generation: 0,
    })
    store.activeContainerId = 'c1'
    const component = (await import('./ContainerTerminalView.vue')).default
    const wrapper = mount(component, { props: { containerId: 'c1' } })
    await flushPromises()
    const socket = MockWebSocket.instances[0]
    socket?.emit('open')
    socket?.emit('message', JSON.stringify({ type: 'exit', exitCode: 9 }))
    expect(store.activeTab).toMatchObject({ status: 'exited', exitCode: 9 })

    store.update('c1', 'ready')
    socket?.emit('close')
    expect(store.activeTab).toMatchObject({
      status: 'disconnected',
      error: expect.stringContaining('新终端'),
    })

    socket?.emit('message', JSON.stringify({ type: 'error', message: 'limit reached' }))
    expect(store.activeTab).toMatchObject({ status: 'error', error: 'limit reached' })

    setLocalePreference('en')
    socket?.emit(
      'message',
      JSON.stringify({
        type: 'error',
        code: 'sandbox_locked',
        message: '当前账号暂不可用云端沙箱',
      })
    )
    expect(store.activeTab).toMatchObject({
      status: 'error',
      error: 'Cloud sandboxes are currently unavailable for this account',
    })
    wrapper.unmount()
  })

  it('detaches old socket close/error listeners so late events after retry never overwrite new state', async () => {
    const store = useContainerTerminalStore()
    store.tabs.push({
      containerId: 'c-retry',
      label: 'c-retry',
      status: 'connecting',
      error: '',
      exitCode: null,
      generation: 0,
    })
    store.activeContainerId = 'c-retry'
    const component = (await import('./ContainerTerminalView.vue')).default

    const first = mount(component, { props: { containerId: 'c-retry' } })
    await flushPromises()
    const oldSocket = MockWebSocket.instances[0]
    oldSocket?.emit('open')
    oldSocket?.emit('message', JSON.stringify({ type: 'ready' }))
    expect(store.activeTab?.status).toBe('ready')

    // Simulate retry: store resets tab to connecting, old view unmounts, new view mounts.
    store.retry('c-retry')
    first.unmount()
    const second = mount(component, { props: { containerId: 'c-retry' } })
    await flushPromises()
    const newSocket = MockWebSocket.instances[1]
    newSocket?.emit('open')
    newSocket?.emit('message', JSON.stringify({ type: 'ready' }))
    expect(store.activeTab?.status).toBe('ready')

    // Late close/error events from the replaced socket must be ignored.
    oldSocket?.emit('error')
    oldSocket?.emit('close')
    expect(store.activeTab).toMatchObject({ status: 'ready', error: '' })

    second.unmount()
  })
})
