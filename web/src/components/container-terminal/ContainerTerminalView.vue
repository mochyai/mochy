<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { Terminal, type IDisposable } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { localizeApiErrorCode } from '@/shared/api/errorMessage'
import { useI18n } from '@/shared/i18n'
import { buildTerminalWebSocketUrl, useContainerTerminalStore } from '@/features/container-terminal'
import type { TerminalServerMessage } from '@/features/container-terminal'

const props = defineProps<{ containerId: string }>()
const { t } = useI18n()
const store = useContainerTerminalStore()
const host = ref<HTMLElement | null>(null)
let terminal: Terminal | null = null
let socket: WebSocket | null = null
let detachSocketListeners: (() => void) | null = null
let resizeObserver: ResizeObserver | null = null
let resizeTimer: ReturnType<typeof setTimeout> | undefined
const disposables: IDisposable[] = []
const encoder = new TextEncoder()

const clampSize = () => ({
  cols: Math.min(500, Math.max(2, terminal?.cols ?? 80)),
  rows: Math.min(300, Math.max(1, terminal?.rows ?? 24)),
})

const sendBytes = (bytes: Uint8Array) => {
  if (socket?.readyState !== WebSocket.OPEN) return
  for (let offset = 0; offset < bytes.byteLength; offset += 64 * 1024) {
    socket.send(bytes.slice(offset, offset + 64 * 1024))
  }
}

const sendResize = () => {
  if (socket?.readyState !== WebSocket.OPEN) return
  const { cols, rows } = clampSize()
  socket.send(JSON.stringify({ type: 'resize', cols, rows }))
}

const fit = (fitAddon: FitAddon) => {
  if (!host.value || host.value.clientWidth === 0 || host.value.clientHeight === 0) return
  try {
    fitAddon.fit()
    sendResize()
  } catch {
    // The pane may be between display states; ResizeObserver retries after layout.
  }
}

const handleServerMessage = (raw: string) => {
  let message: TerminalServerMessage
  try {
    message = JSON.parse(raw) as TerminalServerMessage
  } catch {
    store.update(props.containerId, 'error', { error: t('env.termInvalidResponse') })
    return
  }
  if (message.type === 'ready') {
    store.update(props.containerId, 'ready')
    sendResize()
    return
  }
  if (message.type === 'exit') {
    store.update(props.containerId, 'exited', { exitCode: message.exitCode ?? null })
    terminal?.writeln(
      `\r\n${t('env.termProcessExited', { code: message.exitCode ?? t('env.termExitCodeUnknown') })}`
    )
    return
  }
  store.update(props.containerId, 'error', {
    error: localizeApiErrorCode(message.code) || message.message || t('env.termUnexpectedEnd'),
  })
}

const arrayBufferBytes = (data: unknown): Uint8Array | null => {
  if (data instanceof ArrayBuffer) return new Uint8Array(data)
  if (ArrayBuffer.isView(data)) {
    return new Uint8Array(data.buffer, data.byteOffset, data.byteLength)
  }
  if (Object.prototype.toString.call(data) === '[object ArrayBuffer]') {
    return new Uint8Array(data as ArrayBuffer)
  }
  return null
}

const disconnectSocket = (closeReason?: string) => {
  detachSocketListeners?.()
  detachSocketListeners = null
  const current = socket
  socket = null
  if (!current) return
  if (current.readyState === WebSocket.OPEN) current.close(1000, closeReason ?? 'terminal reset')
  else if (current.readyState === WebSocket.CONNECTING) current.close()
}

const connect = (fitAddon: FitAddon) => {
  disconnectSocket('terminal retry')
  const { cols, rows } = clampSize()
  const current = new WebSocket(
    buildTerminalWebSocketUrl(props.containerId, cols, rows),
    'terminal.v1'
  )
  socket = current
  current.binaryType = 'arraybuffer'
  let active = true

  const onMessage = (event: MessageEvent) => {
    if (!active || socket !== current) return
    if (typeof event.data === 'string') {
      handleServerMessage(event.data)
    } else if (event.data instanceof Blob) {
      void event.data.arrayBuffer().then((data) => {
        if (active && socket === current) terminal?.write(new Uint8Array(data))
      })
    } else {
      const bytes = arrayBufferBytes(event.data)
      if (bytes) terminal?.write(bytes)
    }
  }
  const onOpen = () => {
    if (!active || socket !== current) return
    fit(fitAddon)
  }
  const onError = () => {
    if (!active || socket !== current) return
    store.update(props.containerId, 'error', { error: t('env.termSocketError') })
  }
  const onClose = () => {
    if (!active || socket !== current) return
    const tab = store.tabs.find((item) => item.containerId === props.containerId)
    if (tab && tab.status !== 'exited' && tab.status !== 'error') {
      store.update(props.containerId, 'disconnected', {
        error: t('env.termSocketClosed'),
      })
    }
  }

  current.addEventListener('message', onMessage)
  current.addEventListener('open', onOpen)
  current.addEventListener('error', onError)
  current.addEventListener('close', onClose)
  detachSocketListeners = () => {
    active = false
    current.removeEventListener?.('message', onMessage)
    current.removeEventListener?.('open', onOpen)
    current.removeEventListener?.('error', onError)
    current.removeEventListener?.('close', onClose)
  }
}

const focusTerminal = () => terminal?.focus()

onMounted(async () => {
  await nextTick()
  if (!host.value) return
  const fitAddon = new FitAddon()
  terminal = new Terminal({
    allowTransparency: true,
    convertEol: false,
    cursorBlink: true,
    cursorStyle: 'bar',
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
    fontSize: 13,
    lineHeight: 1.25,
    scrollback: 5000,
    theme: {
      background: 'rgba(0, 0, 0, 0)',
      foreground: '#e5e7eb',
      cursor: '#93c5fd',
      selectionBackground: '#334155',
    },
  })
  terminal.loadAddon(fitAddon)
  terminal.open(host.value)
  disposables.push(
    terminal.onData((data) => sendBytes(encoder.encode(data))),
    terminal.onBinary((data) => sendBytes(Uint8Array.from(data, (char) => char.charCodeAt(0)))),
    terminal.parser.registerOscHandler(0, () => true),
    terminal.parser.registerOscHandler(2, () => true),
    terminal.parser.registerOscHandler(8, () => true),
    terminal.parser.registerOscHandler(52, () => true)
  )
  resizeObserver = new ResizeObserver(() => {
    if (resizeTimer !== undefined) clearTimeout(resizeTimer)
    resizeTimer = setTimeout(() => fit(fitAddon), 40)
  })
  resizeObserver.observe(host.value)
  fit(fitAddon)
  connect(fitAddon)
})

onBeforeUnmount(() => {
  if (resizeTimer !== undefined) clearTimeout(resizeTimer)
  resizeObserver?.disconnect()
  for (const disposable of disposables) disposable.dispose()
  disconnectSocket('terminal tab closed')
  terminal?.dispose()
  terminal = null
})
</script>

<template>
  <div
    ref="host"
    class="container-terminal-host h-full min-h-0 w-full overflow-hidden"
    role="application"
    :aria-label="t('env.termHostAria', { id: containerId.slice(0, 8) })"
    @pointerdown="focusTerminal"
  />
</template>

<style scoped>
.container-terminal-host :deep(.xterm) {
  height: 100%;
  padding: 12px;
}

.container-terminal-host :deep(.xterm-viewport) {
  scrollbar-color: rgb(100 116 139 / 45%) transparent;
}
</style>
