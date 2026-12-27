import { onScopeDispose, ref, watch, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import { useTreeList } from './treeList'

export type MonitorStatus =
  | 'active'
  | 'done'
  | 'expired'
  | 'cancelled'
  | 'check_failing'
  | 'environment_gone'
  | 'exited'
  | 'branch_deleted'
  | 'failed'

/** One monitor as the server lists it; times are RFC 3339. */
export interface Monitor {
  id: string
  description: string
  prompt: string
  /** Set for an interval monitor; `at` for a one-time one; `cron` for a wall-clock rule,
   * with the IANA `time_zone` it runs in. */
  interval_ms?: number
  at?: string
  cron?: string
  time_zone?: string
  has_command: boolean
  command?: string
  /** A stream: its command runs on and each line it prints fires; it has no schedule, so
   * `next_at` is empty, and `expires_at` too unless it was given an expiry. */
  stream?: boolean
  recurring: boolean
  status: MonitorStatus
  fires: number
  check_errors: number
  /** The stored next check; quiet checks do not report, so it may be in the past. */
  next_at: string
  expires_at: string
  last_error?: string
  last_fired_at?: string
  created_at: string
  ended_at?: string
  branch: string
}

/** Why a monitor ended, by its status. */
export const monitorEndLabels: Record<Exclude<MonitorStatus, 'active'>, string> = {
  get done() {
    return t('session.monitor.end.done')
  },
  get expired() {
    return t('session.monitor.end.expired')
  },
  get cancelled() {
    return t('session.monitor.end.cancelled')
  },
  get check_failing() {
    return t('session.monitor.end.check_failing')
  },
  get environment_gone() {
    return t('session.monitor.end.environment_gone')
  },
  get exited() {
    return t('session.monitor.end.exited')
  },
  get branch_deleted() {
    return t('session.monitor.end.branch_deleted')
  },
  get failed() {
    return t('session.monitor.end.failed')
  },
}

// The displayed next check moves with the clock while the list is read.
const CLOCK_MS = 30_000
// A due check has a moment to commit before the list is read again.
const DUE_LAG_MS = 2_000
// The longest a timer waits (setTimeout's limit is about 24.8 days); it is set again then.
const MAX_WAIT_MS = 86_400_000

/** When the list is read again for its cron monitors, in ms from `now`, or undefined when
 * none is active. Only the server knows a cron monitor's next check and a quiet check is
 * not pushed: the list is read just after the earliest one comes due, and every CLOCK_MS
 * while one already due still shows as checking. */
export function cronRefreshDelay(monitors: readonly Monitor[], now: number): number | undefined {
  const due = monitors
    .filter((m) => m.status === 'active' && m.cron)
    .map((m) => Date.parse(m.next_at))
    .filter((t) => !Number.isNaN(t))
  if (!due.length) return undefined
  const earliest = Math.min(...due)
  return earliest > now ? Math.min(earliest - now + DUE_LAG_MS, MAX_WAIT_MS) : CLOCK_MS
}

/** The conversation's monitors (its root tree's), read only while `active`: the session
 * panel is their one reader, so a closed panel costs no request. A cron monitor's list is
 * read again when it comes due (cronRefreshDelay). */
export function useMonitors(
  conversationId: Ref<string | null | undefined>,
  treeId: Ref<string | null | undefined>,
  active: Ref<boolean>
) {
  const {
    items: monitors,
    refresh,
    cancel,
  } = useTreeList<Monitor, 'monitors'>(conversationId, 'monitors', { treeId, active })
  const now = ref(Date.now())
  let clock: ReturnType<typeof setInterval> | undefined
  let due: ReturnType<typeof setTimeout> | undefined
  // A fresh list is shown against a fresh clock.
  watch(monitors, () => (now.value = Date.now()))
  watch(
    [monitors, active],
    () => {
      clearTimeout(due)
      const wait = active.value ? cronRefreshDelay(monitors.value, Date.now()) : undefined
      due = wait === undefined ? undefined : setTimeout(() => void refresh(), wait)
    },
    { immediate: true }
  )
  watch(
    active,
    (on) => {
      if (clock) clearInterval(clock)
      clock = on ? setInterval(() => (now.value = Date.now()), CLOCK_MS) : undefined
    },
    { immediate: true }
  )
  onScopeDispose(() => {
    if (clock) clearInterval(clock)
    clearTimeout(due)
  })
  return { monitors, now, refresh, cancel }
}
