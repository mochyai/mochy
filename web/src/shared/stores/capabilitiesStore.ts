import { onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { fetchCapabilities, type PreviewMode } from '@/shared/api/capabilitiesApi'
import {
  getRuntimeApiOrigin,
  onRuntimeApiOriginChange,
  runtimeIdentity,
  setRuntimeIdentity,
} from '@/shared/api/base'
import { setRuntimeClientExecutorEnabled } from '@/shared/services/clientExecutor'

// What each API origin answered last, so a reload draws the navigation it ends
// up with from the first frame instead of growing tabs a round trip later.
const LAST_KNOWN_PREFIX = 'eino_flow_ui:v1:capabilities:'
interface LastKnown {
  identity?: string
  cloudSpace: boolean
  sandboxes: string[]
  machinesEnabled?: boolean
  clientExecutor?: boolean
  extensions?: string[]
}
const lastKnownKey = (origin: string) => `${LAST_KNOWN_PREFIX}${origin}`

const readLastKnown = (origin: string): LastKnown | null => {
  try {
    const value = JSON.parse(localStorage.getItem(lastKnownKey(origin)) ?? 'null')
    return (value?.identity === undefined || typeof value.identity === 'string') &&
      typeof value?.cloudSpace === 'boolean' &&
      Array.isArray(value.sandboxes) &&
      value.sandboxes.every((s: unknown) => typeof s === 'string') &&
      (value.machinesEnabled === undefined || typeof value.machinesEnabled === 'boolean') &&
      (value.clientExecutor === undefined || typeof value.clientExecutor === 'boolean') &&
      (value.extensions === undefined ||
        (Array.isArray(value.extensions) &&
          value.extensions.every((s: unknown) => typeof s === 'string')))
      ? value
      : null
  } catch {
    return null
  }
}

const writeLastKnown = (origin: string, value: LastKnown) => {
  try {
    localStorage.setItem(lastKnownKey(origin), JSON.stringify(value))
  } catch {
    // Without it the next reload starts hidden, as on a first visit.
  }
}

export const useCapabilitiesStore = defineStore('capabilities', () => {
  // Hidden until this origin has answered once, so desktop never flashes
  // unavailable nav entries on its first boot.
  const lastKnown = readLastKnown(getRuntimeApiOrigin())
  setRuntimeIdentity(lastKnown?.identity ?? '')
  const cloudSpace = ref(lastKnown?.cloudSpace ?? false)
  const sandboxes = ref<string[]>(lastKnown?.sandboxes ?? [])
  const machinesEnabled = ref(lastKnown?.machinesEnabled ?? false)
  const clientExecutor = ref(lastKnown?.clientExecutor ?? false)
  setRuntimeClientExecutorEnabled(lastKnown?.clientExecutor ?? null)
  const sandboxTiers = ref<string[]>([])
  const sandboxProfiles = ref<string[]>([])
  const previewMode = ref<PreviewMode>('disabled')
  const isolationAvailable = ref(false)
  const strongIsolation = ref(false)
  const blobPublicUrl = ref<boolean | null>(null)
  const blobPublicOrigin = ref('')
  const extensions = ref<string[]>(lastKnown?.extensions ?? [])
  const memory = ref(false)
  const loaded = ref(false)

  let version = 0
  let inflight: Promise<void> | null = null

  const applyOrigin = (origin: string) => {
    version++
    inflight = null
    const cached = readLastKnown(origin)
    setRuntimeIdentity(cached?.identity ?? '')
    cloudSpace.value = cached?.cloudSpace ?? false
    sandboxes.value = cached?.sandboxes ?? []
    machinesEnabled.value = cached?.machinesEnabled ?? false
    clientExecutor.value = cached?.clientExecutor ?? false
    setRuntimeClientExecutorEnabled(cached?.clientExecutor ?? null)
    sandboxTiers.value = []
    sandboxProfiles.value = []
    previewMode.value = 'disabled'
    isolationAvailable.value = false
    strongIsolation.value = false
    blobPublicUrl.value = null
    blobPublicOrigin.value = ''
    extensions.value = cached?.extensions ?? []
    memory.value = false
    loaded.value = false
  }
  const stopOrigin = onRuntimeApiOriginChange(applyOrigin)
  onScopeDispose(stopOrigin, true)

  const load = async (force = false): Promise<void> => {
    if (loaded.value && !force) return
    if (inflight && !force) return inflight
    const origin = getRuntimeApiOrigin()
    const current = ++version
    const task = (async () => {
      try {
        const caps = await fetchCapabilities()
        if (current !== version || getRuntimeApiOrigin() !== origin) return
        setRuntimeIdentity(caps.identity)
        cloudSpace.value = caps.cloudSpace
        sandboxes.value = caps.sandboxes
        machinesEnabled.value = caps.machinesEnabled === true
        clientExecutor.value = caps.clientExecutor === true
        setRuntimeClientExecutorEnabled(clientExecutor.value)
        sandboxTiers.value = Array.isArray(caps.sandboxTiers) ? caps.sandboxTiers : []
        sandboxProfiles.value = Array.isArray(caps.sandboxProfiles) ? caps.sandboxProfiles : []
        previewMode.value = caps.previewMode === 'isolated_proxy' ? 'isolated_proxy' : 'disabled'
        isolationAvailable.value = caps.isolationAvailable === true
        strongIsolation.value = caps.strongIsolation === true
        blobPublicUrl.value = caps.blobPublicUrl === true
        blobPublicOrigin.value =
          typeof caps.blobPublicOrigin === 'string' ? caps.blobPublicOrigin : ''
        extensions.value = caps.extensions ?? []
        memory.value = caps.memory
        loaded.value = true
        writeLastKnown(origin, {
          identity: caps.identity,
          cloudSpace: caps.cloudSpace,
          sandboxes: caps.sandboxes,
          machinesEnabled: caps.machinesEnabled === true,
          clientExecutor: caps.clientExecutor === true,
          extensions: caps.extensions ?? [],
        })
      } catch {
        // Keep what is shown so transient boot failures never throw or flash
        // destinations; loaded stays false so a later load() retries.
      } finally {
        if (current === version) inflight = null
      }
    })()
    inflight = task
    return task
  }

  return {
    identity: runtimeIdentity,
    cloudSpace,
    sandboxes,
    machinesEnabled,
    clientExecutor,
    sandboxTiers,
    sandboxProfiles,
    previewMode,
    isolationAvailable,
    strongIsolation,
    blobPublicUrl,
    blobPublicOrigin,
    extensions,
    memory,
    loaded,
    load,
  }
})
