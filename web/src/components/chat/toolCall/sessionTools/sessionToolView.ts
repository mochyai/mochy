import { t } from '@/shared/i18n'
import { isPlainObject } from '../toolCallFormat'

export interface SessionToolView {
  kind: 'session'
  displayName: string
  tool: 'ListSessions' | 'ReadSession' | 'SendMessage'
  context: string
  outcome: string
  rows: {
    label: string
    value: string
    pinned?: boolean
    role?: 'assistant' | 'user'
    field?: 'summary' | 'message'
  }[]
}

export function buildSessionToolView(
  tool: string,
  input: unknown,
  output: unknown
): SessionToolView | null {
  if (tool !== 'ListSessions' && tool !== 'ReadSession' && tool !== 'SendMessage') return null
  const args = isPlainObject(input) ? input : {}
  const result = isPlainObject(output) ? output : {}
  const text = (v: unknown) => (typeof v === 'string' ? v : '')
  const records = (v: unknown) => (Array.isArray(v) ? v.filter(isPlainObject) : [])
  if (tool === 'ListSessions') {
    const entries = [...records(result.pinnedSessions), ...records(result.sessions)]
    return {
      kind: 'session',
      tool,
      displayName: t('tools.name.sessionList'),
      context: '',
      outcome: Array.isArray(result.sessions)
        ? t('tools.session.sessionCount', { count: entries.length })
        : '',
      rows: entries.map((e) => ({
        label: '',
        pinned: e.pinned === true,
        value: text(e.title) || text(e.id),
      })),
    }
  }
  if (tool === 'ReadSession') {
    const turns = records(result.turns)
    const session = isPlainObject(result.session) ? result.session : {}
    const rows: SessionToolView['rows'] = turns.map((turn) => {
      const items = records(turn.items)
      const message =
        items.findLast((item) => item.type === 'assistant_message' && text(item.text)) ??
        items.findLast((item) => item.type === 'user_message' && text(item.text))
      return {
        label: message
          ? message.type === 'assistant_message'
            ? t('tools.session.assistant')
            : t('tools.session.user')
          : t('tools.session.record'),
        role: message ? (message.type === 'assistant_message' ? 'assistant' : 'user') : undefined,
        value: text(message?.text) || t('tools.session.recordCount', { count: items.length }),
      }
    })
    return {
      kind: 'session',
      tool,
      displayName: t('tools.name.sessionRead'),
      context: text(session.title) || text(args.session_id),
      outcome: Array.isArray(result.turns)
        ? t('tools.session.turnCount', { count: turns.length })
        : '',
      rows,
    }
  }
  const rows: SessionToolView['rows'] = [
    { label: t('tools.session.summary'), field: 'summary' as const, value: text(args.summary) },
    { label: t('tools.session.body'), field: 'message' as const, value: text(args.message) },
  ].filter((row) => row.value.trim())
  return {
    kind: 'session',
    tool,
    displayName: t('tools.name.sessionSend'),
    context: text(args.to) ? `@${text(args.to)}` : '',
    outcome: result.success === true ? t('tools.session.queued') : '',
    rows,
  }
}
