import { t } from '@/shared/i18n'
import { monitorEndLabels, type Monitor } from '@/features/chat/composables/monitors'
import { monitorCadence, monitorSchedule } from '@/features/chat/utils/monitorSchedule'

/** One monitor as a panel row. */
export interface MonitorRow {
  id: string
  title: string
  /** 每 10 分钟 · 下次 14:32 while active; 已取消 · 每 10 分钟 once ended. */
  schedule: string
  detail: string
  error?: string
  /** The detail is a failed cancel, shown as an error. */
  cancelFailed: boolean
  active: boolean
  /** A cancel was asked for and the server has not reported the end yet. */
  stopping: boolean
}

/** The panel's monitor rows at `now`, split into active and ended; `pending` and `failed`
 * hold the ids whose cancel is under way or failed. */
export function monitorRows(
  monitors: readonly Monitor[],
  now: number,
  pending: ReadonlySet<string>,
  failed: ReadonlySet<string>
): { active: MonitorRow[]; ended: MonitorRow[] } {
  const active: MonitorRow[] = []
  const ended: MonitorRow[] = []
  for (const m of monitors) {
    // A stream's command is what it follows, not a check; its cadence says it is a stream.
    const command = m.stream
      ? ''
      : m.has_command
        ? t('session.panel.monitorWithCmd')
        : t('session.panel.monitorNoCmd')
    const facts = [command, t('session.panel.monitorFires', { count: m.fires })]
      .filter(Boolean)
      .join(' · ')
    const row = {
      id: m.id,
      // The server requires a description; an id still names a row without one.
      title: m.description || m.id,
      ...(m.last_error ? { error: m.last_error } : {}),
    }
    if (m.status === 'active') {
      const stopping = pending.has(m.id)
      const cancelFailed = !stopping && failed.has(m.id)
      active.push({
        ...row,
        schedule: monitorSchedule(m, now),
        detail: stopping
          ? t('session.panel.cancelling')
          : cancelFailed
            ? t('session.panel.cancelFailed')
            : facts,
        cancelFailed,
        active: true,
        stopping,
      })
    } else {
      ended.push({
        ...row,
        // An ended stream runs no more, so it names no cadence.
        schedule: [monitorEndLabels[m.status], m.stream ? '' : monitorCadence(m)]
          .filter(Boolean)
          .join(' · '),
        detail: facts,
        cancelFailed: false,
        active: false,
        stopping: false,
      })
    }
  }
  return { active, ended }
}
