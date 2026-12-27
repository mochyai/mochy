import { monitorEndLabels, type MonitorStatus } from '@/features/chat/composables/monitors'
import { formatMonitorDateTime, monitorCadence } from '@/features/chat/utils/monitorSchedule'
import { t } from '@/shared/i18n'
import { canonicalTimeZone } from '@/shared/utils/timeZone'
import { isPlainObject } from '../toolCallFormat'

export interface MonitorToolView {
  kind: 'monitor'
  tool: 'Monitor' | 'MonitorList' | 'MonitorOutput'
  displayName: string
  /** Monitor: its description. */
  context: string
  /** Monitor: its cadence; MonitorList: how many it listed; MonitorOutput: the bytes read. */
  outcome: string
  rows: { label: string; value: string; field?: 'prompt' | 'command' | 'output' }[]
}

const text = (v: unknown) => (typeof v === 'string' ? v : '')
const time = (v: unknown) => {
  const ms = Date.parse(text(v))
  return Number.isNaN(ms) ? '' : formatMonitorDateTime(ms)
}
const statusLabel = (status: string) =>
  status === 'active'
    ? t('tools.header.running')
    : (monitorEndLabels[status as Exclude<MonitorStatus, 'active'>] ?? status)

/**
 * The view of a Monitor or MonitorList call, or null for any other tool. A settled call
 * whose result lacks its contract (a task id; a monitors list) is null too, so the card
 * falls back to the raw result. `settled` and `complete` are the card's judgement: a
 * complete call that did not settle failed (a call error, or an {error} result).
 */
export function buildMonitorToolView(
  tool: string,
  input: unknown,
  output: unknown,
  settled: boolean,
  complete: boolean
): MonitorToolView | null {
  if (tool !== 'Monitor' && tool !== 'MonitorList' && tool !== 'MonitorOutput') return null
  const args = isPlainObject(input) ? input : {}
  const result = isPlainObject(output) ? output : {}
  if (tool === 'MonitorOutput') return outputView(result, settled)
  if (tool === 'MonitorList') {
    if (settled && !Array.isArray(result.monitors)) return null
    const entries = Array.isArray(result.monitors) ? result.monitors.filter(isPlainObject) : []
    return {
      kind: 'monitor',
      tool,
      displayName: t('tools.name.monitorList'),
      context: '',
      outcome: Array.isArray(result.monitors)
        ? t('tools.monitor.count', { count: entries.length })
        : '',
      rows: entries.map((e) => ({
        label: text(e.description) || text(e.task_id),
        value: [
          statusLabel(text(e.status)),
          typeof e.fires === 'number' ? t('tools.monitor.firesCount', { count: e.fires }) : '',
          text(e.last_error),
        ]
          .filter(Boolean)
          .join(' · '),
      })),
    }
  }
  if (settled && !text(result.task_id)) return null
  const interval =
    typeof args.interval_ms === 'number' && args.interval_ms > 0 ? args.interval_ms : undefined
  const cron = text(args.cron).trim() || undefined
  // A cron rule's zone is the one the receipt names; the argument stands in while the call
  // runs. A rule still streaming in, or a zone that is not one yet, names no cadence.
  const zone = text(result.time_zone) || text(args.timezone)
  const cronReady =
    !cron || (cron.split(/\s+/).length === 5 && (!zone || canonicalTimeZone(zone) !== ''))
  // A command with no time is a stream; only a settled call's arguments are whole.
  const stream = settled && !interval && !text(args.at) && !cron && !!text(args.command).trim()
  // A failed create made no monitor, so its header names no cadence.
  const cadence =
    (complete && !settled) || !cronReady
      ? ''
      : monitorCadence({
          interval_ms: interval,
          at: text(args.at) || undefined,
          cron,
          time_zone: zone,
          stream,
        })
  const repeats = interval !== undefined || cron !== undefined || stream
  const rows: MonitorToolView['rows'] = [
    { label: t('tools.monitor.rowTask'), value: text(args.prompt), field: 'prompt' as const },
    {
      label: stream ? t('tools.monitor.rowCmd') : t('tools.monitor.rowCheckCmd'),
      value: text(args.command),
      field: 'command' as const,
    },
    // A one-time monitor checks once, at its time.
    {
      label: repeats ? t('tools.monitor.rowFirst') : t('tools.monitor.rowAt'),
      value: time(result.next_fire_at),
    },
    { label: t('tools.monitor.rowExpires'), value: time(result.expires_at) },
  ].filter((row) => row.value.trim())
  return {
    kind: 'monitor',
    tool,
    displayName: t('tools.name.monitorCreate'),
    context: text(args.description),
    // An interval, cron or stream monitor told to stop after its first notice says so.
    outcome:
      cadence && repeats && args.recurring === false
        ? t('tools.monitor.once', { cadence })
        : cadence,
    rows,
  }
}

const count = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

/** The view of a MonitorOutput call: the bytes it read, and the output folded below. A
 * settled result without its text falls back to the raw result. */
function outputView(result: Record<string, unknown>, settled: boolean): MonitorToolView | null {
  if (settled && typeof result.text !== 'string') return null
  const from = count(result.from)
  const to = count(result.to)
  const rotated = count(result.rotated_bytes)
  return {
    kind: 'monitor',
    tool: 'MonitorOutput',
    displayName: t('tools.name.monitorOutput'),
    context: '',
    outcome:
      from !== undefined && to !== undefined ? t('tools.monitor.bytesRange', { from, to }) : '',
    rows: [
      ...(rotated
        ? [
            {
              label: t('tools.monitor.rotatedLabel'),
              value: t('tools.monitor.rotatedValue', { count: rotated }),
            },
          ]
        : []),
      { label: t('tools.monitor.outputLabel'), value: text(result.text), field: 'output' as const },
    ].filter((row) => row.value.trim()),
  }
}
