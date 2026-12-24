import type { ActivityRun, RunStop } from '@/features/chat/wire'
import type { Message, RunTrouble } from '../types'
import { canContinueBranch } from './runContinuation'

const KINDS = new Set(['channel_failed', 'all_channels_failed'])

/** A run's stop as the server sent it (run_stopped, or a run in the activity feed). */
export const parseRunStop = (value: unknown): RunStop | undefined => {
  if (typeof value !== 'object' || value === null) return undefined
  const v = value as Record<string, unknown>
  if (typeof v.kind !== 'string' || !KINDS.has(v.kind)) return undefined
  const text = (field: string) => (typeof v[field] === 'string' ? (v[field] as string) : '')
  return {
    kind: v.kind as RunStop['kind'],
    ...(text('failure_kind') ? { failure_kind: text('failure_kind') } : {}),
    channel: text('channel'),
    provider_id: text('provider_id'),
    error: text('error'),
    at: text('at'),
  }
}

/** The stopped record of a run known only by its stop (a reload): its one error. */
export const troubleFromStop = (stop: RunStop, fallbackAt: number): RunTrouble => {
  const at = Date.parse(stop.at)
  return {
    state: 'stopped',
    ...(stop.failure_kind ? { failureKind: stop.failure_kind } : {}),
    stop: stop.kind,
    channel: stop.channel,
    ...(stop.provider_id ? { channelId: stop.provider_id } : {}),
    attempts: [
      { at: Number.isFinite(at) ? at : fallbackAt, channel: stop.channel, error: stop.error },
    ],
  }
}

// A failed run that stopped on its channels keeps its stopped line through a
// reload, a cold start, another device: from the activity feed's stop, under
// the branch's last reply, while the branch still ends where that run left it
// (nothing newer is stored) and can go on from there. A line the page already
// holds for it stays. Nothing of the run shown (it failed before any output):
// a reply row of its own, as the live error had.
export const attachRunStop = (
  list: Message[],
  run: ActivityRun | undefined,
  sessionId: string,
  conversationId: string
): void => {
  const stop = run?.status === 'failed' ? parseRunStop(run.stop) : undefined
  if (!run || !stop || run.session_id !== sessionId || !canContinueBranch(list)) return
  // As the server counts the run's last message: hidden turns aside (a notice is not one).
  const stored = list.flatMap((m) =>
    (!m.hidden || m.notice) && m.dbId !== undefined ? [m.dbId] : []
  )
  if (Math.max(0, ...stored) !== run.final_message_id) return
  let lastUser = -1
  list.forEach((m, i) => m.role === 'user' && !m.hidden && (lastUser = i))
  const tail = list.findLast((m) => !m.hidden)
  const target = tail?.role === 'assistant' && !tail.superseded ? tail : undefined
  if (target?.trouble?.state === 'stopped') return
  for (const m of list.slice(lastUser + 1)) if (m !== target && m.trouble) m.trouble = undefined
  const trouble = troubleFromStop(stop, Date.now())
  if (target) {
    target.trouble = trouble
    return
  }
  list.push({
    id: `run-stop-${run.run_id}`,
    conversationId,
    sessionId,
    role: 'assistant',
    content: '',
    timestamp: trouble.attempts[0]?.at ?? Date.now(),
    status: 'error',
    errorText: stop.error,
    runError: { sessionId, settled: true },
    model: list.findLast((m) => m.model)?.model,
    trouble,
  })
}
