import { t, type PlainMessageKey } from '@/shared/i18n'
import { browserTimeZone, canonicalTimeZone } from '@/shared/utils/timeZone'
import type { Monitor } from '../composables/monitors'

type Cadence = Pick<Monitor, 'interval_ms' | 'at' | 'cron' | 'time_zone' | 'stream'>
type Schedule = Cadence & Pick<Monitor, 'next_at' | 'expires_at'>

/**
 * When the monitor checks next, as shown: epoch ms, or 'checking' when the check that is
 * due has not concluded yet.
 *
 * Quiet checks are not reported, so the stored `next_at` may lie in the past. An interval
 * monitor then steps on by whole intervals to the first beat after `now`, capped at
 * `expires_at` as the server caps it: the last check runs at the expiry. A cron monitor's
 * next check is only the server's: past, it is 'checking'.
 */
export function monitorNextFire(m: Schedule, now: number): number | 'checking' {
  const next = Date.parse(m.next_at)
  if (next > now) return next
  if (!m.interval_ms) return 'checking'
  const beat = next + (Math.floor((now - next) / m.interval_ms) + 1) * m.interval_ms
  const last = Math.min(beat, Date.parse(m.expires_at))
  return last > now ? last : 'checking'
}

const pad = (n: number) => String(n).padStart(2, '0')
const clock = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`
// The day in characters, not 12-06: in the UI font the space before the time is too
// narrow to part two runs of digits.
const day = (d: Date) =>
  t('session.monitor.schedule.day', { month: d.getMonth() + 1, day: d.getDate() })

/** Local day and time: 12月6日 14:32. */
export function formatMonitorDateTime(ms: number): string {
  const d = new Date(ms)
  return `${day(d)} ${clock(d)}`
}

/** Local time: 14:32 on the day of `now`, 12月6日 14:32 on another. */
export function formatMonitorTime(ms: number, now: number): string {
  const d = new Date(ms)
  return d.toDateString() === new Date(now).toDateString() ? clock(d) : formatMonitorDateTime(ms)
}

/** An interval in the largest whole unit: 10 分钟, 2 小时, 1 天. */
export function formatMonitorInterval(ms: number): string {
  const units: [size: number, key: PlainMessageKey][] = [
    [86_400_000, 'session.monitor.schedule.unitDay'],
    [3_600_000, 'session.monitor.schedule.unitHour'],
    [60_000, 'session.monitor.schedule.unitMinute'],
  ]
  const [size, key] = units.find(([size]) => ms % size === 0) ?? [
    1000,
    'session.monitor.schedule.unitSecond' as PlainMessageKey,
  ]
  return t('session.monitor.schedule.interval', { count: Math.round(ms / size), unit: t(key) })
}

// A complete RFC 3339 date-time with its offset, the only form the server accepts. Its
// prefixes ("2026", "2026-12-05T09:00") parse too, as other times, so they must not pass.
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/i

// The day fields a rule is read out for: every day, and Monday to Friday.
const CRON_DAY_KEYS: Record<string, PlainMessageKey> = {
  '* * *': 'session.monitor.schedule.cronDaily',
  '* * 1-5': 'session.monitor.schedule.cronWeekdays',
}
// One number within its field: a minute up to 59, an hour up to 23.
const within = (field: string, max: number) => /^\d{1,2}$/.test(field) && Number(field) <= max

/** A cron rule as read: 每天 09:00 for `M H * * *`, 工作日 09:00 for `M H * * 1-5`, any other
 * rule as written; its zone follows when it is not the browser's. */
export function cronCadence(rule: string, timeZone = ''): string {
  const [minute = '', hour = '', ...days] = rule.trim().split(/\s+/)
  const namedKey = CRON_DAY_KEYS[days.join(' ')]
  const text =
    namedKey && within(minute, 59) && within(hour, 23)
      ? `${t(namedKey)} ${pad(Number(hour))}:${pad(Number(minute))}`
      : rule.trim()
  const zone = canonicalTimeZone(timeZone)
  return zone && zone !== browserTimeZone()
    ? t('session.monitor.schedule.withZone', { text, zone: timeZone })
    : text
}

/** The cadence alone: 每 10 分钟, 每天 09:00, 定时 12月5日 09:00 (a one-time time always
 * carries its day), or 持续运行 for a stream, which follows its command's output on no
 * schedule. */
export function monitorCadence(m: Cadence): string {
  if (m.stream) return t('session.monitor.schedule.stream')
  if (m.interval_ms)
    return t('session.monitor.schedule.every', { interval: formatMonitorInterval(m.interval_ms) })
  if (m.cron) return cronCadence(m.cron, m.time_zone)
  // A time still streaming in, or one that does not parse, names no time.
  const text = m.at ?? ''
  const at = RFC3339.test(text) ? Date.parse(text) : NaN
  return Number.isNaN(at)
    ? ''
    : t('session.monitor.schedule.at', { datetime: formatMonitorDateTime(at) })
}

/** The cadence with the next check: 每 10 分钟 · 下次 14:32, 每天 09:00 · 下次 12月6日 09:00,
 * 定时 12月5日 09:00 · 检查中. A one-time monitor names its next check only when a retry moved
 * it off its time; a stream has none. */
export function monitorSchedule(m: Schedule, now: number): string {
  if (m.stream) return monitorCadence(m)
  const next = monitorNextFire(m, now)
  let tail = ''
  if (next === 'checking') tail = t('session.monitor.schedule.checking')
  else if (m.interval_ms || next !== Date.parse(m.at ?? ''))
    tail = t('session.monitor.schedule.next', { time: formatMonitorTime(next, now) })
  return [monitorCadence(m), tail].filter(Boolean).join(' · ')
}
