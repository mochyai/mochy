import { onScopeDispose, watch } from 'vue'
import { useMachineStore } from '../stores/machineStore'
import type { UserMachine } from '../types'

// Fallback poll cadence while waiting for local CLI confirmation if SSE is offline.
// Capped so an abandoned pairing never polls forever.
const PAIR_POLL_MS = 3000
const PAIR_POLL_MAX = 60

export function usePairCompletion(options: {
  onPaired: (machine: UserMachine) => void
  onTimeout: () => void
}) {
  const store = useMachineStore()
  let active = false
  let session = 0
  let knownIds = new Set<string>()
  let pollTimer: ReturnType<typeof setTimeout> | undefined

  const stop = () => {
    active = false
    session += 1
    knownIds = new Set<string>()
    clearTimeout(pollTimer)
    pollTimer = undefined
  }

  const findAddedMachine = () => store.machines.find((m) => !knownIds.has(m.id))

  const complete = (added: UserMachine) => {
    if (!active) return
    stop()
    options.onPaired(added)
  }

  watch(
    () => store.machines,
    () => {
      if (!active) return
      const added = findAddedMachine()
      if (added) complete(added)
    }
  )

  const snapshotKnown = async (): Promise<Set<string>> => {
    if (!store.loaded) await store.load()
    return new Set(store.machines.map((m) => m.id))
  }

  const startWaiting = (known: Set<string>) => {
    stop()
    active = true
    const currentSession = session
    knownIds = known
    const immediate = findAddedMachine()
    if (immediate) {
      complete(immediate)
      return
    }
    let polls = 0
    const scheduleNextPoll = () => {
      pollTimer = setTimeout(async () => {
        pollTimer = undefined
        if (!active || session !== currentSession) return
        polls += 1
        await store.pollMachines()
        if (!active || session !== currentSession) return
        const added = findAddedMachine()
        if (added) {
          complete(added)
          return
        }
        if (polls >= PAIR_POLL_MAX) {
          stop()
          options.onTimeout()
          return
        }
        scheduleNextPoll()
      }, PAIR_POLL_MS)
    }
    scheduleNextPoll()
  }

  onScopeDispose(stop)

  return { snapshotKnown, startWaiting, stop }
}
