import type {
  NativeMessageOrigin,
  NativeMessagePart,
  NativeMessageRow,
  NativeMessageTiming,
  NativeMessageView,
  NativeSiblings,
  NativeTokenUsage,
} from '@/features/chat/wire'

export interface NativeRowInput {
  no?: number
  parent_no?: number
  branch_id?: string
  created_at?: string
  starts_branch?: boolean
  siblings?: NativeSiblings
  id?: string
  role: 'user' | 'assistant' | 'system' | 'tool' | 'injection'
  text?: string
  reasoning?: string
  parts?: NativeMessagePart[]
  origin?: NativeMessageOrigin
  display?: Record<string, unknown>
  timing?: NativeMessageTiming
  usage?: NativeTokenUsage
  finish_reason?: string
  reasoning_ms?: number
  client_id?: string
  continues_run?: boolean
  incomplete?: boolean
  superseded?: boolean
  view?: NativeMessageView
}

const UNNAMED_REPLY_RE = /^v0r\d+$/
const INBOX_CLIENT_ID_RE = /^inbox_([1-9]\d*)$/

// Synthesizes the view the server attaches to every history row (Go's viewOf):
// tests default to exercising the server-view path, and pass `view: undefined`
// explicitly only when testing the pre-view fallback.
function serverView(input: NativeRowInput): NativeMessageView {
  const view: NativeMessageView = {}
  if (input.role === 'assistant') {
    if (input.id && !UNNAMED_REPLY_RE.test(input.id)) view.uid = input.id
  } else if (input.role === 'user' || input.role === 'tool') {
    if (input.client_id) view.uid = input.client_id
  }
  if (input.role === 'user') {
    const reminder = input.display?.system_reminder
    if (
      reminder === true ||
      (!!reminder && typeof reminder === 'object' && !Array.isArray(reminder))
    ) {
      view.notice = true
    }
    const seq = INBOX_CLIENT_ID_RE.exec(input.client_id ?? '')?.[1]
    if (seq) view.inbox_seq = Number(seq)
  }
  return view
}

export function nativeRow(input: NativeRowInput): NativeMessageRow {
  const parts: NativeMessagePart[] = input.parts ? [...input.parts] : []
  if (!input.parts) {
    if (input.reasoning) parts.push({ t: 'reasoning', text: input.reasoning })
    if (input.text) parts.push({ t: 'text', text: input.text })
  }
  const view = 'view' in input ? input.view : serverView(input)
  return {
    no: input.no ?? 0,
    parent_no: input.parent_no ?? 0,
    branch_id: input.branch_id ?? 'b1',
    created_at: input.created_at ?? '',
    starts_branch: input.starts_branch ?? false,
    ...(input.siblings ? { siblings: input.siblings } : {}),
    node: {
      ...(input.id ? { id: input.id } : {}),
      role: input.role,
      ...(parts.length > 0 ? { parts } : {}),
      ...(input.origin ? { origin: input.origin } : {}),
      ...(input.display ? { display: input.display } : {}),
      ...(input.timing ? { timing: input.timing } : {}),
      ...(input.usage ? { usage: input.usage } : {}),
      ...(input.finish_reason ? { finish_reason: input.finish_reason } : {}),
      ...(input.reasoning_ms !== undefined ? { reasoning_ms: input.reasoning_ms } : {}),
      ...(input.client_id ? { client_id: input.client_id } : {}),
      ...(input.continues_run ? { continues_run: true } : {}),
      ...(input.incomplete ? { incomplete: true } : {}),
      ...(input.superseded ? { superseded: true } : {}),
      ...(view !== undefined ? { view } : {}),
    },
  }
}

export function nativeToolResultRow(
  call: string,
  text: string,
  extra: Omit<NativeRowInput, 'role' | 'parts' | 'text'> & {
    name?: string
    images?: NativeMessagePart[]
  } = {}
): NativeMessageRow {
  const { name, images, ...rest } = extra
  return nativeRow({
    ...rest,
    role: 'tool',
    parts: [{ t: 'tool_result', call, ...(name ? { name } : {}), text }, ...(images ?? [])],
  })
}
