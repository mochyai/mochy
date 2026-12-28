import { onScopeDispose, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import { onRuntimeApiOriginChange } from '@/shared/api/base'
import { onAccountReset } from '@/shared/lib/accountReset'
import { debounce } from '@/shared/lib/debounce'
import {
  fetchAgents,
  fetchRegistrySkills,
  fetchRegistryTools,
  reorderAgents,
} from '@/features/agent/api/agentApi'
import type { Agent, AgentConfiguration, SkillCatalogEntry } from '@/features/agent/types'

export const useAgentStore = defineStore('agent', () => {
  const agents = ref<Agent[]>([])
  const isLoading = ref(false)
  const loaded = ref(false)
  const resetSeq = ref(0)
  const defaultConfig = ref<AgentConfiguration | null>(null)
  const registryTools = ref<string[]>([])
  const registrySkills = ref<SkillCatalogEntry[]>([])
  const acceptedRun = shallowRef<{ seq: number; branch: string; runId: string } | null>(null)
  let acceptedRunSeq = 0

  const recordAcceptedRun = (branch: string, runId: string) => {
    if (!branch || !runId) return
    acceptedRun.value = { seq: ++acceptedRunSeq, branch, runId }
  }

  // Chat and settings share the registry. Only a newer successful load supersedes an older one.
  let registrySeq = 0
  let appliedRegistrySeq = 0
  const loadRegistry = async () => {
    const seq = ++registrySeq
    try {
      const [toolsRes, skillsRes] = await Promise.all([fetchRegistryTools(), fetchRegistrySkills()])
      if (seq > appliedRegistrySeq) {
        appliedRegistrySeq = seq
        registryTools.value = toolsRes.tools ?? []
        registrySkills.value = skillsRes.skills ?? []
      }
      return true
    } catch (error) {
      console.error('Failed to load registry:', error)
      return false
    }
  }

  // Coordinator state: coalesces concurrent loads, re-fetches when an invalidation
  // arrives mid-flight, drops responses older than local writes or account switches,
  // and defers background refreshes while a drag-reorder is pending.
  let fetchSeq = 0
  let localWriteSeq = 0
  let activeFetch: Promise<boolean> | null = null
  let staleDuringFetch = false
  let foregroundWaiters = 0
  let pendingReorder = false
  let deferredRefresh = false
  let reorderSeq = 0

  const loadAgents = (options: { silent?: boolean } = {}): Promise<boolean> => {
    const silent = options.silent === true
    if (silent && pendingReorder) {
      deferredRefresh = true
      return Promise.resolve(true)
    }
    if (!silent) {
      foregroundWaiters++
      isLoading.value = true
    }
    const finishForeground = () => {
      if (!silent) {
        foregroundWaiters = Math.max(0, foregroundWaiters - 1)
        if (foregroundWaiters === 0) isLoading.value = false
      }
    }
    if (activeFetch) {
      staleDuringFetch = true
      return activeFetch.finally(finishForeground)
    }
    let loop!: Promise<boolean>
    // eslint-disable-next-line prefer-const -- self-referenced inside async finally block before assignment
    loop = (async (): Promise<boolean> => {
      let lastOk = true
      while (true) {
        staleDuringFetch = false
        const seq = ++fetchSeq
        const writeAtStart = localWriteSeq
        const resetAtStart = resetSeq.value
        try {
          const response = await fetchAgents()
          if (resetSeq.value !== resetAtStart || fetchSeq !== seq) {
            lastOk = true
            break
          }
          if (localWriteSeq !== writeAtStart) {
            // A local write landed while this GET was in flight: drop the older snapshot
            // and trigger one follow-up fetch so concurrent remote edits aren't missed.
            staleDuringFetch = true
          } else if (!staleDuringFetch) {
            if (!pendingReorder || foregroundWaiters > 0) {
              const fresh = response.agents ?? []
              if (pendingReorder) {
                deferredRefresh = true
                const byId = new Map(fresh.map((a) => [a.id, a]))
                const kept = agents.value.flatMap((a) => {
                  const hit = byId.get(a.id)
                  if (!hit) return []
                  byId.delete(a.id)
                  return [hit]
                })
                agents.value = [...kept, ...byId.values()]
              } else {
                agents.value = fresh
              }
              defaultConfig.value = response.default_config ?? null
              loaded.value = true
            } else {
              deferredRefresh = true
            }
          }
          lastOk = true
        } catch (error) {
          console.error('Failed to load agents:', error)
          lastOk = false
        }
        if (resetSeq.value !== resetAtStart) break
        if (staleDuringFetch) {
          if (!pendingReorder || foregroundWaiters > 0) continue
          deferredRefresh = true
        }
        break
      }
      if (activeFetch === loop) activeFetch = null
      return lastOk
    })()
    activeFetch = loop
    return loop.finally(finishForeground)
  }

  const refreshInBackground = (): Promise<boolean> => loadAgents({ silent: true })

  const upsertAgent = (agent: Agent) => {
    const idx = agents.value.findIndex((a) => a.id === agent.id)
    const existing = idx >= 0 ? agents.value[idx] : undefined
    if (existing && agent.version < existing.version) return
    localWriteSeq++
    agents.value =
      idx >= 0
        ? agents.value.map((item, i) => (i === idx ? agent : item))
        : [...agents.value, agent]
  }

  const removeAgent = (id: string) => {
    localWriteSeq++
    agents.value = agents.value.filter((a) => a.id !== id)
  }

  const debouncedReorder = debounce((ids: string[], seq: number) => {
    void reorderAgents(ids)
      .catch((err) => console.warn('Failed to persist agent reorder:', err))
      .finally(() => {
        if (reorderSeq !== seq) return
        pendingReorder = false
        if (deferredRefresh) {
          deferredRefresh = false
          void refreshInBackground()
        }
      })
  }, 300)

  const reorderAgent = (fromIndex: number, toIndex: number): boolean => {
    if (
      fromIndex < 0 ||
      fromIndex >= agents.value.length ||
      toIndex < 0 ||
      toIndex >= agents.value.length ||
      fromIndex === toIndex
    )
      return false
    const next = [...agents.value]
    const [item] = next.splice(fromIndex, 1)
    if (!item) return false
    next.splice(toIndex, 0, item)
    agents.value = next
    localWriteSeq++
    pendingReorder = true
    const seq = ++reorderSeq
    debouncedReorder(
      agents.value.map((a) => a.id),
      seq
    )
    return true
  }

  const reset = () => {
    appliedRegistrySeq = registrySeq
    registryTools.value = []
    registrySkills.value = []
    fetchSeq++
    localWriteSeq++
    reorderSeq++
    activeFetch = null
    staleDuringFetch = false
    deferredRefresh = false
    pendingReorder = false
    debouncedReorder.cancel()
    agents.value = []
    defaultConfig.value = null
    loaded.value = false
    acceptedRun.value = null
    resetSeq.value++
  }

  const stopOrigin = onRuntimeApiOriginChange(reset)
  const stopAccountReset = onAccountReset(reset)
  onScopeDispose(() => {
    stopOrigin()
    stopAccountReset()
    debouncedReorder.cancel()
  }, true)

  return {
    agents,
    isLoading,
    loaded,
    resetSeq,
    defaultConfig,
    registryTools,
    registrySkills,
    acceptedRun,
    recordAcceptedRun,
    loadAgents,
    loadRegistry,
    refreshInBackground,
    upsertAgent,
    removeAgent,
    reorderAgent,
    reset,
  }
})
