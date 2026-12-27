import { computed, inject, provide, type InjectionKey, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { BackgroundTaskStatus, ToolCallState } from '../types'
import { parseBackgroundTaskMeta } from '../mappers/displayMetadata'
import { useTreeList } from './treeList'

export interface TaskAgent {
  parent_session_id: string
  parent_run_id: string
  session_id: string
  call_id: string
  started_at: string
  active_id?: string
}

export interface BackgroundTask {
  session_id?: string
  id: string
  call_id: string
  run_id: string
  tool: string
  status: BackgroundTaskStatus
  failure_reason?: string
  created_at: string
  started_at: string
  finished_at?: string
  cancel_requested_at?: string
  /** A sub-agent's model rounds ended so far. */
  rounds?: number
}

export const backgroundTaskLabels: Record<BackgroundTask['status'], string> = {
  get running() {
    return t('session.bgTask.running')
  },
  get completed() {
    return t('session.bgTask.completed')
  },
  get failed() {
    return t('session.bgTask.failed')
  },
  get cancelled() {
    return t('session.bgTask.cancelled')
  },
  get timed_out() {
    return t('session.bgTask.timed_out')
  },
  get interrupted() {
    return t('session.bgTask.interrupted')
  },
}

export function backgroundTaskId(call: ToolCallState): string | undefined {
  const meta = parseBackgroundTaskMeta(call.meta?.backgroundTask)
  if (meta) return meta.task_id
  // Compatibility with receipts persisted before structured metadata was introduced.
  if (!call.result) return undefined
  try {
    const receipt: unknown = JSON.parse(call.result)
    if (
      !receipt ||
      typeof receipt !== 'object' ||
      !('status' in receipt) ||
      receipt.status !== 'running'
    )
      return undefined
    if ('task_id' in receipt && typeof receipt.task_id === 'string') return receipt.task_id
  } catch {
    return undefined
  }
  return undefined
}

interface BackgroundTasksContext {
  tasks: Ref<BackgroundTask[]>
  cancel: (taskId: string) => Promise<void>
  /** Any of them still runs. */
  running: Readonly<Ref<boolean>>
}

export const backgroundTasksKey: InjectionKey<BackgroundTasksContext> = Symbol('backgroundTasks')

/** One task's live state from the conversation's task list; running until the list says otherwise. */
export function useBackgroundTask(taskId: () => string | undefined) {
  const context = inject(backgroundTasksKey, undefined)
  const task = computed(() => {
    const id = taskId()
    return id ? context?.tasks.value.find((task) => task.id === id) : undefined
  })
  const running = computed(() => !!taskId() && (task.value?.status ?? 'running') === 'running')
  return { context, task, running }
}

export function useBackgroundTasks(
  conversationId: Ref<string | null | undefined>,
  treeId?: Ref<string | null | undefined>,
  panelOpen?: Ref<boolean>
) {
  const {
    items: tasks,
    snapshot,
    refresh,
    cancel,
  } = useTreeList<BackgroundTask, 'tasks', { agents?: TaskAgent[] }>(conversationId, 'tasks', {
    treeId,
    query: () => (panelOpen?.value ? '?agents=1' : ''),
  })
  const running = computed(() => tasks.value.some((task) => task.status === 'running'))
  provide(backgroundTasksKey, { tasks, cancel, running })
  return { tasks, agents: computed(() => snapshot.value?.agents ?? []), refresh, cancel, running }
}
