import { onScopeDispose, watch } from 'vue'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'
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
  let polling = false
  let knownIds = new Set<string>()
  let pollTimer: ReturnType<typeof setInterval> | undefined

  const stop = () => {
    active = false
    session += 1
    polling = false
    knownIds = new Set<string>()
    clearInterval(pollTimer)
    pollTimer = undefined
  }

  const findAddedMachine = () => store.machines.find((m) => !knownIds.has(m.id))

  const complete = (added: UserMachine, viaPoll: boolean) => {
    if (!active) return
    stop()
    // Push-driven completion already passed through onMachinesChanged (which refreshed
    // machines, default, host, and primed environment lists). Poll-driven completion
    // notifies all subscribers through the same unified entry point.
    if (viaPoll) {
      notifyMachinesChanged({ resync: false })
    }
    options.onPaired(added)
  }

  watch(
    () => store.machines,
    () => {
      if (!active || polling) return
      const added = findAddedMachine()
      if (added) complete(added, false)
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
      complete(immediate, false)
      return
    }
    let polls = 0
    pollTimer = setInterval(async () => {
      if (!active || session !== currentSession) {
        clearInterval(pollTimer)
        pollTimer = undefined
        return
      }
      polls += 1
      polling = true
      try {
        await store.load()
      } finally {
        polling = false
      }
      if (!active || session !== currentSession) return
      const added = findAddedMachine()
      if (added) {
        complete(added, true)
        return
      }
      if (polls >= PAIR_POLL_MAX) {
        stop()
        options.onTimeout()
      }
    }, PAIR_POLL_MS)
  }

  onScopeDispose(stop)

  return { snapshotKnown, startWaiting, stop }
}
