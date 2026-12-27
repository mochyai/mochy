import { t, type PlainMessageKey } from '@/shared/i18n'
import type { Message } from '../types'
import { backgroundTaskLabels } from '../composables/backgroundTasks'
import { monitorEndLabels } from '../composables/monitors'

// System-injected turns (task notifications, reminders, injected context) are
// context for the model, not conversation. A recognized one reads as one short
// line; anything else keeps showing its raw text.

const taskLabel = (status: string | undefined): string =>
  status && status in backgroundTaskLabels && status !== 'running'
    ? t('session.notice.bgTaskWithStatus', {
        status: backgroundTaskLabels[status as keyof typeof backgroundTaskLabels],
      })
    : t('session.notice.bgTaskDefault')

// Hidden context the backend injects, by the opening it writes.
const contextLabelKeys: [prefix: string, key: PlainMessageKey][] = [
  ['<todo_reminder>', 'session.notice.todoReminder'],
  ['根据用户云空间记忆文件', 'session.notice.memoryLoaded'], // i18n-match
  ['<subagent-context>', 'session.notice.subagentContext'],
]

const skillUpdateLabel = (reminder: {
  added?: string[]
  updated?: string[]
  removed?: string[]
}): string => {
  const added = reminder.added?.filter(Boolean) ?? []
  const updated = reminder.updated?.filter(Boolean) ?? []
  const removed = reminder.removed?.filter(Boolean) ?? []
  const kinds =
    (added.length > 0 ? 1 : 0) + (updated.length > 0 ? 1 : 0) + (removed.length > 0 ? 1 : 0)
  if (kinds === 0) return t('session.notice.skillUpdated')
  const sep = t('session.notice.listSep')
  if (kinds === 1) {
    if (added.length) return t('session.notice.skillAddedList', { items: added.join(sep) })
    if (updated.length) return t('session.notice.skillUpdatedList', { items: updated.join(sep) })
    return t('session.notice.skillRemovedList', { items: removed.join(sep) })
  }
  const segments: string[] = []
  if (added.length) segments.push(t('session.notice.skillSegAdded', { items: added.join(sep) }))
  if (updated.length)
    segments.push(t('session.notice.skillSegUpdated', { items: updated.join(sep) }))
  if (removed.length)
    segments.push(t('session.notice.skillSegRemoved', { items: removed.join(sep) }))
  return t('session.notice.skillChanged', {
    segments: segments.join(t('session.notice.segmentSep')),
  })
}

/** The one-line label of a system-injected message, or undefined to show its raw text. */
export function systemNoticeLabel(message: Message): string | undefined {
  if (!message.hidden) return undefined
  const reminder = message.systemReminder
  if (reminder?.type === 'background_task_input') return t('session.notice.bgTaskInput')
  if (reminder?.type === 'monitor') {
    const name = reminder.description || reminder.monitor_id
    if (reminder.status === 'fired') return t('session.notice.monitorFired', { name })
    // An exited stream without an exit code lost its process.
    const lost = reminder.status === 'exited' && reminder.exit === undefined
    const why = lost ? t('session.notice.monitorProcessLost') : monitorEndLabels[reminder.status]
    return t('session.notice.monitorStopped', { reason: why, name })
  }
  if (reminder?.type === 'skill_update') return skillUpdateLabel(reminder)
  if (reminder?.type === 'background_task' || reminder?.type === 'task_notification')
    return taskLabel(reminder.status)
  const content = message.content.trimStart()
  if (message.notice) {
    // Notifications saved before the display projection carry the status on the wrapper.
    if (!content.startsWith('<system-reminder')) return undefined
    return taskLabel(/^<system-reminder\b[^>]*\bstatus="([a-z_]+)"/.exec(content)?.[1])
  }
  const knownKey = contextLabelKeys.find(([prefix]) => content.startsWith(prefix))?.[1]
  if (knownKey) return t(knownKey)
  // Any other context wrapped in one tag is still system context; plain text falls back.
  return /^<([a-z][\w-]*)\b[^>]*>[\s\S]*<\/\1>\s*$/i.test(content)
    ? t('session.notice.systemFallback')
    : undefined
}
