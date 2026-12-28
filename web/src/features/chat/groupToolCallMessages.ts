import type { Message, ToolCallState } from './types'

const EDIT_TOOL_NAMES = new Set(['edit', 'multiedit', 'multi_edit', 'multi-edit'])
const READ_TOOL_NAMES = new Set(['read', 'readfile', 'read_file', 'read-file'])
const WRITE_TOOL_NAMES = new Set(['write', 'writefile', 'write_file', 'write-file'])
type FriendlyGroupKind = 'edit' | 'read' | 'write'

/** Which source messages a display message was built from. */
export interface DisplaySources {
  members: Message[]
  /** Supplies the bubble's reasoning. */
  reasoning: Message
  /** Supplies the bubble's body text. */
  content: Message
}

/** A message as listed for display: a merged one carries the sources it was built from. */
export type DisplayMessage = Message & { displaySources?: DisplaySources }

/** Sources of a display message; a passthrough message is its own source. */
export function displaySources(message: DisplayMessage): DisplaySources {
  return message.displaySources ?? { members: [message], reasoning: message, content: message }
}

// A run's trouble line sits under its reply's last row; a group shows it whichever member holds it.
// When lifted from a later member (such as a discarded round's empty row after completed tools),
// clear `above` so the notice renders below the completed tools rather than heading the bubble.
const troubleOf = (members: Message[]) => {
  const ownerIndex = members.findLastIndex((m) => !!m.trouble)
  const trouble = ownerIndex >= 0 ? members[ownerIndex]?.trouble : undefined
  if (!trouble || !trouble.above || ownerIndex === 0) return trouble
  return { ...trouble, above: false }
}

/** A message that carries only tool calls (no text content of its own). */
export function isToolCallOnly(msg: Message): boolean {
  return msg.role === 'assistant' && !msg.content?.trim() && !!msg.tool_calls?.length
}

function normalizeToolName(name: string): string {
  return name.trim().replace(/\s+/g, '').toLowerCase()
}

function isEditToolCall(toolCall: ToolCallState): boolean {
  return EDIT_TOOL_NAMES.has(normalizeToolName(toolCall.name))
}

function isReadToolCall(toolCall: ToolCallState): boolean {
  return READ_TOOL_NAMES.has(normalizeToolName(toolCall.name))
}

function isWriteToolCall(toolCall: ToolCallState): boolean {
  return WRITE_TOOL_NAMES.has(normalizeToolName(toolCall.name))
}

function getFriendlyGroupKind(msg: Message): FriendlyGroupKind | null {
  if (!isToolCallOnly(msg) || !msg.tool_calls) return null
  if (msg.tool_calls.every(isEditToolCall)) return 'edit'
  if (msg.tool_calls.every(isReadToolCall)) return 'read'
  if (msg.tool_calls.every(isWriteToolCall)) return 'write'
  return null
}

/**
 * Display-layer grouping for the "classic" tool-call style.
 *
 * The data layer (sessionMappers / stream handler) splits an assistant turn
 * into separate messages: one per tool call, plus a text message. For the
 * classic box-in-box style we want a *single* bubble that holds a run of
 * consecutive tool calls together with the first following text reply.
 *
 * This is purely presentational — it never mutates the source messages, only
 * synthesises a merged view object. The merged message reuses the FIRST
 * member's id so Vue keys and the "new message" animation stay stable.
 *
 * Rules:
 *  - A run = consecutive tool-call-only assistant messages.
 *  - The run absorbs the immediately following message IFF it's an assistant
 *    text message (its content/reasoning/images/model become the bubble body).
 *  - A user/system message, or a second assistant text message, ends the run
 *    and starts fresh.
 *  - Messages with no tool calls pass through untouched.
 */
export function groupToolCallMessages(messages: Message[]): DisplayMessage[] {
  const out: DisplayMessage[] = []
  let i = 0

  while (i < messages.length) {
    const msg = messages[i]
    if (!msg) break

    if (!isToolCallOnly(msg)) {
      out.push(msg)
      i++
      continue
    }

    // Collect a run of consecutive tool-call-only messages.
    const toolCalls: ToolCallState[] = []
    let reasoning: Pick<Message, 'reasoning_content' | 'reasoningStatus'> | null = null
    let reasoningSource: Message | null = null
    const first = msg
    let j = i
    while (j < messages.length) {
      const m = messages[j]
      if (!m || !isToolCallOnly(m)) break
      if (m.tool_calls) toolCalls.push(...m.tool_calls)
      // Reasoning rides on the first tool-call message (see sessionMappers).
      if (!reasoning && m.reasoning_content) {
        reasoning = { reasoning_content: m.reasoning_content, reasoningStatus: m.reasoningStatus }
        reasoningSource = m
      }
      j++
    }

    // Absorb the following assistant text message, if any, as the bubble body.
    const next = messages[j]
    const body = next && next.role === 'assistant' ? next : null
    if (body) j++

    const bodySource = body ?? first
    const members = messages.slice(i, j)
    out.push({
      ...bodySource,
      id: first.id,
      timestamp: first.timestamp,
      previousContentAt: first.previousContentAt,
      contentEnd: Math.max(...members.map((m) => m.contentEnd ?? m.timestamp)),
      // A boundary only ever opens a group, so the group sits below its divider.
      compactedAbove: first.compactedAbove,
      compactionSummary: first.compactionSummary,
      role: 'assistant',
      content: body?.content ?? '',
      tool_calls: toolCalls,
      ...(reasoning ?? {
        reasoning_content: bodySource.reasoning_content,
        reasoningStatus: bodySource.reasoningStatus,
      }),
      trouble: troubleOf(members),
      displaySources: {
        members,
        reasoning: reasoningSource ?? bodySource,
        content: bodySource,
      },
    })

    i = j
  }

  return out
}

/**
 * Always-on display grouping for consecutive friendly tool messages.
 *
 * Unlike groupToolCallMessages, this does not absorb the following assistant
 * reply and does not affect mixed tool runs. It only turns a consecutive run
 * of the SAME friendly tool family into one display message so the UI can
 * render one compact card with multiple file rows.
 */
export function groupFriendlyToolCallMessages(messages: Message[]): DisplayMessage[] {
  const out: DisplayMessage[] = []
  let i = 0

  while (i < messages.length) {
    const msg = messages[i]
    if (!msg) break
    const kind = getFriendlyGroupKind(msg)

    if (!kind) {
      out.push(msg)
      i++
      continue
    }

    const run: Message[] = []
    const toolCalls: ToolCallState[] = []
    let j = i
    while (j < messages.length) {
      const current = messages[j]
      if (!current || getFriendlyGroupKind(current) !== kind) break
      run.push(current)
      if (current.tool_calls) toolCalls.push(...current.tool_calls)
      j++
    }

    const first = run[0]
    if (run.length === 1 || !first) {
      out.push(msg)
    } else {
      out.push({
        ...first,
        content: '',
        contentEnd: Math.max(...run.map((m) => m.contentEnd ?? m.timestamp)),
        status: run.some((item) => item.status === 'streaming') ? 'streaming' : first.status,
        tool_calls: toolCalls,
        trouble: troubleOf(run),
        displaySources: { members: run, reasoning: first, content: first },
      })
    }

    i = j
  }

  return out
}

export const groupEditToolCallMessages = groupFriendlyToolCallMessages
